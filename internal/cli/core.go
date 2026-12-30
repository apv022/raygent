package cli

import (
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/apv022/raygent/internal/chatgpt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/agentdir"
	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/llm/openai"
	"github.com/apv022/raygent/internal/localcli"
	"github.com/apv022/raygent/internal/logx"
	"github.com/apv022/raygent/internal/preview"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/websearch"
)

// CoreOptions say how to build the real agent.
type CoreOptions struct {
	Schedules   *core.Schedules
	ProjectOnly bool // UI Coder never honors a host shell override.
	Paths       config.Paths
	// Unsandboxed enables the shell tool with no isolation (--dev-unsandboxed).
	// Without it the shell tool is off until the sandbox lands (milestone M3).
	Unsandboxed bool
	// Auto settles every confirm as allow (denies and hard floors still apply).
	Auto bool
	// WorkDir is where the agent works; empty: see ResolveWorkDir.
	WorkDir string
	// Sol is the connection to the owner's Sol; nil means none (no Sol tools or notices).
	Sol *sollink.Link
	// Artifacts is the node's artifact store; with it the agent saves the artifacts its
	// replies hold. nil leaves the format out of the prompt.
	Artifacts *artifact.Store
	// Log receives the process log; nil discards.
	Log     io.Writer
	Verbose bool
	// HostDir is where new sessions on Host start, "" for the owner's home.
	HostDir string
	// Location and Access are the owner's choice for the sessions of this command; empty takes
	// the device's choice for new work.
	Location core.Location
	Access   core.AccessMode
	// NoResume leaves work that a restart cut off alone, for one-shot commands.
	NoResume bool
}

// BuiltCore is a running agent and what was used to build it.
type BuiltCore struct {
	Agent     *core.Agent
	Rules     *rules.Engine
	Config    *config.Config
	Model     string // the main model, for status
	Sandbox   sandbox.Status
	HostShell bool
	Shell     bool
	Auto      bool
	WorkDir   string
	Learner   *learn.Learner
	Sol       *sollink.Link // nil without Sol
	// ChatGPT is the sign-in the model calls use when a role has provider "chatgpt" (nil
	// otherwise): Settings signs in and out through it, so refreshes stay serialized.
	ChatGPT *chatgpt.Auth

	switchModel func(string) error
	listModels  func(context.Context) ([]string, error)
}

// SwitchModel makes name the main model, at once and in config.toml.
func (b *BuiltCore) SwitchModel(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("which model?")
	}
	return b.switchModel(name)
}

// Models lists the models the main endpoint offers (its /models), sorted.
func (b *BuiltCore) Models(ctx context.Context) ([]string, error) { return b.listModels(ctx) }

// autoDecider turns confirms into allows: for people who would answer yes anyway.
type autoDecider struct{ rules.Decider }

func (d autoDecider) Decide(c rules.Call, s rules.Session) rules.Decision {
	dec := d.Decider.Decide(c, s)
	if dec.Action == rules.Confirm && s.Origin != string(core.OriginSchedule) {
		dec.Action = rules.Allow
		dec.Reason = "auto mode: " + dec.Reason
	}
	return dec
}

// BuildCore loads config, secrets and rules and starts the agent. Close the
// agent when done.
func BuildCore(o CoreOptions) (*BuiltCore, error) {
	w := o.Log
	if w == nil {
		w = io.Discard
	}
	// Create whatever is missing of the agent directory (never overwriting), and move an
	// untouched first starter ruleset to the current one.
	if p, err := config.ResolvePaths(o.Paths); err == nil {
		if err := cmdInit(globals{paths: o.Paths}, Env{Stdout: io.Discard, Stderr: w}); err != nil {
			return nil, err
		}
		if err := agentdir.UpgradeInstructions(p.AgentDir, p.StateDir); err != nil {
			fmt.Fprintln(w, "raygent: could not update AGENT.md:", err)
		}
		if up, err := agentdir.UpgradeRules(p.AgentDir); err != nil {
			return nil, err
		} else if up {
			fmt.Fprintln(w, "raygent: rules updated to the open starter ruleset")
		}
	}
	l, err := load(globals{paths: o.Paths, verbose: o.Verbose}, Env{Stderr: w})
	if err != nil {
		return nil, err
	}
	if o.Log == nil {
		l.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	} else {
		l.log = logx.New(w, slog.LevelInfo, false, l.red)
	}
	mainModel, err := l.cfg.Model(config.RoleMain)
	if err != nil {
		return nil, fmt.Errorf("%w (set [models.main] in %s)", err, l.paths.ConfigFile())
	}

	rc, err := rulesConfig(l.paths)
	if err != nil {
		return nil, err
	}
	eng := rules.New(rc)
	if err := eng.Reload(); err != nil {
		return nil, fmt.Errorf("rules: %w (run `raygent rules check`)", err)
	}

	var mu sync.Mutex
	cache := map[string]core.Model{}
	var sizes windows
	models := func(role string) (core.Model, error) {
		mu.Lock()
		defer mu.Unlock()
		if m, ok := cache[role]; ok {
			m.ContextWindow = m.Window(m.Name)
			return m, nil
		}
		c, mc, err := l.model(role)
		if err != nil {
			return core.Model{}, err
		}
		// Bind any saved selection to this provider, transport, and endpoint without
		// putting endpoint text or credentials in the session log.
		scope := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join([]string{mc.Provider, mc.API, mc.BaseURL, mc.Issuer}, "\x00"))))
		rc := &roleClient{Client: c, log: l.log, learn: func(model string, n int) { sizes.learn(scope, model, n) }}
		if mc.Fallback != "" && role != mc.Fallback {
			rc.fallback = func() (llm.Client, config.ModelConfig, error) {
				mu.Lock()
				defer mu.Unlock()
				return l.model(mc.Fallback)
			}
		}
		key := ""
		switch o := c.(type) {
		case *openai.Client:
			key = o.APIKey
		case *chatgpt.Client:
			key = o.Key
		}
		window := func(model string) int { return sizes.of(scope, mc, model) }
		rc.grown = func(model string) {
			if window(model) == 0 {
				sizes.ask(scope, func(ctx context.Context) map[string]int { return askWindows(ctx, c, mc, key, model) })
			}
		}
		m := core.Model{Local: onOwnNetwork(mc), Client: rc, Name: mc.Model, MaxTokens: mc.MaxTokens, EffortScope: scope, Window: window}
		cache[role] = m
		m.ContextWindow = window(m.Name)
		return m, nil
	}

	// The one sign-in the model calls and Settings share (made here, not on the first call).
	for _, role := range []string{config.RoleMain, config.RoleCheap, config.RoleCompaction} {
		if m, err := l.cfg.Model(role); err == nil && m.Provider == config.ProviderChatGPT {
			l.chatgptAuth(m.Issuer)
			break
		}
	}
	b := &BuiltCore{Rules: eng, Config: l.cfg, Model: mainModel.Model, Auto: o.Auto, ChatGPT: l.gpt}
	// SwitchModel changes the main model in config.toml and in the running agent: the next
	// model call of every session uses it.
	b.switchModel = func(name string) error {
		mu.Lock()
		defer mu.Unlock()
		cur, err := l.cfg.Model(config.RoleMain)
		if err != nil {
			return err
		}
		_ = cur
		if err := setModelName(modelFile(l.paths, config.RoleMain), config.RoleMain, name); err != nil {
			return err
		}
		cfg, err := loadConfig(l.paths)
		if err != nil {
			return err
		}
		l.cfg = cfg
		cache = map[string]core.Model{}
		b.Model = name
		return nil
	}
	catalog := func(ctx context.Context) ([]llm.ModelChoice, error) {
		mu.Lock()
		c, mc, err := l.model(config.RoleMain) // same credentials as model calls
		mu.Unlock()
		if err != nil {
			return nil, err
		}
		return catalogOf(ctx, c, mc)
	}
	b.listModels = func(ctx context.Context) ([]string, error) {
		choices, err := catalog(ctx)
		return modelIDs(choices), err
	}
	b.Learner = &learn.Learner{Redactor: l.red, Dir: l.paths.AgentDir, StateDir: l.paths.StateDir, AutoApprove: o.Auto, Log: l.log, Wait: 5 * time.Minute, ImportRoot: config.SolDrive(),
		SkillsFromWork: func() string { return LoadSettings(o.Paths).SkillsFromWork }, Model: func() (learn.Model, error) {
			m, err := models(config.RoleCheap)
			return learn.Model{Client: m.Client, Name: m.Name, Local: m.Local}, err
		}}
	var dec rules.Decider = eng
	if o.Auto {
		dec = autoDecider{eng}
		l.log.Debug("auto mode: confirmations are allowed without asking")
	}
	opts := core.Options{
		Schedules:        o.Schedules,
		Node:             l.paths.Node,
		AgentDir:         l.paths.AgentDir,
		StateDir:         l.paths.StateDir,
		Config:           l.cfg,
		Models:           models,
		ListModelChoices: catalog,
		Decider:          dec,
		Redactor:         l.red,
		Logger:           l.log,
		Artifacts:        o.Artifacts,
		AfterTask: func(ctx context.Context, d core.TaskDone) {
			b.Learner.Observe(ctx, d.Finished())
		},
		OnRead: b.Learner.Read,

		ResumeInterrupted: !o.NoResume && l.cfg.Limits.ResumesInterrupted(),
		Butler: func() core.ButlerSettings {
			st := LoadSettings(o.Paths)
			return core.ButlerSettings{Offers: st.Offers, PerDay: st.OffersPerDay}
		},
		SaveApproval: func(ap core.Approval) error {
			return eng.SaveApproval(ap.Call.Tool, rules.ExactMatch(ap.Call))
		},
	}
	// The Anchor is the background learner. An explicit execution override
	// still reads SolDrive, without racing the Anchor's automatic updates.
	if o.Sol != nil {
		if anchor, err := Anchor(context.Background(), o.Sol); err != nil || anchor.ID != "" {
			opts.AfterTask = nil
			if anchor.ID != "" {
				opts.SharedContext = func(ctx context.Context) (string, error) {
					idx, e := readAnchor(ctx, o.Sol, anchor)
					return idx.PromptSummary(), e
				}
			}
		}
	}
	opts.Tools.WorkDir = ResolveWorkDir(o.Paths, o.WorkDir)
	opts.Tools.Skills = b.Learner
	opts.Tools.MCP = l.mcpServers()
	// Chat's Workbox v2: the runner's SolDrive root at /work, protected paths, runner-local
	// home and scratch, and the owner's Chat access level (docs/CHAT-ACCESS.md). The v1 box on
	// SolDrive/Raygent/Workspace is left as it is.
	box, rootKind := chatWorkbox(l.paths, l.cfg)
	opts.Tools.Runner = box
	opts.Tools.Previews = &preview.Manager{Launch: box.LaunchPreview, Reserved: reservedPorts()}
	opts.Access = chatAccess(l.paths, box, rootKind)
	// Host: this device as its ordinary user (docs/EXECUTION.md). Raygent's own files stay shut
	// to its tools there too.
	if h, err := sandbox.User(filepath.Join(l.paths.StateDir, "sessions", ".keeper")); err != nil {
		opts.Tools.NoHost = err.Error()
	} else {
		opts.Tools.Host, opts.Tools.HostDir = h, o.HostDir
	}
	opts.Tools.Private = append(opts.Tools.Private, sollink.StateDir(), l.paths.ConfigDir)
	opts.Tools.Web.AllowLocal = l.cfg.Web.AllowLocal
	if u := l.cfg.Web.SearchURL; u != "" {
		p, err := websearch.NewSearXNG(u, tools.WebClient(opts.Tools.Web))
		if err != nil {
			return nil, fmt.Errorf("[web] %w", err)
		}
		opts.Tools.Web.Search = p
	}
	if o.Sol != nil {
		link := o.Sol
		// Auto mode: routine edits run as the owner through `sol do` where this device has the sol
		// command. An agent key the owner made does the same within its scopes, in any mode.
		// Everything else is asked about by Sol (sollink.Route).
		link.Direct = o.Auto && sollink.HasSolCommand()
		opts.Tools.Sol = link
		go func() { // look around now, so the first chat does not wait
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			link.Env(ctx)
		}()
		opts.Notify = func(kind, chat, event string, duration time.Duration) {
			st := LoadSettings(o.Paths)
			if !st.Notify || (kind == "done" && duration <= 45*time.Second && st.NotifyDevice == "") {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := link.TaskNotice(ctx, st.NotifyDevice, kind, chat, event); err != nil {
				l.log.Warn("Sol notice unconfirmed; no offline queue", "err", err)
			}
		}
		b.Sol = link
	}
	b.WorkDir = opts.Tools.WorkDir
	if o.ProjectOnly {
		projects := &runner.Projects{State: l.paths.StateDir, Drive: config.SolDrive(), Private: []string{l.paths.AgentDir, l.paths.ConfigDir, l.paths.Secrets}, Offline: l.cfg.Runner.NetworkSet && !l.cfg.Runner.Network}
		opts.Sandbox = projects
		opts.Tools.WorkboxOnly = true
		opts.Tools.WorkDir, opts.Tools.ShellDir = "/work", "/work"
		b.WorkDir, b.Shell, b.Sandbox = "/work", true, projects.Status()
	} else if o.Unsandboxed {
		ws := filepath.Join(l.paths.StateDir, "workspace")
		h := &sandbox.Host{Dir: filepath.Join(l.paths.StateDir, "sessions", ".keeper")}
		if uid, gid, ok := shellUser(); ok {
			// The box: the core is root, the shell its own user (scripts/raygent-box.sh).
			if err := handOver(l.paths.StateDir, uid, gid); err != nil {
				return nil, err
			}
			h.UID, h.GID = uid, gid
			opts.Tools.ShellUID, opts.Tools.ShellGID = uid, gid
			home := os.Getenv("RAYGENT_SHELL_HOME")
			if home == "" {
				home = "/home/agent"
			}
			path := os.Getenv("PATH")
			if path == "" {
				path = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
			}
			h.Env = []string{"PATH=" + path, "HOME=" + home, "LANG=C.UTF-8", "USER=agent"}
		}
		opts.Sandbox = h
		opts.Tools.Host = h
		opts.Tools.ShellDir = opts.Tools.WorkDir
		// RAYGENT_SHELL_DIR starts the shell in a subfolder, such as a mounted project.
		if d := os.Getenv("RAYGENT_SHELL_DIR"); d != "" && strings.HasPrefix(filepath.Clean(d)+"/", ws+"/") {
			opts.Tools.ShellDir, opts.Tools.WorkDir = filepath.Clean(d), filepath.Clean(d)
		}
		b.Sandbox = h.Status()
		b.Shell = true
		b.HostShell = true
		l.log.Debug("shell on, running as this user")
	} else {
		// The terminal's Coder keeps the v1 Workbox on Workspace: never the broad SolDrive
		// mount, which belongs to Chat and its access levels.
		shell := runner.CoderShell{Podman: &runner.Podman{Image: l.cfg.Runner.Image, WorkDir: workboxDir(l.paths), Network: l.cfg.Runner.Network}}
		opts.Sandbox = shell
		opts.Tools.WorkboxOnly = true
		opts.Tools.WorkDir, opts.Tools.ShellDir = "/work", "/work"
		b.WorkDir, b.Shell, b.Sandbox = "/work", true, shell.Status()
	}
	a, err := core.New(opts)
	if err != nil {
		return nil, err
	}
	b.Agent = a
	b.Learner.OnDraft = func(session string, k learn.Skill) {
		if err := a.OfferSkill(core.SessionID(session), k.Name, k.Description, k.Revision); err != nil {
			l.log.Info("skill draft waits in Memory & skills", "skill", k.Name, "why", err)
		}
	}
	return b, nil
}

// workboxDir is the one host folder the workbox mounts: SolDrive/Raygent/Workspace when SolDrive
// is on this disk (scripts and outputs sync), else workbox/ in the node-local state directory.
func workboxDir(p config.Paths) string {
	if d := config.SolDrive(); d != "" {
		return filepath.Join(d, "Raygent", "Workspace")
	}
	return filepath.Join(p.StateDir, "workbox")
}

// cmdRun starts a session in the terminal, streams it, and answers
// confirmations on stdin. With no prompt it reads prompts interactively.
func cmdRun(ctx context.Context, g globals, args []string, env Env) error {
	o := CoreOptions{Paths: g.paths, Log: env.Stderr, Verbose: g.verbose}
	choice, tail, err := targetArgs(args)
	if err != nil {
		return err
	}
	rest := o.ParseFlags(tail)
	if len(rest) == 0 && env.Stdin != nil && isTerminal(env.Stdin) {
		// Interactive with no task: the full-screen UI is the better way to talk.
		return cmdTUI(ctx, g, args, env)
	}
	if (choice == "" || choice == "local") && g.paths == (config.Paths{}) {
		c, _, err := localcli.Connect(ctx)
		if err != nil {
			return err
		}
		if c != nil {
			project := ""
			if o.WorkDir != "" {
				project, err = filepath.Abs(o.WorkDir)
				if err != nil {
					return err
				}
			}
			return runOnProject(ctx, c, env, joinArgs(rest), project, core.WorkChoice{Location: o.Location, Access: o.Access})
		}
	}
	o.Sol = SolLink(ctx, g.paths)
	c, _, err := terminalTarget(ctx, g.paths, o.Sol, choice)
	if err != nil {
		return err
	}
	if c != nil {
		return runOn(ctx, c, env, joinArgs(rest), core.WorkChoice{Location: o.Location, Access: o.Access})
	}
	if o.HostDir, err = hostDir(o.WorkDir); err != nil {
		return err
	}
	o.NoResume = true // one shot: leave the work of other chats alone
	b, err := BuildCore(o)
	if err != nil {
		return err
	}
	defer b.Agent.Close()
	want, err := placeFor(ctx, b.Agent, env, core.WorkChoice{Location: o.Location, Access: o.Access})
	if err != nil {
		return err
	}
	if want.Location == core.OnHost {
		fmt.Fprintln(env.Stderr, "in", o.HostDir)
	} else if o.WorkDir != "" {
		return errors.New("in Podman the terminal works in its own folder. Leave out --dir, or use --on host")
	}

	t := newTerm(env)
	prompt := joinArgs(rest)
	var id core.SessionID
	for {
		if prompt == "" {
			p, ok := t.ask("\n> ")
			if !ok {
				return nil
			}
			if prompt = p; prompt == "" {
				continue
			}
		}
		if id == "" {
			info, err := b.Agent.Start(ctx, core.NewSession{Prompt: prompt, Origin: core.OriginClient, Location: want.Location, Access: want.Access})
			if err != nil {
				return err
			}
			id = info.ID
			fmt.Fprintf(env.Stderr, "session %s\n", id)
		} else if err := b.Agent.Prompt(ctx, id, prompt); err != nil {
			return err
		}
		if err := t.follow(ctx, b.Agent, id); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			fmt.Fprintln(env.Stderr, "task:", err)
		}
		prompt = ""
		if !t.interactive {
			return nil
		}
	}
}

// hostDir is where a command in this terminal starts on Host: --dir, else the current folder.
func hostDir(dir string) (string, error) {
	if dir == "" {
		return os.Getwd()
	}
	return filepath.Abs(dir)
}

// ParseFlags takes --dev-unsandboxed, --auto, --dir, --on and --access out of args (also from the
// environment: RAYGENT_DEV_UNSANDBOXED=1, RAYGENT_AUTO=1) and returns the rest.
func (o *CoreOptions) ParseFlags(args []string) []string {
	st := LoadSettings(o.Paths)
	o.Unsandboxed = o.Unsandboxed || st.Shell || os.Getenv("RAYGENT_DEV_UNSANDBOXED") == "1"
	o.Auto = o.Auto || st.Auto || os.Getenv("RAYGENT_AUTO") == "1"
	var rest []string
	want := ""
	for _, a := range args {
		switch want {
		case "dir":
			o.WorkDir, want = a, ""
			continue
		case "on":
			o.Location, want = core.Location(a), ""
			continue
		case "access":
			o.Access, want = core.AccessMode(a), ""
			continue
		}
		if v, ok := strings.CutPrefix(a, "--on="); ok {
			o.Location = core.Location(v)
			continue
		}
		if v, ok := strings.CutPrefix(a, "--access="); ok {
			o.Access = core.AccessMode(v)
			continue
		}
		if v, ok := strings.CutPrefix(a, "--dir="); ok {
			o.WorkDir = v
			continue
		}
		switch a {
		case "--dev-unsandboxed":
			o.Unsandboxed = true
		case "--auto":
			o.Auto = true
		case "--dir", "--on", "--access":
			want = a[2:]
		default:
			rest = append(rest, a)
		}
	}
	switch want {
	case "on":
		o.Location = "nothing"
	case "access":
		o.Access = "nothing"
	}
	return rest
}

// shellUser reads RAYGENT_SHELL_UID and RAYGENT_SHELL_GID, which the box sets when the core
// runs as root.
func shellUser() (uid, gid int, ok bool) {
	u, g := os.Getenv("RAYGENT_SHELL_UID"), os.Getenv("RAYGENT_SHELL_GID")
	if u == "" || os.Geteuid() != 0 {
		return 0, 0, false
	}
	uid, err1 := strconv.Atoi(u)
	gid, err2 := strconv.Atoi(g)
	if err1 != nil || err2 != nil || uid <= 0 || gid <= 0 {
		return 0, 0, false
	}
	return uid, gid, true
}

// handOver makes the workspace the shell user's and the rest of the agent directory the
// core's alone: the shell can pass through agent/ to reach workspace/, but cannot list it or
// read rules, sessions, memory or metrics.
func handOver(agentDir string, uid, gid int) error {
	if err := os.Chmod(agentDir, 0o711); err != nil {
		return err
	}
	entries, err := os.ReadDir(agentDir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		p := filepath.Join(agentDir, e.Name())
		if e.Name() == "workspace" {
			continue
		}
		if e.IsDir() {
			if err := os.Chmod(p, 0o700); err != nil {
				return err
			}
		} else if err := os.Chmod(p, 0o600); err != nil && !errors.Is(err, os.ErrPermission) {
			// config.toml may be a read-only mount; its mode is the host's business.
			continue
		}
	}
	ws := filepath.Join(agentDir, "workspace")
	for _, p := range []string{ws, filepath.Join(ws, ".outputs")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			return err
		}
		if err := os.Lchown(p, uid, gid); err != nil {
			return err
		}
	}
	return nil
}

// ResolveWorkDir picks where the agent works: dir if given, else RAYGENT_WORKDIR, else the
// workdir setting, else ~/SolDrive when Sol started Raygent (the home folder without one),
// else the current directory.
func ResolveWorkDir(p config.Paths, dir string) string {
	if dir == "" {
		dir = os.Getenv("RAYGENT_WORKDIR")
	}
	if dir == "" {
		dir = LoadSettings(p).WorkDir
	}
	home, _ := os.UserHomeDir()
	if dir == "" && os.Getenv("SOL_API") != "" && home != "" {
		dir = home
		if st, err := os.Stat(filepath.Join(home, "SolDrive")); err == nil && st.IsDir() {
			dir = filepath.Join(home, "SolDrive")
		}
	}
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if strings.HasPrefix(dir, "~/") && home != "" {
		dir = filepath.Join(home, dir[2:])
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if r, err := filepath.EvalSymlinks(dir); err == nil {
		dir = r
	}
	return dir
}

// listModels asks an OpenAI-compatible endpoint for its models (GET <base>/models).
func listModels(ctx context.Context, base, key string) ([]string, error) {
	choices, err := modelCatalog(ctx, base, key)
	if err != nil {
		return nil, err
	}
	return modelIDs(choices), nil
}

func modelIDs(choices []llm.ModelChoice) []string {
	var ids []string
	for _, c := range choices {
		ids = append(ids, c.ID)
	}
	return ids
}

func modelCatalog(ctx context.Context, base, key string) ([]llm.ModelChoice, error) {
	var out struct {
		Data []struct {
			llm.ModelChoice
			// How the servers that say so name the context window: OpenRouter, vLLM, Mistral
			// and Groq, and llama.cpp with the size it was started with.
			Architecture struct {
				Inputs []string `json:"input_modalities"`
			} `json:"architecture"`
			Length   int `json:"context_length"`
			MaxModel int `json:"max_model_len"`
			MaxCtx   int `json:"max_context_length"`
			Meta     struct {
				N int `json:"n_ctx"`
			} `json:"meta"`
		} `json:"data"`
		Models []struct {
			Name string `json:"name"`
		} `json:"models"` // Ollama's native shape, just in case
	}
	err := llm.GetModels(ctx, http.DefaultClient, strings.TrimRight(base, "/")+"/models", func(r *http.Request) {
		if key != "" {
			r.Header.Set("Authorization", "Bearer "+key)
		}
	}, &out)
	if err != nil {
		return nil, err
	}
	var list []llm.ModelChoice
	for _, m := range out.Data {
		if m.InputModalities == nil {
			m.InputModalities = m.Architecture.Inputs
		}
		m.Window = cmp.Or(m.Window, m.Length, m.MaxModel, m.Meta.N, m.MaxCtx)
		list = append(list, m.ModelChoice)
	}
	if len(out.Data) == 0 {
		for _, m := range out.Models {
			list = append(list, llm.ModelChoice{ID: m.Name})
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, nil
}

// apiCatalog fills a small, exact-ID fallback only for OpenAI's official API.
// Its /models may not advertise reasoning levels. The documented capabilities:
// https://developers.openai.com/api/docs/models
// https://developers.openai.com/api/docs/guides/deployment-checklist
// https://developers.openai.com/api/docs/guides/reasoning?api-mode=chat
// The official ChatGPT plan flow uses the same public Responses endpoint:
// https://developers.openai.com/siwc/token-sharing-open-source/models-and-inference
// Custom URLs never borrow its API-level assumptions.
func apiCatalog(ctx context.Context, base, key string, responses bool) ([]llm.ModelChoice, error) {
	choices, err := modelCatalog(ctx, base, key)
	if err == nil {
		addOfficialAPIEfforts(base, responses, choices)
	}
	return choices, err
}

func addOfficialAPIEfforts(base string, responses bool, choices []llm.ModelChoice) {
	if !officialBase(base) {
		return
	}
	for i := range choices {
		if choices[i].Efforts == nil {
			choices[i].Efforts = officialAPIEfforts(choices[i].ID, responses)
		}
	}
}

func officialAPIEfforts(model string, responses bool) []llm.EffortPreset {
	var names []string
	switch model {
	case "gpt-6-luna":
		// With tools Chat Completions only accepts "none".
		if !responses {
			return []llm.EffortPreset{{Effort: "none"}}
		}
		fallthrough
	case "gpt-6-sol", "gpt-6.1-terra":
		names = append(names, "none")
	case "gpt-6.3-astra", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6-astra", "gpt-6.1-sol":
	default:
		return nil
	}
	names = append(names, "low", "medium", "high", "xhigh")
	// The Chat Completions endpoint may reject max; do not infer it from Responses.
	if responses {
		names = append(names, "max")
	}
	var out []llm.EffortPreset
	for _, name := range names {
		out = append(out, llm.EffortPreset{Effort: name})
	}
	return out
}

// reservedPorts are loopback ports a preview must never take: Sol's own and Raygent's web UI.
func reservedPorts() []int { return []int{7777, 8795} }

// WorkboxDir returns the project root used by both coding surfaces.
func WorkboxDir(p config.Paths) string { return workboxDir(p) }
