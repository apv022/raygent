package openai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/apv022/raygent/internal/llm"
)

// toServer sends every request to srv, whatever host the client names (so a client can
// believe it talks to api.openai.com while a mock answers).
type toServer struct{ srv *url.URL }

func (t toServer) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = t.srv.Scheme, t.srv.Host
	return http.DefaultTransport.RoundTrip(r)
}

// GPT-6 Luna with tools on OpenAI's Chat Completions gets reasoning_effort "none" (the only
// effort it takes with tools there); without tools, or on another provider, nothing is added;
// an explicit other effort with tools fails before anything is sent.
func TestLunaToolsRequestShape(t *testing.T) {
	var mu sync.Mutex
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		mu.Lock()
		bodies = append(bodies, m)
		mu.Unlock()
		if auth := r.Header.Get("Authorization"); auth != "Bearer synthetic-key" {
			t.Errorf("auth %q", auth)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	hc := &http.Client{Transport: toServer{u}}
	tools := []llm.Tool{{Name: "calendar_agenda", Description: "agenda", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}
	msgs := []llm.Message{{Role: llm.RoleUser, Content: "next exam?"}}
	send := func(base, effort, model string, withTools bool, override ...string) (map[string]any, error) {
		mu.Lock()
		n := len(bodies)
		mu.Unlock()
		c := &Client{BaseURL: base, APIKey: "synthetic-key", HTTP: hc, ReasoningEffort: effort}
		req := llm.Request{Model: model, Messages: msgs}
		if len(override) != 0 {
			req.ReasoningEffort = override[0]
		}
		if withTools {
			req.Tools = tools
		}
		_, err := c.Stream(context.Background(), req, func(llm.Event) {})
		mu.Lock()
		defer mu.Unlock()
		if len(bodies) == n {
			return nil, err
		}
		return bodies[len(bodies)-1], err
	}
	b, err := send("https://api.openai.com/v1", "", "gpt-6-luna", true)
	if err != nil || b["reasoning_effort"] != "none" || len(b["tools"].([]any)) != 1 {
		t.Fatalf("luna+tools: %v %v", b, err)
	}
	if b, err = send("https://api.openai.com/v1", "", "gpt-6-luna", false); err != nil || b["reasoning_effort"] != nil {
		t.Fatalf("luna without tools: %v %v", b, err)
	}
	if b, err = send("https://openrouter.ai/api/v1", "", "gpt-6-luna", true); err != nil || b["reasoning_effort"] != nil {
		t.Fatalf("another provider got an OpenAI setting: %v %v", b, err)
	}
	if b, err = send("https://api.openai.com/v1", "", "gpt-4.1", true); err != nil || b["reasoning_effort"] != nil {
		t.Fatalf("another OpenAI model got it: %v %v", b, err)
	}
	if b, err = send("https://api.openai.com/v1", "low", "gpt-4.1", true); err != nil || b["reasoning_effort"] != "low" {
		t.Fatalf("a configured effort: %v %v", b, err)
	}
	if b, err = send("https://api.openai.com/v1", "low", "gpt-6.2-sol", true, "high"); err != nil || b["reasoning_effort"] != "high" {
		t.Fatalf("a request-level override with tools: %v %v", b, err)
	}
	b, err = send("https://api.openai.com/v1", "", "gpt-6-luna", true, "high")
	var ce *CompatError
	if b != nil || !errors.As(err, &ce) || !strings.Contains(err.Error(), `api = "responses"`) {
		t.Fatalf("luna+tools+high: sent %v, err %v", b, err)
	}
}

// A 400 about reasoning says what to change, and is not retried without the owner's effort.
func TestReasoning400IsActionable(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		http.Error(w, `{"error":{"message":"reasoning_effort is not supported with tools"}}`, 400)
	}))
	defer srv.Close()
	_, err := (&Client{BaseURL: srv.URL, ReasoningEffort: "high"}).Stream(t.Context(), llm.Request{Model: "m"}, nil)
	if llm.KindOf(err) != llm.ErrInvalid || !strings.Contains(err.Error(), `api = "responses"`) || n != 1 {
		t.Fatal(err, n)
	}
}
