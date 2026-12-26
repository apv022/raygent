package chatgpt_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/chatgpt/chatgptmock"
	"github.com/apv022/raygent/internal/llm"
)

func newAuth(t *testing.T, m *chatgptmock.Server) (*chatgpt.Auth, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var secrets []string
	a := &chatgpt.Auth{Issuer: m.URL, Path: filepath.Join(t.TempDir(), "chatgpt.json"),
		OnSecret: func(s string) { mu.Lock(); secrets = append(secrets, s); mu.Unlock() }}
	return a, &secrets
}

// signIn plays the browser: open the URL, follow the redirect back to the loopback callback.
func signIn(t *testing.T, a *chatgpt.Auth) (*chatgpt.Creds, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	l, err := a.Begin(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(l.URL)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return l.Wait(ctx)
}

func TestSignInPKCEAndDynamicClient(t *testing.T) {
	m := chatgptmock.New()
	defer m.Close()
	a, secrets := newAuth(t, m)
	c, err := signIn(t, a)
	if err != nil {
		t.Fatal(err)
	}
	if c.ClientID != m.ClientID() || c.Account != "user-test-1" || !chatgpt.HasDirect(c.Scopes) {
		t.Fatalf("creds: %+v", c)
	}
	seen := m.Snapshot()
	q := seen.Authorize[0]
	if q.Get("client_id") != "dynamic_agent_client" || q.Get("agent_name_hint") != "Raygent" || !strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:") ||
		q.Get("code_challenge_method") != "S256" || !strings.Contains(q.Get("scope"), chatgpt.ScopeDirect) || q.Get("resource") != "https://api.openai.com/v1" {
		t.Fatalf("authorize query: %v", q)
	}
	if ex := seen.Token[0]; ex.Get("client_id") != m.ClientID() || ex.Get("code_verifier") == "" {
		t.Fatalf("exchange: dynamic_agent_client must never be used for the exchange: %v", ex)
	}
	fi, err := os.Stat(a.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("credentials file: %v %v", fi, err)
	}
	if len(*secrets) < 2 {
		t.Fatal("tokens were not handed to the redactor")
	}
	// A second sign-in reuses the issued client id, with no dynamic registration.
	if _, err := signIn(t, a); err != nil {
		t.Fatal(err)
	}
	if q := m.Snapshot().Authorize[1]; q.Get("client_id") != m.ClientID() || q.Get("agent_name_hint") != "" {
		t.Fatalf("second sign-in: %v", q)
	}
	if st := a.Status(); !st.SignedIn || !st.Plan || st.Email != "owner@example.test" {
		t.Fatalf("status: %+v", st)
	}
}

func TestSignInRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*chatgptmock.Server)
		want error
	}{
		"declined":     {func(s *chatgptmock.Server) { s.Deny = true }, chatgpt.ErrDenied},
		"scope denied": {func(s *chatgptmock.Server) { s.DropDirect = true }, chatgpt.ErrScopeDenied},
		"bad nonce":    {func(s *chatgptmock.Server) { s.BadNonce = true }, chatgpt.ErrBadIDToken},
	} {
		t.Run(name, func(t *testing.T) {
			m := chatgptmock.New()
			defer m.Close()
			m.Set(tc.set)
			a, _ := newAuth(t, m)
			if _, err := signIn(t, a); !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if _, err := os.Stat(a.Path); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("a refused sign-in saved credentials")
			}
			if _, err := a.Token(context.Background()); !errors.Is(err, chatgpt.ErrNotSignedIn) {
				t.Fatalf("token after a refused sign-in: %v", err)
			}
		})
	}
}

func client(t *testing.T) (*chatgptmock.Server, *chatgpt.Auth, *chatgpt.Client) {
	m := chatgptmock.New()
	t.Cleanup(m.Close)
	a, _ := newAuth(t, m)
	if _, err := signIn(t, a); err != nil {
		t.Fatal(err)
	}
	return m, a, &chatgpt.Client{Auth: a, API: m.URL + "/v1"}
}

func ask(c *chatgpt.Client, model string) (*llm.Response, error) {
	return c.Stream(context.Background(), llm.Request{Model: model, Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: "be brief"}, {Role: llm.RoleUser, Content: "hi"}}}, nil)
}

func TestResponsesTextAndTools(t *testing.T) {
	m, _, c := client(t)
	var streamed strings.Builder
	r, err := c.Stream(context.Background(), llm.Request{Model: "gpt-test", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}},
		func(e llm.Event) { streamed.WriteString(e.Text) })
	if err != nil || r.Message.Content != "Hello from the plan." || streamed.String() != r.Message.Content || r.Usage == nil || r.Usage.Input != 12 {
		t.Fatalf("%+v %v", r, err)
	}
	body := m.Snapshot().Responses[0]
	if body["store"] != false || body["stream"] != true {
		t.Fatalf("request must be store:false, stream:true: %v", body)
	}
	tools := []llm.Tool{{Name: "web_search", Description: "search", Parameters: []byte(`{"type":"object"}`)}}
	r, err = c.Stream(context.Background(), llm.Request{Model: "gpt-test", Tools: tools, Messages: []llm.Message{{Role: llm.RoleUser, Content: "wombats?"}}}, nil)
	if err != nil || len(r.Message.ToolCalls) != 1 || r.Message.ToolCalls[0].Name != "web_search" || r.Message.ToolCalls[0].Arguments != `{"query":"wombats"}` || r.FinishReason != "tool_calls" {
		t.Fatalf("tool call: %+v %v", r, err)
	}
	r, err = c.Stream(context.Background(), llm.Request{Model: "gpt-test", Tools: tools, Messages: []llm.Message{
		{Role: llm.RoleUser, Content: "wombats?"}, r.Message, {Role: llm.RoleTool, ToolCallID: "call_1", Content: "grass"}}}, nil)
	if err != nil || r.Message.Content == "" {
		t.Fatalf("after the tool: %+v %v", r, err)
	}
	if models, err := c.Models(context.Background()); err != nil || len(models) != 1 || models[0] != "gpt-test" {
		t.Fatalf("models: %v %v", models, err)
	}
}

func TestExpiredAccessRefreshesAndRotates(t *testing.T) {
	m, a, c := client(t)
	before, _ := a.Load()
	oldRefresh := before.RefreshToken
	m.ExpireAccess() // the API now refuses the access token: one refresh, then the call
	if _, err := ask(c, "gpt-test"); err != nil {
		t.Fatal(err)
	}
	after, _ := a.Load()
	if after.RefreshToken == oldRefresh || after.AccessToken == before.AccessToken {
		t.Fatal("the refresh did not rotate the tokens")
	}
	for _, f := range m.Snapshot().Token[1:] {
		if f.Get("grant_type") == "refresh_token" && (f.Get("scope") != "" || f.Get("client_id") != m.ClientID()) {
			t.Fatalf("refresh form: %v", f)
		}
	}
	// A token near expiry is refreshed before the call; concurrent calls refresh once.
	m.Set(func(s *chatgptmock.Server) { s.AccessTTL = 30 * time.Second })
	if _, err := a.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	n := len(m.Snapshot().Token)
	m.Set(func(s *chatgptmock.Server) { s.AccessTTL = time.Hour })
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = ask(c, "gpt-test") }()
	}
	wg.Wait()
	if got := len(m.Snapshot().Token) - n; got != 1 {
		t.Fatalf("serialized refresh: %d refreshes, want 1", got)
	}
}

func TestRevokedMeansSignInAgainNoFallback(t *testing.T) {
	m, _, c := client(t)
	m.RevokeAll()
	_, err := ask(c, "gpt-test")
	if !errors.Is(err, chatgpt.ErrSignInAgain) {
		t.Fatalf("revoked: %v", err)
	}
	if !strings.Contains(err.Error(), "No other model or paid API was used") {
		t.Fatalf("the error must say nothing else was used: %v", err)
	}
	// No further call was attempted after the refused refresh.
	if n := len(m.Snapshot().Responses); n != 1 {
		t.Fatalf("%d calls to /responses after a revoked sign-in, want 1", n)
	}
}

func TestPlanErrorsNeverFallBack(t *testing.T) {
	m, _, c := client(t)
	var pe *chatgpt.PlanError
	if _, err := ask(c, "gpt-other"); !errors.As(err, &pe) || !strings.Contains(err.Error(), `doesn't offer the model "gpt-other"`) {
		t.Fatalf("unavailable model: %v", err)
	}
	m.Set(func(s *chatgptmock.Server) { s.Quota = true })
	if _, err := ask(c, "gpt-test"); !errors.As(err, &pe) || pe.Code != "subscription_sharing_usage_limit_exceeded" || pe.Status != 429 {
		t.Fatalf("quota: %v", err)
	}
	c.MaxRetries = 1 // passing trouble is retried, with the same model
	c.Sleep = func(context.Context, time.Duration) error { return nil }
	m.Set(func(s *chatgptmock.Server) { s.Quota, s.Unavailable = false, true })
	if _, err := ask(c, "gpt-test"); !errors.As(err, &pe) || pe.Code != "subscription_sharing_usage_unavailable" {
		t.Fatalf("unavailable: %v", err)
	}
	for _, b := range m.Snapshot().Responses {
		if b["model"] != "gpt-other" && b["model"] != "gpt-test" {
			t.Fatalf("a call went to another model: %v", b["model"])
		}
	}
	if n := len(m.Snapshot().Responses); n != 4 {
		t.Fatalf("%d calls, want exactly 4 (one retry of the passing failure, no fallback)", n)
	}
}

func TestDisconnectRevokesAndForgets(t *testing.T) {
	m, a, _ := client(t)
	c, _ := a.Load()
	if err := a.Disconnect(context.Background()); err != nil {
		t.Fatal(err)
	}
	rv := m.Snapshot().Revoked
	if len(rv) != 1 || rv[0].Get("token") != c.RefreshToken || rv[0].Get("token_type_hint") != "refresh_token" || rv[0].Get("client_id") != m.ClientID() {
		t.Fatalf("revocation: %v", rv)
	}
	if _, err := os.Stat(a.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credentials kept after disconnect")
	}
	if st := a.Status(); st.SignedIn {
		t.Fatal("still signed in")
	}
}

func TestSubscriptionReasoningEffortOverride(t *testing.T) {
	m, _, c := client(t)
	c.ReasoningEffort = "low"
	catalog, err := c.Catalog(t.Context())
	if err != nil || len(catalog) != 1 || len(catalog[0].Efforts) != 2 || catalog[0].Efforts[1].Effort != "high" {
		t.Fatal(catalog, err)
	}
	for _, effort := range []string{"high", ""} {
		if _, err := c.Stream(t.Context(), llm.Request{Model: "gpt-test", ReasoningEffort: effort, Messages: []llm.Message{{Role: llm.RoleUser, Content: "hello"}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range []string{"high", "low"} {
		body := m.Snapshot().Responses[i]
		r, _ := body["reasoning"].(map[string]any)
		if r["effort"] != want || body["reasoning_effort"] != nil {
			t.Fatal(body)
		}
	}
}
