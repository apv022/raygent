package egress

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// harness runs a Proxy on a Unix socket and gives an http.Client that uses it.
type harness struct {
	t       *testing.T
	sock    string
	mu      sync.Mutex
	records []Record
	asked   []string
}

func newHarness(t *testing.T, p *Proxy, decide Decision) *harness {
	t.Helper()
	h := &harness{t: t, sock: filepath.Join(t.TempDir(), "egress.sock")}
	p.Decide = func(s, host string, port int) (bool, string) {
		h.mu.Lock()
		h.asked = append(h.asked, fmt.Sprintf("%s %s:%d", s, host, port))
		h.mu.Unlock()
		return decide(s, host, port)
	}
	p.Log = func(r Record) {
		h.mu.Lock()
		h.records = append(h.records, r)
		h.mu.Unlock()
	}
	l, err := net.Listen("unix", h.sock)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- p.Serve(ctx, l, "s1") }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	return h
}

// client returns an HTTP client whose proxy is the Unix socket.
func (h *harness) client(insecureTLS bool) *http.Client {
	tr := &http.Transport{
		Proxy: http.ProxyURL(&url.URL{Scheme: "http", Host: "proxy.invalid:3128"}),
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", h.sock)
		},
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: insecureTLS},
		DisableKeepAlives: true,
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}
}

func (h *harness) waitRecords(n int) []Record {
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		h.mu.Lock()
		if len(h.records) >= n {
			r := append([]Record(nil), h.records...)
			h.mu.Unlock()
			return r
		}
		h.mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	h.t.Fatalf("wanted %d records, have %d", n, len(h.records))
	return nil
}

// fakeDNS maps names to addresses; the test servers listen on loopback, so the
// tests that must reach them allow loopback through CheckIP.
func fakeDNS(m map[string]string) func(context.Context, string) ([]netip.Addr, error) {
	return func(_ context.Context, host string) ([]netip.Addr, error) {
		a, ok := m[host]
		if !ok {
			return nil, fmt.Errorf("no such host %s", host)
		}
		return []netip.Addr{netip.MustParseAddr(a)}, nil
	}
}

func allowLoopback(a netip.Addr) (bool, string) {
	if a.IsLoopback() {
		return true, ""
	}
	return PublicOnly(a)
}

func allowAll(string, string, int) (bool, string) { return true, "test allows all" }

func TestHTTPForwardAllowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("Proxy-Authorization was forwarded")
		}
		fmt.Fprintf(w, "host=%s path=%s", r.Host, r.URL.Path)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	h := newHarness(t, &Proxy{CheckIP: allowLoopback, Resolve: fakeDNS(map[string]string{"api.example.test": "127.0.0.1"})}, allowAll)

	req, _ := http.NewRequest("GET", "http://api.example.test:"+port+"/hello", nil)
	req.Header.Set("Proxy-Authorization", "secret")
	resp, err := h.client(false).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || string(body) != "host=api.example.test:"+port+" path=/hello" {
		t.Fatalf("got %d %q", resp.StatusCode, body)
	}
	r := h.waitRecords(1)[0]
	if !r.Allowed || r.Session != "s1" || r.Host != "api.example.test" || r.Method != "GET" || r.Addr != "127.0.0.1:"+port {
		t.Fatalf("record %+v", r)
	}
	if r.BytesOut == 0 || r.BytesIn == 0 {
		t.Fatalf("byte counts not recorded: %+v", r)
	}
}

func TestConnectAllowedNoInterception(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "tls ok")
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	h := newHarness(t, &Proxy{CheckIP: allowLoopback, Resolve: fakeDNS(map[string]string{"secure.example.test": "127.0.0.1"})}, allowAll)

	// The client verifies the test server's own certificate: had the proxy
	// intercepted TLS, verification against srv's pool would fail.
	c := h.client(false)
	c.Transport.(*http.Transport).TLSClientConfig = &tls.Config{RootCAs: srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, ServerName: "example.com"}
	resp, err := c.Get("https://secure.example.test:" + port + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(body) != "tls ok" {
		t.Fatalf("body %q", body)
	}
	r := h.waitRecords(1)[0]
	if !r.Allowed || r.Method != "CONNECT" || r.Host != "secure.example.test" || r.BytesIn == 0 || r.BytesOut == 0 {
		t.Fatalf("record %+v", r)
	}
}

func TestDeniedByRules(t *testing.T) {
	dialled := false
	p := &Proxy{
		Resolve: fakeDNS(map[string]string{"evil.example.test": "93.184.215.14"}),
		Dial: func(context.Context, string, string) (net.Conn, error) {
			dialled = true
			return nil, fmt.Errorf("must not dial")
		},
	}
	h := newHarness(t, p, func(_, host string, _ int) (bool, string) { return false, "no rule allows " + host })
	resp, err := h.client(false).Get("http://evil.example.test/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(resp.Header.Get("X-Raygent-Egress"), "no rule allows") {
		t.Fatalf("got %d %v", resp.StatusCode, resp.Header)
	}
	_, err = h.client(false).Get("https://evil.example.test/")
	if err == nil {
		t.Fatal("CONNECT to a denied host succeeded")
	}
	rs := h.waitRecords(2)
	for _, r := range rs {
		if r.Allowed || r.Addr != "" {
			t.Fatalf("record %+v", r)
		}
	}
	if dialled {
		t.Fatal("proxy dialled a denied host")
	}
	if h.asked[0] != "s1 evil.example.test:80" || h.asked[1] != "s1 evil.example.test:443" {
		t.Fatalf("asked %v", h.asked)
	}
}

// A host the rules allow but that resolves to the metadata address is refused
// by the proxy itself, without dialling.
func TestMetadataAfterResolution(t *testing.T) {
	dialled := false
	p := &Proxy{
		Resolve: fakeDNS(map[string]string{"innocent.example.test": "169.254.169.254", "lan.example.test": "10.1.2.3", "ula.example.test": "fd00:ec2::254"}),
		Dial: func(context.Context, string, string) (net.Conn, error) {
			dialled = true
			return nil, fmt.Errorf("must not dial")
		},
	}
	h := newHarness(t, p, allowAll)
	for _, u := range []string{"http://innocent.example.test/latest/meta-data/", "http://lan.example.test/", "http://ula.example.test/", "http://169.254.169.254/", "http://127.0.0.1:7420/"} {
		resp, err := h.client(false).Get(u)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s: status %d", u, resp.StatusCode)
		}
	}
	if _, err := h.client(false).Get("https://innocent.example.test/"); err == nil {
		t.Fatal("CONNECT to metadata succeeded")
	}
	for _, r := range h.waitRecords(6) {
		if r.Allowed {
			t.Fatalf("record %+v", r)
		}
	}
	if dialled {
		t.Fatal("proxy dialled a refused address")
	}
}

func TestNotAProxyRequest(t *testing.T) {
	h := newHarness(t, &Proxy{}, allowAll)
	c, err := net.Dial("unix", h.sock)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	io.WriteString(c, "GET /relative HTTP/1.1\r\nHost: x\r\n\r\n")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if len(h.asked) != 0 {
		t.Fatal("rules asked for a non-proxy request")
	}
}

func TestIPPolicies(t *testing.T) {
	cases := []struct {
		ip              string
		public, noLocal bool
	}{
		{"1.1.1.1", true, true},
		{"2606:4700:4700::1111", true, true},
		{"127.0.0.1", false, false},
		{"::1", false, false},
		{"169.254.169.254", false, false},
		{"fe80::1", false, false},
		{"0.0.0.0", false, false},
		{"::", false, false},
		{"224.0.0.1", false, false},
		{"255.255.255.255", false, false},
		{"::ffff:169.254.169.254", false, false},
		{"64:ff9b::a9fe:a9fe", false, false}, // NAT64 of 169.254.169.254
		{"64:ff9b::101:101", true, true},     // NAT64 of 1.1.1.1
		{"10.0.0.1", false, true},
		{"192.168.1.1", false, true},
		{"172.16.0.1", false, true},
		{"fd12::1", false, true},
		{"100.100.100.200", false, true},
		{"fd00:ec2::254", false, false},
	}
	for _, c := range cases {
		a := netip.MustParseAddr(c.ip)
		if got, _ := PublicOnly(a); got != c.public {
			t.Errorf("PublicOnly(%s) = %v", c.ip, got)
		}
		if got, _ := NoLocal(a); got != c.noLocal {
			t.Errorf("NoLocal(%s) = %v", c.ip, got)
		}
	}
}
