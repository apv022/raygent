package devserver

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/chatgpt/chatgptmock"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/solapp"
)

// devGPT is the dev server's "Sign in with ChatGPT": the real Auth, Flow and config writer,
// against chatgptmock on loopback (its consent screen redirects straight back). No real
// account, token or paid call is involved.
type devGPT struct {
	mock  *chatgptmock.Server
	paths config.Paths
	auth  *chatgpt.Auth
	flow  chatgpt.Flow
	mu    sync.Mutex
}

func newDevGPT(paths config.Paths) (*devGPT, error) {
	m := chatgptmock.New()
	p, err := config.ResolvePaths(paths)
	if err != nil {
		m.Close()
		return nil, err
	}
	a, err := cli.ChatGPTAuth(p, m.URL)
	if err != nil {
		m.Close()
		return nil, err
	}
	return &devGPT{mock: m, paths: p, auth: a}, nil
}

func (g *devGPT) close() { g.mock.Close() }

func (g *devGPT) roles() []string {
	roles := []string{}
	c, err := config.Load(g.paths.ConfigFile())
	if err != nil {
		return roles
	}
	for _, r := range []string{config.RoleMain, config.RoleCheap} {
		if m, err := c.Model(r); err == nil && m.Provider == config.ProviderChatGPT {
			roles = append(roles, r)
		}
	}
	return roles
}

func (s *settings) ChatGPTStatus(context.Context) (solapp.ChatGPTState, error) {
	g := s.gpt
	st := solapp.ChatGPTState{Status: g.auth.Status(), Roles: g.roles()}
	st.Pending, st.URL, st.LoginError = g.flow.State()
	return st, nil
}

func (s *settings) ChatGPTLogin(context.Context) (string, error) {
	return s.gpt.flow.Start(s.gpt.auth, -1, nil)
}

func (s *settings) ChatGPTWait(ctx context.Context) (solapp.ChatGPTState, error) {
	s.gpt.flow.Wait(ctx)
	return s.ChatGPTStatus(ctx)
}

func (s *settings) ChatGPTLogout(ctx context.Context) error {
	s.gpt.flow.Reset()
	return s.gpt.auth.Disconnect(ctx)
}

func (s *settings) ChatGPTUse(_ context.Context, role, model string) error {
	if role == "" {
		role = config.RoleMain
	}
	// The mock is the issuer and endpoint, as a test config names them.
	return cli.SetupRoleChatGPTAt(s.paths, role, model, s.gpt.mock.URL, s.gpt.mock.URL+"/v1")
}

// devHooks serves /_dev/chatgpt/: quota (POST {"on":bool}) makes the mock refuse with its
// usage limit, and call runs one model call through the real client as the agent would, so the
// panel's "last problem" can be seen. Loopback dev server only.
func (g *devGPT) devHooks() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /_dev/chatgpt/quota", func(w http.ResponseWriter, r *http.Request) {
		var in struct{ On bool }
		_ = json.NewDecoder(r.Body).Decode(&in)
		g.mock.Set(func(m *chatgptmock.Server) { m.Quota = in.On })
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /_dev/chatgpt/call", func(w http.ResponseWriter, r *http.Request) {
		c := &chatgpt.Client{Auth: g.auth, API: g.mock.URL + "/v1"}
		_, err := c.Stream(r.Context(), llm.Request{Model: "gpt-test", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}}, func(llm.Event) {})
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
	})
	return mux
}
