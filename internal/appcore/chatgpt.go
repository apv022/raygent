package appcore

import (
	"context"
	"errors"
	"sync"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/solapp"
)

// chatgptPort is the sign-in's loopback callback port: 0 is the registered default; tests use
// -1 (any free port).
var chatgptPort = 0

// gptState is hotCore's sign-in state, apart from h.mu (a sign-in rebuilds the core).
type gptState struct {
	mu   sync.Mutex
	auth *chatgpt.Auth // when no built core has one
	flow chatgpt.Flow
}

var _ solapp.ChatGPTPanel = (*hotCore)(nil)

// gptAuth is the sign-in the model calls use, or one for this node's config directory when no
// role uses the provider yet. Tasks that run on another device sign in there.
func (h *hotCore) gptAuth() (*chatgpt.Auth, error) {
	h.mu.RLock()
	remoteOn, built := h.remoteOn, h.built
	h.mu.RUnlock()
	if remoteOn != "" {
		return nil, errors.New("tasks run on " + remoteOn + ": sign in with ChatGPT in Raygent there")
	}
	if built != nil && built.ChatGPT != nil {
		return built.ChatGPT, nil
	}
	h.gpt.mu.Lock()
	defer h.gpt.mu.Unlock()
	if h.gpt.auth == nil {
		issuer := ""
		if p, err := config.ResolvePaths(h.paths); err == nil {
			if c, err := config.Load(p.ConfigFile()); err == nil {
				if m, err := c.Model(config.RoleMain); err == nil && m.Provider == config.ProviderChatGPT {
					issuer = m.Issuer
				}
			}
		}
		a, err := cli.ChatGPTAuth(h.paths, issuer)
		if err != nil {
			return nil, err
		}
		h.gpt.auth = a
	}
	return h.gpt.auth, nil
}

// gptRoles are the model roles that use the ChatGPT sign-in.
func (h *hotCore) gptRoles() []string {
	roles := []string{}
	p, err := config.ResolvePaths(h.paths)
	if err != nil {
		return roles
	}
	c, err := config.Load(p.ConfigFile())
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

func (h *hotCore) ChatGPTStatus(context.Context) (solapp.ChatGPTState, error) {
	a, err := h.gptAuth()
	if err != nil {
		return solapp.ChatGPTState{}, err
	}
	st := solapp.ChatGPTState{Status: a.Status(), Roles: h.gptRoles()}
	st.Pending, st.URL, st.LoginError = h.gpt.flow.State()
	return st, nil
}

// ChatGPTLogin starts a browser sign-in and returns its address (the same one while it runs).
// The tokens stay on this device; nothing is used until a role is switched to the plan.
func (h *hotCore) ChatGPTLogin(context.Context) (string, error) {
	a, err := h.gptAuth()
	if err != nil {
		return "", err
	}
	return h.gpt.flow.Start(a, chatgptPort, func() { _ = h.Rebuild() }) // the running core reads the new sign-in
}

// ChatGPTWait waits for the sign-in in progress to end (or ctx), then reports the state.
func (h *hotCore) ChatGPTWait(ctx context.Context) (solapp.ChatGPTState, error) {
	h.gpt.flow.Wait(ctx)
	return h.ChatGPTStatus(ctx)
}

// ChatGPTLogout revokes the sign-in and deletes its tokens. Roles that use the plan then fail
// with "sign in"; none switches to a key.
func (h *hotCore) ChatGPTLogout(ctx context.Context) error {
	a, err := h.gptAuth()
	if err != nil {
		return err
	}
	err = a.Disconnect(ctx)
	h.gpt.flow.Reset()
	_ = h.Rebuild()
	return err
}

// ChatGPTUse makes role use the ChatGPT plan with model. API-key settings of other roles stay.
func (h *hotCore) ChatGPTUse(_ context.Context, role, model string) error {
	if role == "" {
		role = config.RoleMain
	}
	if role != config.RoleMain && role != config.RoleCheap {
		return errors.New("role is main or cheap")
	}
	if _, err := h.gptAuth(); err != nil {
		return err
	}
	if err := cli.SetupRoleChatGPT(h.paths, role, model); err != nil {
		return err
	}
	h.gpt.mu.Lock()
	h.gpt.auth = nil // the core's sign-in takes over
	h.gpt.mu.Unlock()
	return h.Rebuild()
}
