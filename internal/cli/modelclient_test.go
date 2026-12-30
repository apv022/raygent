package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/llm/anthropic"
	"github.com/apv022/raygent/internal/llm/google"
)

// vendor answers Anthropic's and Gemini's model lists and one-line answers, and records which
// key came with each request.
func vendor(t *testing.T) (*httptest.Server, func() []string) {
	var mu sync.Mutex
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.URL.Path+" "+r.Header.Get("x-api-key")+r.Header.Get("x-goog-api-key")+r.Header.Get("Authorization"))
		mu.Unlock()
		switch {
		case r.URL.Path == "/v1/models":
			io.WriteString(w, `{"data":[{"id":"claude-opus-5-6","max_input_tokens":1000000}]}`)
		case r.URL.Path == "/v1beta/models":
			io.WriteString(w, `{"models":[{"name":"models/gemini-3.5-flash"}]}`)
		case strings.HasSuffix(r.URL.Path, "/messages"):
			io.WriteString(w, `data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":"claude here"}}`+"\n\n"+
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":3,"output_tokens":2}}`+"\n\n"+`data: {"type":"message_stop"}`+"\n\n")
		case strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
			io.WriteString(w, `data: {"candidates":[{"content":{"parts":[{"text":"gemini here"}]},"finishReason":"STOP"}]}`+"\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), seen...) }
}

func TestNativeProvidersEndToEnd(t *testing.T) {
	for provider, tc := range map[string]struct{ model, says, list string }{
		"anthropic": {"claude-opus-5-6", "claude here", "claude-opus-5-6"},
		"google":    {"gemini-3.5-flash", "gemini here", "gemini-3.5-flash"},
	} {
		t.Run(provider, func(t *testing.T) {
			srv, seen := vendor(t)
			p := testPaths(t)
			p.Secrets = p.ConfigDir + "/secrets.toml"
			if err := SetupRoleOptions(p, "main", srv.URL, tc.model, "synthetic-key", ModelOptions{Provider: provider, API: "auto", ReasoningEffort: "max"}); err != nil {
				t.Fatal(err)
			}
			m, ok := ModelOf(p, "main")
			if !ok || m.Provider != provider || m.ReasoningEffort != "max" {
				t.Fatalf("%+v", m)
			}
			b, err := BuildCore(CoreOptions{Paths: p, ProjectOnly: true})
			if err != nil {
				t.Fatal(err)
			}
			defer b.Agent.Close()
			if list, err := b.Models(t.Context()); err != nil || len(list) != 1 || list[0] != tc.list {
				t.Fatal(list, err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			s, err := b.Agent.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient, Mode: core.ModeChat})
			if err != nil {
				t.Fatal(err)
			}
			if out, err := b.Agent.Wait(ctx, s.ID); err != nil || out != tc.says {
				t.Fatal(out, err)
			}
			// Saving another model on the same endpoint keeps the provider and the key.
			if err := SetupRole(p, "main", srv.URL+"/", "other-model", ""); err != nil {
				t.Fatal(err)
			}
			if m, _ := ModelOf(p, "main"); m.Provider != provider || m.Key != "main" {
				t.Fatalf("%+v", m)
			}
			// The settings panel lists with the saved key, and sends it nowhere else.
			if list, err := ListModelsFor(ctx, p, "main", srv.URL, ""); err != nil || len(list) != 1 {
				t.Fatal(list, err)
			}
			other, otherSeen := vendor(t)
			_, _ = ListModelsFor(ctx, p, "main", other.URL, "")
			if err := SetupRole(p, "main", other.URL, "m", ""); err == nil {
				t.Fatal("the key moved to another endpoint")
			}
			for _, s := range seen() {
				if !strings.HasSuffix(s, " synthetic-key") {
					t.Error(s)
				}
			}
			for _, s := range otherSeen() {
				if strings.Contains(s, "synthetic-key") {
					t.Error("leaked:", s)
				}
			}
		})
	}
}

func TestProviderIsKnownByItsOwnAddress(t *testing.T) {
	for base, want := range map[string]string{
		"https://api.anthropic.com":                                "anthropic",
		"https://API.anthropic.com/":                               "anthropic",
		"https://generativelanguage.googleapis.com":                "google",
		"https://api.anthropic.com/v1":                             "", // its OpenAI-compatible endpoint, as before
		"https://generativelanguage.googleapis.com/v1beta/openai/": "",
		"https://api.anthropic.com.evil.invalid":                   "",
		"http://127.0.0.1:11434/v1":                                "",
	} {
		p := testPaths(t)
		if err := SetupRole(p, "main", base, "m", "synthetic-key"); err != nil {
			t.Fatal(err)
		}
		if m, _ := ModelOf(p, "main"); m.Provider != want {
			t.Errorf("%s: %q", base, m.Provider)
		}
	}
	l := &loaded{cfg: &config.Config{Models: map[string]config.ModelConfig{"main": {Provider: "anthropic", Model: "m"}, "cheap": {Provider: "google", Model: "m"}}}}
	if c, _, _ := l.model("main"); c.(*anthropic.Client) == nil {
		t.Fatal()
	}
	if c, _, _ := l.model("cheap"); c.(*google.Client) == nil {
		t.Fatal()
	}
}

func TestModelChangeDropsItsWindow(t *testing.T) {
	p := testPaths(t)
	if err := SetupRole(p, "main", "http://127.0.0.1:1/v1", "one", ""); err != nil {
		t.Fatal(err)
	}
	f, _ := os.ReadFile(p.ConfigFile())
	_ = os.WriteFile(p.ConfigFile(), append(f, "context_window = 32000\nmax_tokens = 500\n"...), 0o644)
	if err := SetupRole(p, "main", "http://127.0.0.1:1/v1", "one", ""); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.ContextWindow != 32000 {
		t.Fatalf("%+v", m)
	}
	if err := setModelName(p.ConfigFile(), "main", "one"); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.ContextWindow != 32000 {
		t.Fatalf("%+v", m)
	}
	if err := setModelName(p.ConfigFile(), "main", "two"); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.ContextWindow != 0 || m.MaxTokens != 500 || m.Model != "two" {
		t.Fatalf("%+v", m)
	}
}

func TestWindows(t *testing.T) {
	var w windows
	plan, api := config.ModelConfig{Provider: "chatgpt", Model: "gpt-6-astra"}, config.ModelConfig{Model: "local", BaseURL: "http://127.0.0.1:1/v1"}
	if w.of("p", plan, "gpt-6-astra") != 272_000 || w.of("a", api, "gpt-6-astra") != 1_050_000 || w.of("a", api, "local") != 0 {
		t.Fatal("tables")
	}
	w.learn("a", "local", 8192)
	if w.of("a", api, "local") != 8192 || w.of("b", api, "local") != 0 {
		t.Fatal("learned")
	}
	api.ContextWindow = 4096
	if w.of("a", api, "local") != 4096 {
		t.Fatal("the config wins")
	}

	for name, h := range map[string]map[string]string{
		"openrouter": {"/v1/models": `{"data":[{"id":"m","context_length":64000}]}`},
		"vllm":       {"/v1/models": `{"data":[{"id":"m","max_model_len":64000}]}`},
		"llama.cpp":  {"/v1/models": `{"data":[{"id":"m","meta":{"n_ctx_train":128000}}]}`, "/props": `{"default_generation_settings":{"n_ctx":64000}}`},
		"ollama":     {"/v1/models": `{"data":[{"id":"m"}]}`, "/api/ps": `{"models":[{"name":"m:latest","context_length":64000}]}`},
		"lm studio":  {"/v1/models": `{"data":[{"id":"m"}]}`, "/api/v0/models": `{"data":[{"id":"m","max_context_length":128000,"loaded_context_length":64000}]}`},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, ok := h[r.URL.Path]
			if !ok {
				http.NotFound(w, r)
			}
			io.WriteString(w, body)
		}))
		p := testPaths(t)
		_ = SetupRole(p, "main", srv.URL+"/v1", "m", "")
		l, err := load(globals{paths: p}, Env{Stderr: io.Discard})
		if err != nil {
			t.Fatal(err)
		}
		c, mc, _ := l.model("main")
		if got := askWindows(t.Context(), c, mc, "", "m")["m"]; got != 64000 {
			t.Errorf("%s: %d", name, got)
		}
		srv.Close()
	}
}

type scripted struct {
	models []string
	err    error
}

func (s *scripted) Stream(_ context.Context, r llm.Request, _ func(llm.Event)) (*llm.Response, error) {
	s.models = append(s.models, r.Model+" "+r.ReasoningEffort)
	if s.err != nil {
		return nil, s.err
	}
	return &llm.Response{}, nil
}

func TestOnOwnNetwork(t *testing.T) {
	for base, want := range map[string]bool{"http://100.101.1.2:11434/v1": true, "http://homeserver:8080/v1": true, "https://api.example.com/v1": false, "": false} {
		if onOwnNetwork(config.ModelConfig{BaseURL: base}) != want {
			t.Errorf("%q: %v", base, !want)
		}
	}
}

func TestFallbackOnlyWhileTheProviderIsDown(t *testing.T) {
	down := &llm.Error{Kind: llm.ErrRetry, Status: 503, Err: errors.New("down")}
	main, spare := &scripted{err: down}, &scripted{}
	learned := 0
	c := &roleClient{Client: main, log: slog.New(slog.DiscardHandler), learn: func(_ string, n int) { learned = n }, grown: func(string) {},
		fallback: func() (llm.Client, config.ModelConfig, error) {
			return spare, config.ModelConfig{Model: "spare"}, nil
		}}
	said := ""
	send := func() (*llm.Response, error) {
		return c.Stream(t.Context(), llm.Request{Model: "big", ReasoningEffort: "high"}, func(e llm.Event) { said += e.Text })
	}
	for range 2 {
		if r, err := send(); err != nil || r.Model != "spare" {
			t.Fatal(r, err)
		}
	}
	if len(main.models) != 1 || len(spare.models) != 2 || spare.models[0] != "spare " || !strings.Contains(said, "spare, the configured fallback") {
		t.Fatal(main.models, spare.models, said)
	}
	for _, e := range []*llm.Error{{Kind: llm.ErrQuota}, {Kind: llm.ErrAuth}, {Kind: llm.ErrInvalid}, {Kind: llm.ErrOverflow, Limit: 9000}, {Kind: llm.ErrRetry, Status: 429}} {
		e.Err = errors.New("no")
		c.until, main.err = time.Time{}, e
		if _, err := send(); err != e {
			t.Fatal(e.Kind, err)
		}
	}
	if len(spare.models) != 2 || learned != 9000 {
		t.Fatal(spare.models, learned)
	}

	// A fallback that cannot answer does not end the work while the main model is only away.
	spare.err = &llm.Error{Kind: llm.ErrAuth, Err: errors.New("wrong key")}
	c.until, main.err = time.Now().Add(time.Minute), down
	if _, err := send(); err != down {
		t.Fatal(err)
	}
	c.until, main.err = time.Now().Add(time.Minute), nil
	if _, err := send(); err != nil {
		t.Fatal(err)
	}

	p := testPaths(t)
	if err := errors.Join(SetupRole(p, "cheap", "http://127.0.0.1:2/v1", "b", ""), SetupRole(p, "main", "http://127.0.0.1:1/v1", "a", "")); err != nil {
		t.Fatal(err)
	}
	f, _ := os.ReadFile(p.ConfigFile())
	_ = os.WriteFile(p.ConfigFile(), append(f, "fallback = \"cheap\"\n"...), 0o644)
	if err := SetupRole(p, "main", "http://127.0.0.1:1/v1", "c", ""); err != nil {
		t.Fatal(err)
	}
	if m, _ := ModelOf(p, "main"); m.Fallback != "cheap" || m.Model != "c" {
		t.Fatalf("%+v", m)
	}
	if err := SetupRole(p, "cheap", "", "", ""); err != nil {
		t.Fatal(err)
	}
	if m, ok := ModelOf(p, "main"); !ok || m.Fallback != "" {
		t.Fatalf("removing the cheap role broke the config: %+v", m)
	}
}

// A request body recorded by a server that is down for a while: the retries are the client's.
func TestCoreSurvivesABriefOutage(t *testing.T) {
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if n++; n == 1 {
			w.WriteHeader(502)
			return
		}
		io.WriteString(w, `data: {"choices":[{"delta":{"content":"back"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer srv.Close()
	p := testPaths(t)
	if err := SetupRole(p, "main", srv.URL+"/v1", "m", ""); err != nil {
		t.Fatal(err)
	}
	b, err := BuildCore(CoreOptions{Paths: p, ProjectOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Agent.Close()
	s, err := b.Agent.Start(t.Context(), core.NewSession{Prompt: "hi", Origin: core.OriginClient, Mode: core.ModeChat})
	if err != nil {
		t.Fatal(err)
	}
	if out, err := b.Agent.Wait(t.Context(), s.ID); err != nil || out != "back" {
		t.Fatal(out, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ev, err := b.Agent.Events(ctx, s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for e := range ev {
		if e.Type == core.EvRetry {
			return
		}
	}
	t.Fatal("no retry event reached the clients")
}

type pictureFailure struct{ scripted }

func (p *pictureFailure) PictureScope(model string) string { return model }

func TestPictureNeverUsesFallback(t *testing.T) {
	main := &pictureFailure{scripted{err: &llm.Error{Kind: llm.ErrRetry, Err: errors.New("unavailable")}}}
	c := &roleClient{Client: main, fallback: func() (llm.Client, config.ModelConfig, error) {
		t.Fatal("fallback used")
		return nil, config.ModelConfig{}, nil
	}}
	for _, until := range []time.Time{{}, time.Now().Add(time.Hour)} {
		c.until = until
		_, err := c.Stream(t.Context(), llm.Request{Model: "gpt-4o", Messages: []llm.Message{{Role: llm.RoleUser, ImageURL: "synthetic"}}}, nil)
		if err == nil {
			t.Fatal("failed picture accepted")
		}
	}
	if len(main.models) != 2 {
		t.Fatal("picture rerouted")
	}
}
