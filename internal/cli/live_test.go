package cli

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type liveTransport func(*http.Request) (*http.Response, error)

func (f liveTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLiveCredentialBoundary(t *testing.T) {
	const secret = "synthetic-key"
	const base = "https://api.openai.com/v1"
	calls := 0
	code := 201
	mock := liveTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "POST" || r.URL.String() != liveURL || r.Header.Get("Authorization") != "Bearer "+secret {
			t.Fatal("unexpected destination or authorization")
		}
		b, _ := io.ReadAll(r.Body)
		for _, want := range []string{`"delegation":{"type":"client"}`, `"model":"gpt-live-1.2"`, `"store":false`, `"type":"webrtc"`} {
			if !strings.Contains(string(b), want) {
				t.Fatal(want)
			}
		}
		if strings.Contains(string(b), secret) {
			t.Fatal("key in payload")
		}
		return &http.Response{StatusCode: code, Header: http.Header{"Location": {"https://elsewhere.invalid/"}}, Body: io.NopCloser(strings.NewReader(`{"transport":{"sdp":"v=0\\r\\nanswer"},"extra":"synthetic-key"}`))}, nil
	})
	for _, url := range []string{"http://127.0.0.1/v1", "https://api.openai.com.evil.invalid/v1", base + "/proxy"} {
		p := testPaths(t)
		if err := SetupRole(p, "main", url, "example", secret); err != nil {
			t.Fatal(err)
		}
		if _, err := createLive(context.Background(), p, "offer", mock); err == nil {
			t.Fatal("accepted wrong endpoint")
		}
	}
	p := testPaths(t)
	if _, err := createLive(context.Background(), p, "offer", mock); err == nil || calls != 0 {
		t.Fatal("contacted provider without credential")
	}
	if err := SetupRole(p, "main", base, "example", secret); err != nil {
		t.Fatal(err)
	}
	for _, code = range []int{201, 401, 403, 307, 429, 500} {
		before := calls
		answer, err := createLive(context.Background(), p, "offer", mock)
		if (code == 201) != (err == nil) || calls != before+1 || strings.Contains(answer, secret) || err != nil && strings.Contains(err.Error(), secret) {
			t.Fatal("unexpected retry, status or secret disclosure", code)
		}
	}
}
