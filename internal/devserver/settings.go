package devserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/solapp"
)

// The dev settings panel: in memory, with synthetic model providers on loopback, so the
// settings page and the Coder handoff can be developed and tested with no real endpoint and
// no real key. Model listing goes through the real cli.ListModelsFor (its credential rule
// included) against a disposable config folder.

// SyntheticKey is the made-up key the dev config saves for provider A.
const SyntheticKey = "synthetic-key-a"

// Providers are the synthetic OpenAI-compatible endpoints the dev server runs.
type Providers struct {
	A           string `json:"a"`           // needs SyntheticKey; three alpha-* models
	B           string `json:"b"`           // no key; beta-* models, answers after 400 ms
	Empty       string `json:"empty"`       // lists nothing
	Unsupported string `json:"unsupported"` // 404 on /models
}

func startProviders() (Providers, func(), error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return Providers{}, nil, err
	}
	list := func(w http.ResponseWriter, ids ...string) {
		var out struct {
			Data []map[string]string `json:"data"`
		}
		out.Data = []map[string]string{}
		for _, id := range ids {
			out.Data = append(out.Data, map[string]string{"id": id, "object": "model"})
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /a/v1/models", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+SyntheticKey {
			http.Error(w, `{"error":"bad key"}`, http.StatusUnauthorized)
			return
		}
		list(w, "alpha-large", "alpha-mini", "alpha-coder-2026-12")
	})
	mux.HandleFunc("GET /b/v1/models", func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(400 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		list(w, "beta-1", "beta-2", "beta-vision-preview-with-a-very-long-model-identifier")
	})
	mux.HandleFunc("GET /empty/v1/models", func(w http.ResponseWriter, r *http.Request) { list(w) })
	// Every inference path answers 500: discovery must never reach one.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { http.Error(w, "not here", http.StatusNotFound) })
	mux.HandleFunc("POST /", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "no inference in dev", http.StatusInternalServerError)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	base := "http://" + ln.Addr().String()
	return Providers{A: base + "/a/v1", B: base + "/b/v1", Empty: base + "/empty/v1", Unsupported: base + "/none/v1"}, func() { srv.Close() }, nil
}

type settings struct {
	paths     config.Paths
	providers Providers
	fixture   string // the synthetic working folder
	gpt       *devGPT
	devices   []map[string]any

	mu        sync.Mutex
	shell     bool
	auto      bool
	workdir   string
	host      string
	hostN     string
	agentMD   string
	agentName string
	agentIcon string
	access    map[core.SessionID]core.WorkChoice // the synthetic device's access choices; "" is new work
	accessRev int
}

var devices = []map[string]any{{"id": "dev-desktop", "name": "Desk (synthetic, offline)", "online": false}}

func newSettings(dir string, p Providers, showcase bool) (*settings, error) {
	paths := config.Paths{AgentDir: filepath.Join(dir, "agent"), ConfigDir: filepath.Join(dir, "config"), StateDir: filepath.Join(dir, "state"), Node: "laptop"}
	if err := cli.SetupRole(paths, config.RoleMain, p.A, "alpha-large", SyntheticKey); err != nil {
		return nil, err
	}
	fixture := filepath.Join(dir, "fixture-repo")
	if err := os.MkdirAll(fixture, 0o755); err != nil {
		return nil, err
	}
	gpt, err := newDevGPT(paths)
	if err != nil {
		return nil, err
	}
	list := devices
	if showcase {
		list = append([]map[string]any{{"id": "dev-homelab", "name": "homelab", "online": true, "anchor": true, "state": "ready", "model_configured": true}}, devices...)
	}
	return &settings{devices: list, paths: paths, providers: p, fixture: fixture, gpt: gpt, shell: true, agentMD: "# Synthetic AGENT.md\n"}, nil
}

func (s *settings) model(role string) map[string]any {
	m, ok := cli.ModelOf(s.paths, role)
	if !ok {
		return nil
	}
	return map[string]any{"base_url": m.BaseURL, "model": m.Model, "provider": m.Provider, "api": m.API, "reasoning_effort": m.ReasoningEffort, "raypass": false}
}

func (s *settings) Settings(context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.workdir
	if now == "" {
		now = s.fixture
	}
	return map[string]any{
		"shell": s.shell, "auto": s.auto, "main": s.model(config.RoleMain), "cheap": s.model(config.RoleCheap),
		"agent_md": s.agentMD, "rules": []map[string]string{{"name": "default.rules", "text": "# synthetic rules\n"}},
		"workdir": s.workdir, "workdir_now": now, "soldrive": false, "sol": true, "agent_name": s.agentName, "agent_icon": s.agentIcon,
		"host": s.host, "host_name": s.hostN, "devices": s.devices, "dev_providers": s.providers,
	}, nil
}

func (s *settings) SaveSettings(_ context.Context, c solapp.SettingsChange) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.WorkDir != nil {
		d := strings.TrimSpace(*c.WorkDir)
		if d != "" {
			if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
				return fmt.Errorf("%s is not a folder", d)
			}
		}
		s.workdir = d
	}
	if c.Host != nil {
		s.host, s.hostN = c.Host.ID, c.Host.Name
	}
	if c.Shell != nil {
		s.shell = *c.Shell
	}
	if c.Auto != nil {
		s.auto = *c.Auto
	}
	if c.AgentMD != nil {
		s.agentMD = *c.AgentMD
	}
	if c.AgentName != nil {
		n, err := cli.CleanAgentName(*c.AgentName)
		if err != nil {
			return err
		}
		s.agentName = n
	}
	if c.AgentIcon != nil {
		n, err := cli.CleanAgentIcon(*c.AgentIcon)
		if err != nil {
			return err
		}
		s.agentIcon = n
	}
	return nil
}

func (s *settings) Models(ctx context.Context) (string, []string, error) {
	m, _ := cli.ModelOf(s.paths, config.RoleMain)
	list, err := cli.ListModelsFor(ctx, s.paths, config.RoleMain, m.BaseURL, "")
	return m.Model, list, err
}

func (s *settings) SetModel(_ context.Context, name string) error {
	m, _ := cli.ModelOf(s.paths, config.RoleMain)
	return cli.SetupRole(s.paths, config.RoleMain, m.BaseURL, name, "")
}

func (s *settings) Explain(context.Context, string) (string, error) {
	return "synthetic rules: everything asks first", nil
}

func (s *settings) ListModels(ctx context.Context, role, baseURL, key string) ([]string, error) {
	if u, err := url.Parse(baseURL); baseURL != "" && (err != nil || u.Hostname() != "127.0.0.1") {
		return nil, errors.New("the demo reaches only its own providers") // no network here
	}
	return cli.ListModelsFor(ctx, s.paths, role, baseURL, key)
}

// Setup saves a model as the real panel does, into the disposable config.
func (s *settings) Setup(_ context.Context, in solapp.Setup) error {
	role := in.Role
	if role == "" {
		role = config.RoleMain
	}
	return cli.SetupRoleOptions(s.paths, role, in.BaseURL, in.Model, in.Key, cli.ModelOptions{API: in.API, ReasoningEffort: in.ReasoningEffort, Provider: in.Provider})
}

// unreachable names the selected runner when tasks can't run there: the desk computer is always
// offline, the homelab of the showcase always answers.
func (s *settings) unreachable() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hostN, s.host != "" && s.host != "dev-homelab"
}

// devCore is the scripted core behind the dev settings: with "Run tasks on" the synthetic
// desktop, which is always offline, every task fails with the reason, as the real app does.
type devCore struct {
	*fakecore.Core
	set *settings
}

var _ solapp.Reacher = devCore{}

func (c devCore) unavailable() error {
	if name, on := c.set.unreachable(); on {
		return errors.New("the agent on " + name + " is not reachable (synthetic: it is always offline); nothing runs on this device. Choose This device under Run tasks on to work here")
	}
	return nil
}

func (c devCore) Reachable(context.Context) error { return c.unavailable() }

func (c devCore) Start(ctx context.Context, ns core.NewSession) (core.SessionInfo, error) {
	if err := c.unavailable(); err != nil {
		return core.SessionInfo{}, err
	}
	return c.Core.Start(ctx, ns)
}

func (c devCore) Prompt(ctx context.Context, id core.SessionID, text string) error {
	if err := c.unavailable(); err != nil {
		return err
	}
	return c.Core.Prompt(ctx, id, text)
}

// Access is the synthetic device's access control (fixture: no command runs here).
func (c devCore) Access(ctx context.Context, id core.SessionID) (core.AccessState, error) {
	if err := c.unavailable(); err != nil {
		return core.AccessState{}, err
	}
	c.set.mu.Lock()
	defer c.set.mu.Unlock()
	choice, chosen := c.set.access[id]
	project := ""
	if id != "" {
		s, err := c.Session(ctx, id)
		if err != nil {
			return core.AccessState{}, err
		}
		project = s.Project
		if !chosen {
			choice = core.WorkChoice{Location: s.Location, Access: s.Access}
		}
	}
	if choice.Location == "" {
		choice.Location = core.OnHost
	}
	if choice.Access == "" {
		choice.Access = core.AccessAsk
	}
	st := core.AccessState{Session: id, Revision: fmt.Sprintf("fixture-%s-%d", id, c.set.accessRev), Node: "laptop", Location: choice.Location, LocationLabel: core.LocationLabels[choice.Location],
		Mode: choice.Access, Label: core.AccessLabels[choice.Access], Default: id == "" && !chosen, Available: true, Network: true, Root: "/home/runner", RootKind: "home",
		Locations: []core.LocationInfo{
			{Location: core.OnHost, Label: "Host", Available: true, Detail: "This device itself, as runner: your files, tools, services and Sol."},
			{Location: core.InPodman, Label: "Podman", Available: true, Detail: "A container apart from the device, offline, with SolDrive at /work."}}}
	if project != "" {
		st.Project, st.Root, st.RootKind = id, project, "project"
		st.Locations[1].Detail = "A container of this task alone, with the project at /work and internet access."
	} else if choice.Location == core.InPodman {
		st.Root, st.RootKind, st.Network, st.Container = "/home/runner/SolDrive", "soldrive", false, "raygent-workbox-v2"
		st.ReadOnly, st.Hidden = []string{"Raygent", "Shared", ".solignore"}, []string{".sol", "Raypass"}
	}
	return st, nil
}

func (c devCore) SetAccess(ctx context.Context, id core.SessionID, set core.AccessChange) (core.AccessState, error) {
	now, err := c.Access(ctx, id)
	if err != nil {
		return core.AccessState{}, err
	}
	if set.Revision != now.Revision {
		return core.AccessState{}, errors.New("the runner or its access changed meanwhile. Look again, then choose")
	}
	next := core.WorkChoice{Location: now.Location, Access: now.Mode}
	if set.Location != "" {
		next.Location = set.Location
	}
	if set.Access != "" {
		next.Access = set.Access
	}
	c.set.mu.Lock()
	if c.set.access == nil {
		c.set.access = map[core.SessionID]core.WorkChoice{}
	}
	c.set.access[id] = next
	c.set.accessRev++
	c.set.mu.Unlock()
	return c.Access(ctx, id)
}
