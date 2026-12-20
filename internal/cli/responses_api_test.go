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
	for _, bad := range []string{"api = \"assistants\"\n", "reasoning_effort = \"max\"\n"} {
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
