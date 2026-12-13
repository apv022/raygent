package tools

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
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

func TestGrantToolsAreNeverShellOrFiles(t *testing.T) {
	s := NewSet(Config{})
	for _, tl := range s.ForGrants(GrantNames) {
		switch tl.Def().Name {
		case "shell", "read", "write", "edit", "list", "fetch", "sol", "sol_call", "sol_actions", "delegate":
			t.Errorf("grant tool %s is a node tool", tl.Def().Name)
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
	tl := NewSet(Config{Web: WebConfig{AllowLocal: []string{"127.0.0.1"}}}).Lookup("web_read")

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
