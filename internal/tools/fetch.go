package tools

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
)

// fetchTool makes one HTTP request from the core.
//
// It never follows redirects: a redirect goes back to the model as a status and a
// Location, and following it is a new fetch the rules decide on. It never adds
// credentials, cookies or proxy settings from the environment.
type fetchTool struct {
	cfg    FetchConfig
	client *http.Client
}

func newFetchTool(cfg FetchConfig) *fetchTool {
	if cfg.MaxBody == 0 {
		cfg.MaxBody = 1 << 20
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	c := cfg.Client
	if c == nil {
		c = &http.Client{
			Transport: &http.Transport{
				Proxy:               nil, // never an environment proxy: the request goes where the rules said
				DialContext:         (&net.Dialer{Timeout: 10 * time.Second, Control: refuseLinkLocal}).DialContext,
				TLSHandshakeTimeout: 10 * time.Second,
				ForceAttemptHTTP2:   true,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	return &fetchTool{cfg: cfg, client: c}
}

// refuseLinkLocal blocks link-local and metadata addresses at connect time, after
// DNS, so a hostname that resolves there is caught too (hard floor, spec section 6).
func refuseLinkLocal(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() {
		return fmt.Errorf("refused: %s is a link-local or unspecified address", host)
	}
	return nil
}

func (t *fetchTool) Def() llm.Tool {
	return llm.Tool{
		Name:        "fetch",
		Description: "HTTP request to a URL. Redirects are returned, not followed.",
		Parameters: schema(map[string]any{
			"url":    str("https URL"),
			"method": map[string]any{"type": "string", "enum": []string{"GET", "HEAD", "POST"}, "description": "Default GET"},
			"body":   str("Request body, POST only"),
		}, "url"),
	}
}

type fetchArgs struct {
	URL    string `json:"url"`
	Method string `json:"method"`
	Body   string `json:"body"`
}

func (t *fetchTool) Prepare(_ *Session, args string) (*Prepared, error) {
	var a fetchArgs
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	u, call, err := t.check(&a)
	if err != nil {
		return nil, err
	}
	return &Prepared{
		Rule: call,
		Run:  func(ctx context.Context) Result { return t.do(ctx, a.Method, u, a.Body) },
	}, nil
}

// check validates the arguments and builds the rules call.
func (t *fetchTool) check(a *fetchArgs) (*url.URL, rules.Call, error) {
	a.Method = strings.ToUpper(a.Method)
	if a.Method == "" {
		a.Method = http.MethodGet
	}
	switch a.Method {
	case http.MethodGet, http.MethodHead:
		if a.Body != "" {
			return nil, rules.Call{}, errors.New("body is only allowed with POST")
		}
	case http.MethodPost:
	default:
		return nil, rules.Call{}, fmt.Errorf("method %q is not supported (GET, HEAD, POST)", a.Method)
	}
	u, err := url.Parse(a.URL)
	if err != nil || u.Hostname() == "" {
		return nil, rules.Call{}, fmt.Errorf("%q is not an absolute URL", a.URL)
	}
	if u.User != nil {
		return nil, rules.Call{}, errors.New("URLs with credentials are not allowed")
	}
	switch {
	case u.Scheme == "https":
	case u.Scheme == "http" && t.cfg.AllowHTTP:
	case u.Scheme == "http":
		return nil, rules.Call{}, fmt.Errorf("not requested: plain http is blocked by the https-only policy; try https://%s%s (this says nothing about whether the site is up)", u.Host, u.RequestURI())
	default:
		return nil, rules.Call{}, fmt.Errorf("not requested: scheme %q is not allowed (https only)", u.Scheme)
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	for _, d := range t.cfg.DenyHosts {
		if strings.EqualFold(host, d) {
			return nil, rules.Call{}, fmt.Errorf("refused: %s is the model provider's endpoint (hard floor)", host)
		}
	}
	port := 0
	if p := u.Port(); p != "" {
		if port, err = strconv.Atoi(p); err != nil {
			return nil, rules.Call{}, fmt.Errorf("bad port %q", p)
		}
	}
	return u, rules.Call{Tool: "fetch", Host: host, Port: port, Method: a.Method, Scheme: u.Scheme}, nil
}

func (t *fetchTool) do(ctx context.Context, method string, u *url.URL, body string) Result {
	ctx, cancel := context.WithTimeout(ctx, t.cfg.Timeout)
	defer cancel()
	var rb io.Reader
	if body != "" {
		rb = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rb)
	if err != nil {
		return errorf("%v", err)
	}
	req.Header.Set("User-Agent", "raygent")
	resp, err := t.client.Do(req)
	if err != nil {
		return errorf("%s", reachError(u, err))
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, t.cfg.MaxBody+1))
	if err != nil {
		return errorf("reading body: %v", err)
	}
	return Result{Output: formatResponse(resp, b, t.cfg.MaxBody), IsError: resp.StatusCode >= 400}
}

// formatResponse shows the status, the few headers the model can use, and the body.
func formatResponse(resp *http.Response, b []byte, maxBody int64) string {
	var out strings.Builder
	fmt.Fprintf(&out, "HTTP %s\n", resp.Status)
	for _, h := range []string{"Content-Type", "Content-Length", "Location", "Last-Modified"} {
		if v := resp.Header.Get(h); v != "" {
			fmt.Fprintf(&out, "%s: %s\n", h, v)
		}
	}
	out.WriteString("\n")
	truncated := int64(len(b)) > maxBody
	if truncated {
		b = b[:maxBody]
	}
	if bytes.IndexByte(b, 0) >= 0 {
		fmt.Fprintf(&out, "[binary body, %d bytes, not shown]", len(b))
		return out.String()
	}
	out.Write(b)
	if truncated {
		fmt.Fprintf(&out, "\n[body cut at %d bytes]", maxBody)
	}
	return out.String()
}
