package llm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// DefaultRetries is how often a call is sent again before any of its answer arrived.
	DefaultRetries = 4
	// DefaultIdle is how long a stream may be silent; a ping or comment counts as life.
	DefaultIdle = 5 * time.Minute
	// localIdle is DefaultIdle for a model on the owner's own network, which can take long to
	// load and to read a big prompt before its first byte.
	localIdle = 30 * time.Minute
	// maxWait is the longest wait inside one call. A longer Retry-After goes back to the loop.
	maxWait = time.Minute
)

// ErrTruncated means the stream ended before the server said it was done.
var ErrTruncated = errors.New("the model's stream ended before the answer was complete")

// ErrIdle means the stream went silent for too long.
var ErrIdle = errors.New("the model's stream went silent")

// Transport is shared by every model client, so connections are kept between calls. It honours
// HTTPS_PROXY: TLS stays end to end through a proxy.
var Transport = newTransport(http.ProxyFromEnvironment)

// DirectTransport ignores proxy settings, for the ChatGPT sign-in's tokens.
var DirectTransport = newTransport(nil)

func newTransport(proxy func(*http.Request) (*url.URL, error)) *http.Transport {
	return &http.Transport{
		Proxy:                 proxy,
		DialContext:           (&net.Dialer{Timeout: 20 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ExpectContinueTimeout: time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       90 * time.Second,
	}
}

// Call is one streamed model call to one endpoint, with the retry policy all adapters share:
// a failure before any output is sent again here; after output it goes back to the loop as
// ErrRetry with the text so far.
type Call struct {
	HTTP    *http.Client // nil: Transport, no overall timeout
	Retries int          // 0: DefaultRetries; negative: none
	Idle    time.Duration
	Sleep   func(context.Context, time.Duration) error // nil: SleepContext
	Secrets []string                                   // never shown in an error

	// Request builds the request of the next attempt.
	Request func(context.Context) (*http.Request, error)
	// Read reads a successful answer's body.
	Read func(body io.Reader, emit func(Event)) (*Response, error)
	// Fix may change what Request builds after a refusal, and reports whether to send again at
	// once. It ends the retries by returning false. body is the refusal's, bounded.
	Fix func(e *Error, body []byte) bool
	// Refine may adjust the classification of a refusal.
	Refine func(e *Error, body []byte)
}

// Do runs the call.
func (c *Call) Do(ctx context.Context, onEvent func(Event)) (*Response, error) {
	retries := c.Retries
	if retries == 0 {
		retries = DefaultRetries
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = SleepContext
	}
	var (
		output  bool
		partial strings.Builder
	)
	emit := func(e Event) {
		if e.Kind != EventRetry {
			output = true
		}
		if e.Kind == EventText {
			partial.WriteString(e.Text)
		}
		if onEvent != nil {
			onEvent(e)
		}
	}
	for attempt, fixes := 0, 0; ; {
		resp, body, err := c.once(ctx, emit)
		if err == nil {
			return resp, nil
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var e *Error
		if !errors.As(err, &e) {
			return nil, err
		}
		if output {
			e.Partial = partial.String()
			return nil, err
		}
		if c.Fix != nil && fixes < 6 && c.Fix(e, body) {
			fixes++
			continue
		}
		if e.Kind != ErrRetry || attempt >= retries || e.RetryAfter > maxWait {
			return nil, err
		}
		wait := Backoff(attempt, e.RetryAfter)
		attempt++
		emit(Event{Kind: EventRetry, Text: fmt.Sprintf("%s. Trying again in %s (%d of %d).",
			strings.TrimRight(e.Error(), "."), wait.Round(100*time.Millisecond), attempt, retries)})
		if err := sleep(ctx, wait); err != nil {
			return nil, err
		}
	}
}

// once makes one attempt.
func (c *Call) once(parent context.Context, emit func(Event)) (*Response, []byte, error) {
	ctx, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	r, err := c.Request(ctx)
	if err != nil {
		return nil, nil, err
	}
	idle := c.Idle
	if idle == 0 {
		idle = DefaultIdle
		if LocalHost(r.URL.Hostname()) {
			idle = localIdle
		}
	}
	timer := time.AfterFunc(idle, func() { cancel(ErrIdle) })
	defer timer.Stop()
	alive, _ := parent.Value(aliveKey{}).(func())
	if alive == nil {
		alive = func() {}
	}
	alive()
	fail := func(err error) error {
		var e *Error
		switch {
		case parent.Err() != nil:
			return parent.Err()
		case errors.Is(context.Cause(ctx), ErrIdle):
			return &Error{Kind: ErrRetry, Err: fmt.Errorf("%w for %s", ErrIdle, idle)}
		case errors.As(err, &e):
			return err
		}
		return transportError(r.URL.Host, err)
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Transport: Transport}
	}
	resp, err := DoAPIRequest(hc, r)
	if err != nil {
		return nil, nil, fail(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		e, body := httpError(resp, c.Secrets...)
		if c.Refine != nil {
			c.Refine(e, body)
		}
		return nil, body, e
	}
	out, err := c.Read(&liveReader{r: resp.Body, timer: timer, idle: idle, alive: alive}, emit)
	if err != nil {
		if errors.Is(err, ErrTruncated) {
			err = &Error{Kind: ErrRetry, Err: err}
		}
		return nil, nil, fail(err)
	}
	return out, nil, nil
}

// liveReader pushes the idle timer back whenever bytes arrive.
type liveReader struct {
	r     io.Reader
	timer *time.Timer
	idle  time.Duration
	alive func()
}

func (l *liveReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p)
	if n > 0 {
		l.timer.Reset(l.idle)
		l.alive()
	}
	return n, err
}

type aliveKey struct{}

// WithAlive has every Call under ctx call f when an attempt starts and whenever bytes arrive. The
// events alone do not show life: a model that writes a long file into a tool call, or a server
// that only sends pings while it reads the prompt, causes none for a long time.
func WithAlive(ctx context.Context, f func()) context.Context {
	return context.WithValue(ctx, aliveKey{}, f)
}

// Backoff is the wait before attempt+1: 1, 2, 4... seconds up to 30, give or take a fifth, and
// never shorter than the server asked for.
func Backoff(attempt int, retryAfter time.Duration) time.Duration {
	d := min(time.Second<<min(attempt, 10), 30*time.Second)
	d += time.Duration((rand.Float64()*0.4 - 0.2) * float64(d))
	return max(d, retryAfter)
}

// SleepContext waits for d or until ctx ends.
func SleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// tailnet is the range Tailscale and other carriers of private networks give out.
var tailnet = netip.MustParsePrefix("100.64.0.0/10")

// LocalHost reports whether host is this machine or a private network's: a model there is the
// owner's own, often on slow hardware.
func LocalHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || tailnet.Contains(ip)
	}
	host = strings.ToLower(host)
	return host == "localhost" || !strings.Contains(host, ".") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".lan") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".ts.net")
}

// Quirks remembers, for the life of the process, which optional request fields an endpoint
// refuses, so each costs one failed request and no more.
type Quirks struct {
	mu sync.Mutex
	m  map[string]bool
}

// Off reports whether endpoint refused field.
func (q *Quirks) Off(endpoint, field string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.m[endpoint+"\x00"+field]
}

// Refuse records that endpoint refuses field.
func (q *Quirks) Refuse(endpoint, field string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.m == nil {
		q.m = map[string]bool{}
	}
	q.m[endpoint+"\x00"+field] = true
}

// Allow forgets a refusal that turned out to have another cause.
func (q *Quirks) Allow(endpoint, field string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.m, endpoint+"\x00"+field)
}

// Mentions reports whether a refusal of the request's shape (400 or 422) names one of words.
func (e *Error) Mentions(body []byte, words ...string) bool {
	if e.Status != http.StatusBadRequest && e.Status != http.StatusUnprocessableEntity {
		return false
	}
	text := strings.ToLower(string(body))
	for _, w := range words {
		if strings.Contains(text, strings.ToLower(w)) {
			return true
		}
	}
	return false
}
