package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestHTMLText(t *testing.T) {
	got := HTMLText(`<html><head><title>T</title><style>p{}</style></head><body><!-- c --><h1>Title</h1><p>One &amp; two</p><script>evil()</script><ul><li>a</li><li>b</li></ul></body></html>`)
	for _, want := range []string{"Title", "One & two", "- a", "- b"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "evil") || strings.Contains(got, "p{}") || strings.Contains(got, "<") {
		t.Errorf("leftovers in %q", got)
	}
}

func TestParseGrants(t *testing.T) {
	g, err := ParseGrants([]string{"run", "web_search", "run", " "})
	if err != nil || strings.Join(g, ",") != "web_search,run" {
		t.Fatalf("%v %v", g, err)
	}
	for _, bad := range []string{"shell", "write", "sol_call", "fetch"} {
		if _, err := ParseGrants([]string{bad}); err == nil {
			t.Errorf("%s accepted as a grant", bad)
		}
	}
}

// The run grant's shell and file tools work in the Workbox and nowhere else: without one they
// refuse, and never fall back to this machine's files.
func TestGrantToolsStayInTheWorkbox(t *testing.T) {
	s := NewSet(Config{AgentDir: agentDir(t)})
	var boxes []string
	for _, tl := range s.ForGrants(GrantNames) {
		name := tl.Def().Name
		b, ok := tl.(boxed)
		if !ok {
			switch name {
			case "shell", "process", "read", "search", "write", "edit", "patch", "list", "fetch", "sol", "sol_call", "sol_actions", "delegate":
				t.Errorf("grant tool %s is a node tool", name)
			}
			continue
		}
		boxes = append(boxes, name)
		if b.where().host() {
			t.Errorf("%s works on the host", name)
		}
	}
	if got := strings.Join(boxes, ","); got != "shell,process,read,search,edit,write,patch" {
		t.Error(got)
	}
	for name, args := range map[string]string{"read": `{"path":"/etc/hostname"}`, "search": `{"pattern":"x","path":"/etc"}`, "write": `{"path":"/tmp/raygent-never","content":"x"}`, "shell": `{"command":"true"}`} {
		p, err := s.Lookup(name, true).Prepare(&Session{}, args)
		if err != nil || !p.Folder {
			t.Fatal(name, err)
		}
		if r := p.Run(t.Context()); !r.IsError || !strings.Contains(r.Output, "no runner") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// Accurate fetch failures: a policy rejection is not a connection failure, a reset names the
// site, and another endpoint still works.
func TestWebReadReportsFailuresAccurately(t *testing.T) {
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		fmt.Fprint(w, "fine page")
	}))
	defer ok.Close()
	reset := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, _, _ := w.(http.Hijacker).Hijack()
		if tc, isTCP := c.(*net.TCPConn); isTCP {
			_ = tc.SetLinger(0)
		}
		c.Close()
	}))
	defer reset.Close()
	tl := NewSet(Config{Web: WebConfig{AllowLocal: []string{"127.0.0.1"}}}).Lookup("web_read", true)

	_, err := tl.Prepare(nil, `{"url":"http://example.com/page"}`)
	if err == nil || !strings.Contains(err.Error(), "https-only policy") || !strings.Contains(err.Error(), "not requested") {
		t.Fatalf("policy: %v", err)
	}
	p, err := tl.Prepare(nil, fmt.Sprintf(`{"url":%q}`, reset.URL))
	if err != nil {
		t.Fatal(err)
	}
	r := p.Run(context.Background())
	if !r.IsError || !strings.Contains(r.Output, strings.TrimPrefix(reset.URL, "http://")) || !strings.Contains(r.Output, "other sites may work") {
		t.Fatalf("reset: %+v", r)
	}
	if strings.Contains(strings.ToLower(r.Output), "web is unavailable") {
		t.Fatal("concluded the web is down")
	}
	p, _ = tl.Prepare(nil, fmt.Sprintf(`{"url":%q}`, ok.URL))
	if r := p.Run(context.Background()); r.IsError || !strings.Contains(r.Output, "fine page") || !r.Taints {
		t.Fatalf("ok: %+v", r)
	}
}

func TestLookupReview(t *testing.T) {
	cfg := WebConfig{AllowLocal: []string{"private.example", "local.example"}}
	for _, raw := range []string{"https://localhost", "https://local.example", "https://office.lan", "https://docs.example:9443", "https://example.org/?key=123", "https://127.0.0.1", "https://[::1]", "https://example.org/logout", "https://example.org/a%40b"} {
		u, err := url.Parse(raw)
		if err != nil || cfg.publicLookup(u, "") {
			t.Errorf("unreviewed %s", raw)
		}
	}
	u, _ := url.Parse("https://search.example/search")
	for _, q := range []string{"mail me@example.org", "127.0.0.1", "/work/notes", "555-333-1234", "abc%40example.com", "private records"} {
		if cfg.publicLookup(u, q) {
			t.Errorf("unreviewed %q", q)
		}
	}
	for _, ip := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.1", "100.100.100.200", "::ffff:192.168.0.1", "fd00::1", "64:ff9b::7f00:1", "::1"} {
		if publicAddress(net.ParseIP(ip)) {
			t.Errorf("public: %s", ip)
		}
	}
}

func TestPublicReadParameters(t *testing.T) {
	for _, raw := range []string{"https://example.org/?q=public+parks&page=2", "https://example.org/?format=json&lang=en", "https://timeapi.io/api/Time/current/zone?timeZone=Europe%2FMoscow"} {
		u, e := url.Parse(raw)
		if e != nil || !(WebConfig{}).publicLookup(u, "") {
			t.Error(raw)
		}
	}
	for _, p := range []string{"?q=sam%40example.org", "?q=secret", "?tz=bad", "?q=abc%2540example.org", "?sig=123", "?q=public&q=2", "?action=publish", "?page=234567890", "send?q=hi", "?q=%2Fwork%2Ftext", "?q=http%3A%2F%2Fexample.org"} {
		u, _ := url.Parse("https://example.org/" + p)
		if (WebConfig{}).publicLookup(u, "") {
			t.Error(p)
		}
	}
}
