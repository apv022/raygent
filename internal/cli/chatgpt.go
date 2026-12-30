package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/llm/anthropic"
	"github.com/apv022/raygent/internal/llm/google"
	"github.com/apv022/raygent/internal/llm/openai"
)

// RunnerPlanAPI is fixed in production. Integration tests use a local issuer.
var RunnerPlanAPI = chatgpt.DefaultAPI

// chatgptFile is the sign-in's tokens: node-local (ConfigDir), never synced, mode 0600.
func chatgptFile(p config.Paths) string {
	primary := filepath.Join(p.ConfigDir, "chatgpt.json")
	// A Sol service and CLI under the same OS account can share that
	// account's existing private sign-in in place. Explicit config paths
	// and an existing service file (even unreadable) always take precedence.
	data := os.Getenv("SOL_APP_DATA")
	if data == "" || os.Getenv("RAYGENT_CONFIG_DIR") != "" || p.ConfigDir != filepath.Join(data, "config") {
		return primary
	}
	if _, err := os.Lstat(primary); !errors.Is(err, os.ErrNotExist) {
		return primary
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return primary
	}
	path := filepath.Join(dir, "raygent", "chatgpt.json")
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || inside(config.SolDrive(), path) || inside(p.AgentDir, path) {
		return primary
	}
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return primary
	}
	// Never attach an existing CLI login to a custom provider.
	if c, e := loadConfig(p); e == nil {
		for _, m := range c.Models {
			if m.Provider == config.ProviderChatGPT && ((m.Issuer != "" && m.Issuer != chatgpt.DefaultIssuer) || (m.BaseURL != "" && m.BaseURL != RunnerPlanAPI)) {
				return primary
			}
		}
	}
	return path
}

// RunnerPlanAuth refuses shared paths, links and non-private service credentials.
func RunnerPlanAuth(p config.Paths) (*chatgpt.Auth, error) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return nil, err
	}
	a, err := ChatGPTAuth(p, "")
	if err != nil {
		return nil, err
	}
	if inside(config.SolDrive(), a.Path) || inside(p.AgentDir, a.Path) {
		return nil, errors.New("shared credentials directory")
	}
	if fi, e := os.Lstat(a.Path); !errors.Is(e, os.ErrNotExist) {
		real, re := filepath.EvalSymlinks(a.Path)
		if e != nil || re != nil || real != a.Path || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 {
			return nil, errors.New("unsafe credentials file")
		}
	}
	return a, nil
}

// PlanStore identifies the active store without returning a filesystem path.
func PlanStore(p config.Paths) string {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return "unknown"
	}
	if filepath.Dir(chatgptFile(p)) != p.ConfigDir {
		return "cli"
	}
	if d := os.Getenv("SOL_APP_DATA"); d != "" && p.ConfigDir == filepath.Join(d, "config") {
		return "sol"
	}
	return "runner"
}

// chatgptAuth is the one sign-in of this process, so refreshes are serialized.
func (l *loaded) chatgptAuth(issuer string) *chatgpt.Auth {
	if l.gpt == nil || l.gpt.Issuer != issuer {
		l.gpt = &chatgpt.Auth{Issuer: issuer, Path: chatgptFile(l.paths), OnSecret: func(s string) { l.red.Add(s) }}
	}
	return l.gpt
}

// ChatGPTAuth is a sign-in for paths when no running core has one (nothing uses the provider
// yet): Settings signs in with it before a role is switched to "chatgpt".
func ChatGPTAuth(p config.Paths, issuer string) (*chatgpt.Auth, error) {
	p, err := config.ResolvePaths(p)
	if err != nil {
		return nil, err
	}
	return &chatgpt.Auth{Issuer: issuer, Path: chatgptFile(p)}, nil
}

// Choose per request because a session may override the role's model.
// Only Raygent's exact known reasoning IDs on OpenAI's own v1 endpoint
// opt in. An explicit protocol always wins. Never retry across protocols.
type automaticOpenAI struct {
	chat      *openai.Client
	responses *chatgpt.Client
}

func (a automaticOpenAI) Stream(ctx context.Context, req llm.Request, emit func(llm.Event)) (*llm.Response, error) {
	if officialAPIEfforts(req.Model, true) != nil {
		return a.responses.Stream(ctx, req, emit)
	}
	return a.chat.Stream(ctx, req, emit)
}

func officialBase(base string) bool {
	base = strings.TrimRight(base, "/")
	return strings.HasSuffix(base, "/v1") && strings.EqualFold(base, "https://api.openai.com/v1")
}

// model builds the model client for role, whichever provider it uses.
func (l *loaded) model(role string) (llm.Client, config.ModelConfig, error) {
	m, err := l.cfg.Model(role)
	if err != nil {
		return nil, m, err
	}
	if m.Provider == config.ProviderChatGPT {
		return &chatgpt.Client{Auth: l.chatgptAuth(m.Issuer), API: m.BaseURL, ReasoningEffort: m.ReasoningEffort}, m, nil
	}
	if m.Native() {
		key, err := l.key(role, m)
		if err != nil {
			return nil, m, err
		}
		return nativeClient(m.Provider, m.BaseURL, key, m.ReasoningEffort), m, nil
	}
	c, m, err := l.client(role)
	if err != nil {
		return nil, m, err
	}
	responses := &chatgpt.Client{Key: c.APIKey, API: m.BaseURL, ReasoningEffort: m.ReasoningEffort}
	if m.API == "" && officialBase(m.BaseURL) {
		return automaticOpenAI{chat: c, responses: responses}, m, nil
	}
	if m.API == config.APIResponses {
		// The same key, through the Responses API (reasoning and tools together).
		return responses, m, nil
	}
	return c, m, nil
}

// lister is a client that lists its endpoint's models itself.
type lister interface {
	Models(context.Context) ([]llm.ModelChoice, error)
}

// nativeClient is a client for a vendor's own API; provider is anthropic or google.
func nativeClient(provider, base, key, effort string) interface {
	llm.Client
	lister
} {
	if provider == config.ProviderGoogle {
		return &google.Client{BaseURL: base, APIKey: key, Effort: effort}
	}
	return &anthropic.Client{BaseURL: base, APIKey: key, Effort: effort}
}

// catalogOf lists the models of a role's client c with the same credentials as its calls.
func catalogOf(ctx context.Context, c llm.Client, mc config.ModelConfig) ([]llm.ModelChoice, error) {
	switch g := c.(type) {
	case lister:
		return g.Models(ctx)
	case automaticOpenAI:
		return apiCatalog(ctx, mc.BaseURL, g.chat.APIKey, true)
	case *openai.Client:
		return apiCatalog(ctx, mc.BaseURL, g.APIKey, false)
	case *chatgpt.Client:
		if g.Auth == nil {
			return apiCatalog(ctx, mc.BaseURL, g.Key, true)
		}
		catalog, err := g.Catalog(ctx)
		if err != nil {
			return nil, err
		}
		var choices []llm.ModelChoice
		for _, m := range catalog {
			choices = append(choices, llm.ModelChoice{ID: m.Slug, Efforts: m.Efforts, Window: m.Window, InputModalities: m.InputModalities})
		}
		// The plan catalog determines which models this account can use. If it
		// does not publish levels, the same official Responses API accepts the
		// documented request fields for its exact public model IDs.
		addOfficialAPIEfforts(mc.BaseURL, true, choices)
		return choices, nil
	}
	return nil, llm.ErrListUnsupported
}

const chatgptUsage = `usage: raygent chatgpt login [--port N, 0 = any free] | status [--json] | logout

Opt-in "Sign in with ChatGPT": your ChatGPT plan pays for Raygent's model calls. Turn it on per
role in config.toml with provider = "chatgpt" under [models.main]. Nothing falls back: if the
plan refuses, the call fails and says why. No API key, no ChatGPT memories, no Codex sign-in
are used or imported.`

func cmdChatGPT(ctx context.Context, g globals, args []string, env Env) error {
	if len(args) == 0 {
		return usageError{chatgptUsage}
	}
	l, err := load(g, env)
	if err != nil {
		return err
	}
	issuer := ""
	if m, err := l.cfg.Model(config.RoleMain); err == nil && m.Provider == config.ProviderChatGPT {
		issuer = m.Issuer
	}
	a := l.chatgptAuth(issuer)
	switch args[0] {
	case "login":
		port := 0
		if len(args) == 3 && args[1] == "--port" {
			if port, err = strconv.Atoi(args[2]); err != nil || port < 0 {
				return usageError{chatgptUsage}
			}
			if port == 0 {
				port = -1 // --port 0: any free port
			}
		} else if len(args) != 1 {
			return usageError{chatgptUsage}
		}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
		defer cancel()
		login, err := a.Begin(ctx, port)
		if err != nil {
			return err
		}
		fmt.Fprintf(env.Stdout, "Open this address in a browser on this computer to sign in with ChatGPT:\n\n  %s\n\nWaiting for the answer on %s ...\n", login.URL, login.Redirect)
		c, err := login.Wait(ctx)
		if err != nil {
			return errors.New(l.red.String(err.Error()))
		}
		fmt.Fprintf(env.Stdout, "Signed in with ChatGPT as %s. Plan usage granted. Tokens are kept in %s (this device only).\n", nonEmpty(c.Email, c.Account), chatgptFile(l.paths))
		return nil
	case "status":
		st := a.Status()
		if len(args) > 1 && args[1] == "--json" {
			return json.NewEncoder(env.Stdout).Encode(st)
		}
		if !st.SignedIn {
			fmt.Fprintln(env.Stdout, "Not signed in with ChatGPT.")
			return nil
		}
		fmt.Fprintf(env.Stdout, "Signed in with ChatGPT as %s; plan usage %s; access renews automatically (current until %s).\n",
			nonEmpty(st.Email, st.Account), map[bool]string{true: "granted", false: "NOT granted"}[st.Plan], st.Expiry.Local().Format(time.DateTime))
		return nil
	case "logout":
		if err := a.Disconnect(ctx); err != nil {
			return errors.New(l.red.String(err.Error()))
		}
		fmt.Fprintln(env.Stdout, "Signed out of ChatGPT; the sign-in was revoked and its tokens deleted.")
		return nil
	}
	return usageError{chatgptUsage}
}

func nonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (a automaticOpenAI) PictureScope(model string) string {
	if officialAPIEfforts(model, true) != nil {
		return a.responses.PictureScope(model)
	}
	return a.chat.PictureScope(model)
}
