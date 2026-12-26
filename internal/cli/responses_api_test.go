package cli

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

// api = "responses" sends the role's own key to its endpoint's Responses API with the reasoning
// effort and the tools together; nothing about a ChatGPT plan or sign-in is involved.
func TestResponsesAPIWithKey(t *testing.T) {
	var got map[string]any
	var path, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n"+
			"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n\n")
	}))
	defer srv.Close()
	d := t.TempDir()
	p := config.Paths{AgentDir: filepath.Join(d, "agent"), ConfigDir: filepath.Join(d, "cfg"), Secrets: filepath.Join(d, "cfg", "secrets.toml"), Node: "n"}
	if err := SetupRole(p, "main", srv.URL+"/v1", "gpt-6-luna", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p.AgentDir, "config.toml")
	b, _ := os.ReadFile(f)
	if err := os.WriteFile(f, append(b, []byte("api = \"responses\"\nreasoning_effort = \"medium\"\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := load(globals{paths: p}, Env{Stderr: os.Stderr})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := l.model("main")
	if err != nil {
		t.Fatal(err)
	}
	if g, ok := c.(*chatgpt.Client); !ok || g.Auth != nil {
		t.Fatalf("client %T", c)
	}
	_, err = c.Stream(context.Background(), llm.Request{Model: "gpt-6-luna", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}},
		Tools: []llm.Tool{{Name: "t", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}}, func(llm.Event) {})
	if err != nil {
		t.Fatal(err)
	}
	if path != "/v1/responses" || auth != "Bearer synthetic-key" {
		t.Fatalf("sent to %s with %q", path, auth)
	}
	r, _ := got["reasoning"].(map[string]any)
	if r["effort"] != "medium" || len(got["tools"].([]any)) != 1 || got["reasoning_effort"] != nil {
		t.Fatalf("body %v", got)
	}
	if _, err := c.Stream(t.Context(), llm.Request{Model: "gpt-6-luna", ReasoningEffort: "high", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if r, _ := got["reasoning"].(map[string]any); r["effort"] != "high" {
		t.Fatal(got)
	}
	// Bad values are refused when the config loads.
	for _, bad := range []string{"api = \"assistants\"\n", "reasoning_effort = \"extreme\"\n"} {
		_ = os.WriteFile(f, append(b, []byte(bad)...), 0o644)
		if _, err := config.Load(f); err == nil || !strings.Contains(err.Error(), strings.SplitN(bad, " ", 2)[0]) {
			t.Fatalf("%q: %v", bad, err)
		}
	}
}

func TestDocumentedOpenAIEffortLevels(t *testing.T) {
	for _, tc := range []struct {
		model     string
		responses bool
		want      []string
	}{
		{"gpt-6.2-sol", true, []string{"low", "medium", "high", "xhigh", "max"}},
		{"gpt-6.3-astra", false, []string{"low", "medium", "high", "xhigh"}},
		{"gpt-6-luna", false, []string{"none"}},
		{"gpt-6-luna-third-party", true, nil},
	} {
		model := llm.ModelChoice{ID: tc.model, Efforts: officialAPIEfforts(tc.model, tc.responses)}
		if got := model.ReasoningLevels(); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v; want %v", tc.model, got, tc.want)
		}
	}
}

type mockProtocol func(*http.Request) (*http.Response, error)

func (f mockProtocol) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The mock never resolves or contacts the public endpoint.
func TestExistingOpenAIProtocolAndSessionOverride(t *testing.T) {
	const base = "https://api.openai.com/v1/"
	p := testPaths(t)
	if err := SetupRole(p, "main", base, "gpt-6.2-sol", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	old, _ := os.ReadFile(p.ConfigFile())
	l, err := load(globals{paths: p}, Env{Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"main", "cheap", "compaction"} {
		c, _, err := l.model(role)
		if err != nil {
			t.Fatal(err)
		}
		a, ok := c.(automaticOpenAI)
		if !ok {
			t.Fatalf("%s: %T", role, c)
		}
		for _, model := range []string{"gpt-6.2-sol", "gpt-6.2-sol-custom", "gpt-4.1-mini"} {
			calls := 0
			hc := &http.Client{Transport: mockProtocol(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "api.openai.com" || r.Header.Get("Authorization") != "Bearer synthetic-key" {
					t.Fatal("wrong host or credential")
				}
				var got map[string]any
				if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
					t.Fatal(err)
				}
				if got["model"] != model || len(got["tools"].([]any)) != 1 {
					t.Fatal(got)
				}
				body := "data: [DONE]\n\n"
				if model == "gpt-6.2-sol" {
					if r.URL.Path != "/v1/responses" || got["reasoning"].(map[string]any)["effort"] != "high" || got["reasoning_effort"] != nil {
						t.Fatal(r.URL, got)
					}
					body = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{}}\n\n"
				} else if r.URL.Path != "/v1/chat/completions" || got["reasoning_effort"] != "high" {
					t.Fatal(r.URL, got)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
			})}
			a.chat.HTTP, a.responses.HTTP = hc, hc
			_, err = c.Stream(t.Context(), llm.Request{Model: model, ReasoningEffort: "high", Messages: []llm.Message{{Role: llm.RoleUser, Content: "what model is running"}}, Tools: []llm.Tool{{Name: "time", Parameters: json.RawMessage(`{"type":"object"}`)}}}, nil)
			if err != nil || calls != 1 {
				t.Fatalf("%s: %v (%d calls)", model, err, calls)
			}
		}
	}
	now, _ := os.ReadFile(p.ConfigFile())
	if string(now) != string(old) {
		t.Fatal("automatic routing rewrote existing config")
	}
	for _, bad := range []string{"https://api.openai.com.evil.invalid/v1", "https://api.openai.com/v1/proxy", "http://api.openai.com/v1", "https://api.openai.com:8443/v1", "https://other@api.openai.com/v1"} {
		if officialBase(bad) {
			t.Fatal(bad)
		}
	}
}

func TestProtocolSaveAndRedirectIsolation(t *testing.T) {
	d := t.TempDir()
	p := config.Paths{AgentDir: d + "/agent", ConfigDir: d + "/config", Secrets: d + "/config/secrets.toml", Node: "fixture"}
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("redirect reached a second endpoint") }))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, dst.URL, 307) }))
	defer src.Close()
	base := src.URL + "/v1"
	for _, api := range []string{"auto", "responses", "chat"} {
		if err := SetupRoleOptions(p, "main", base, "gpt-6.2-sol", "synthetic-key", ModelOptions{API: api, ReasoningEffort: "medium"}); err != nil {
			t.Fatal(err)
		}
		if err := SetupRole(p, "main", base, "gpt-6.2-sol", ""); err != nil {
			t.Fatal(err)
		}
		l, err := load(globals{paths: p}, Env{Stderr: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		c, m, err := l.model("main")
		if err != nil {
			t.Fatal(err)
		}
		_, resp := c.(*chatgpt.Client)
		if resp != (api == "responses") || m.ReasoningEffort != "medium" || m.Key != "main" {
			t.Fatalf("%T %+v", c, m)
		}
		if _, err = c.Stream(t.Context(), llm.Request{Model: m.Model}, nil); err == nil {
			t.Fatal("followed redirect")
		}
		if _, err = ListModelsFor(t.Context(), p, "main", base, ""); err == nil {
			t.Fatal("catalog redirect")
		}
	}
	if err := SetupRoleOptions(p, "main", base, "gpt-6.2-sol", "", ModelOptions{API: "auto", ReasoningEffort: "default"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.API != "" || m.ReasoningEffort != "" || m.Key != "main" {
		t.Fatal(m)
	}
}

func TestRoleProtocolMigrationAndCredentialIsolation(t *testing.T) {
	p := testPaths(t)
	const a = "https://api.openai.com/v1"
	const b = "https://compatible.invalid/v1"
	if err := SetupRole(p, "main", a, "gpt-6.2-sol", "first-key"); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p.ConfigFile(), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("max_tokens = 700\nstream_usage = false\n")
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	if err := SetupRoleOptions(p, "main", a, "gpt-6.2-sol", "", ModelOptions{API: "chat", ReasoningEffort: "low"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.API != "chat" || m.ReasoningEffort != "low" || m.MaxTokens != 700 || m.WantsStreamUsage() {
		t.Fatal(m)
	}
	if err := SetupRole(p, "cheap", a, "gpt-6.2-sol", ""); err != nil {
		t.Fatal(err)
	}
	if err := SetupRole(p, "main", b, "gpt-6.2-sol", "new-provider-key"); err != nil {
		t.Fatal(err)
	}
	if savedKeyFor(p, "cheap", a) != "first-key" || savedKeyFor(p, "main", b) != "new-provider-key" {
		t.Fatal("credential crossed provider boundary")
	}
	if m, _ := ModelOf(p, "main"); m.API != "" || m.ReasoningEffort != "" || m.MaxTokens != 0 {
		t.Fatal("old provider options crossed endpoints")
	}
	if !ChangeRunnerPlan(t.Context(), p, "plan-model", func() error { return nil }) {
		t.Fatal("plan setup")
	}
	if err := SetupRoleOptions(p, "main", a, "gpt-6.2-sol", "runner-key", ModelOptions{API: "responses", ReasoningEffort: "medium"}); err != nil {
		t.Fatal(err)
	}
	if m, source, _ := RunnerMain(p); m.API != "responses" || m.Provider != "" || source != "runner" {
		t.Fatal("plan mixed with API")
	}
	if savedKeyFor(p, "main", a) != "runner-key" || savedKeyFor(p, "cheap", a) != "first-key" {
		t.Fatal("shared credential overwritten")
	}
}
