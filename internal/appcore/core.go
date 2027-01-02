// Package appcore shares the live agent across standalone and embedded entry points.
package appcore

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"github.com/apv022/raygent/internal/coding"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/chatlib"
	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/planning"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
	"github.com/apv022/raygent/internal/workspace"
	"github.com/apv022/sol/sdk/go/sol"
)

// hotCore is the agent the app serves. Until a model is set up it is a scripted demo with a
// banner that says so; saving a model (raygent.setup) builds the real agent and swaps it in,
// with no restart. Sessions live on disk, so the new agent sees the old ones.
type hotCore struct {
	jobs         *jobs.Manager
	stopJobs     context.CancelFunc
	planner      *planning.Manager
	voiceClient  *remote.Client
	voiceBinding string
	coding       *coding.Manager
	paths        config.Paths
	args         []string
	sol          *sollink.Link // nil without Sol
	arts         *artifact.Store

	settingsMu sync.Mutex
	mu         sync.RWMutex
	remoteOn   string // the device whose agent this one uses; "" runs its own
	phoneHost  string // explicit device ID associated with the installed remote client
	moved      string // the last automatic change of runner, until the owner chooses one
	c          core.Core
	built      *cli.BuiltCore
	libMu      sync.Mutex
	reader     *chatlib.Reader // the library copy made through Files, for a device without SolDrive on disk
	lib        *library        // mirrors local chats into the shared library; nil when remote or no SolDrive
	err        error

	gpt gptState
}

// New builds the app's agent. Flags come from the environment (RAYGENT_DEV_UNSANDBOXED=1,
// RAYGENT_AUTO=1) or extraArgs.
func New(_ context.Context, paths config.Paths, link *sollink.Link, extraArgs ...string) (*hotCore, func(context.Context) solapp.Status, error) {
	h := &hotCore{paths: paths, args: extraArgs, sol: link}
	if p, err := config.ResolvePaths(paths); err == nil && p.StateDir != "" {
		if !clientOnly() {
			if link != nil {
				h.jobs, err = jobs.Open(filepath.Join(p.StateDir, "schedules"))
				if err != nil {
					log.Print("schedules unavailable on this runner")
				}
				h.planner, err = planning.Open(filepath.Join(p.StateDir, "daily-planning"), h.planningCheck, h.planningNotice)
				if err != nil {
					log.Print("daily planning unavailable on this runner")
				}
			}
			h.coding = coding.Open(filepath.Join(p.StateDir, "native-coding"), coding.Native(cli.WorkboxDir(p), func() bool {
				cfg, e := config.Load(p.ConfigFile())
				return e == nil && cfg.Runner.Network
			}))
		}
		// Node-local, beside the session logs; never in the synced brain.
		if h.arts, err = artifact.Open(filepath.Join(p.StateDir, "artifacts")); err != nil {
			log.Printf("artifacts unavailable: %v", err)
		}
	}
	h.Rebuild()
	if h.jobs != nil {
		ctx, stop := context.WithCancel(context.Background())
		h.stopJobs = stop
		go h.jobs.Serve(ctx, jobHost{h})
		go h.solEvents(ctx, 5*time.Second)
	}
	if h.planner != nil {
		h.planner.Start()
	}
	return h, h.Status, nil
}

// Rebuild refreshes the active core after settings change.
func (h *hotCore) Rebuild() error {
	h.stopLibrary() // restarted below when this device runs its own agent
	// Another of my devices runs the agent for this one (the phone using the desktop).
	// A saved choice is never ignored: without Sol the chosen device can't be reached, and
	// tasks fail instead of running here.
	st := cli.LoadSettings(h.paths)
	if !st.Local && (st.Host == "" || st.HostAuto) && h.sol != nil {
		anchor, err := cli.Anchor(context.Background(), h.sol)
		if err != nil && st.Host == "" {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.built != nil {
				_ = h.built.Agent.Close()
			}
			h.c, h.built, h.err, h.remoteOn = noRunner(err.Error()), nil, err, "none"
			return err
		}
		if anchor.ID != "" && (anchor.ID != st.Host || anchor.Name != st.HostName) {
			h.noteMove(st.HostName, anchor.Name)
			st.Host, st.HostName, st.HostAuto = anchor.ID, anchor.Name, true
			if err := cli.SaveSettings(h.paths, st); err != nil {
				log.Printf("could not remember the Anchor: %v", err)
			}
		}
	}
	if clientOnly() && st.Host == "" {
		// A client never runs an agent. With no explicit choice it finds a runner: the one
		// reachable, or the configured anchor. An automatic pick may move (the anchor came
		// online); the person's own choice (HostAuto false) is never replaced.
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		r, why := h.discoverHost(ctx)
		cancel()
		switch {
		case r != nil:
			h.noteMove(st.HostName, r.Name)
			st.Host, st.HostName, st.HostAuto = r.ID, r.Name, true
			if err := cli.SaveSettings(h.paths, st); err != nil {
				log.Printf("could not remember the runner: %v", err)
			}
		case st.Host == "":
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.built != nil {
				_ = h.built.Agent.Close()
			}
			h.c, h.built, h.err, h.remoteOn = noRunner(why), nil, errors.New(why), "none"
			return h.err
		}
	}
	if st.Host != "" {
		name := st.HostName
		if name == "" {
			name = st.Host
		}
		var me sol.WhoAmI
		err := errors.New("Sol is not connected; tasks are set to run on " + name)
		if h.sol != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			me, err = h.sol.API().WhoAmI(ctx)
			cancel()
		}
		st.HostName = name
		if err == nil && !slices.Contains(me.App.Scopes, "dial") {
			// An older registration: Sol would refuse every call to the chosen device. Say so
			// now, as a permission problem, instead of an empty history.
			err = &sol.Error{Code: "forbidden", Message: "the app's manifest lacks the dial scope"}
		}
		if err == nil {
			client := remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, st.Host), st.HostName)
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.built != nil {
				_ = h.built.Agent.Close()
			}
			h.c, h.built, h.err, h.remoteOn = client, nil, nil, st.HostName
			h.phoneHost = ""
			if !st.HostAuto && !st.Local {
				h.phoneHost = st.Host
			}
			return nil
		}
		// Never fall back to running here: the owner chose the device.
		log.Printf("cannot use the agent on %s: %v; not running tasks here", st.HostName, err)
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.built != nil {
			_ = h.built.Agent.Close()
		}
		h.c, h.built, h.err, h.remoteOn = remote.Unavailable{Name: st.HostName, Cause: err}, nil, err, st.HostName
		return err
	}
	h.mu.Lock()
	h.remoteOn = ""
	h.mu.Unlock()
	o := cli.CoreOptions{ProjectOnly: true, Paths: h.paths, Log: os.Stderr, Sol: h.sol, Artifacts: h.arts}
	if h.jobs != nil {
		o.Schedules = &core.Schedules{Manager: h.jobs, Host: jobHost{h}}
	}
	o.ParseFlags(h.args)
	b, err := cli.BuildCore(o)
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		log.Printf("agent not started: %v", err)
		h.err = err
		if h.c == nil {
			h.c = fakecore.New(h.paths.Node, fakecore.Options{Delay: 40_000_000})
		}
		return err
	}
	if h.built != nil {
		_ = h.built.Agent.Close()
	}
	h.c, h.built, h.err = b.Agent, b, nil
	h.startLibraryLocked(b.Agent)
	return nil
}

func (h *hotCore) Setup(ctx context.Context, s solapp.Setup) error {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if clientOnly() || cli.LoadSettings(h.paths).Host != "" {
		return errors.New("use Configure model under Run tasks on for the selected runner")
	}
	role := s.Role
	if role == "" {
		role = config.RoleMain
	}
	if role != config.RoleMain && role != config.RoleCheap {
		return errors.New("role is main or cheap")
	}
	var err error
	opts := cli.ModelOptions{API: s.API, ReasoningEffort: s.ReasoningEffort, Provider: s.Provider}
	if (s.SolCrypt || s.Raypass) && s.Key != "" {
		err = cli.SetupRoleRaypassOptions(ctx, h.paths, role, s.BaseURL, s.Model, s.Key, opts)
	} else {
		err = cli.SetupRoleOptions(h.paths, role, s.BaseURL, s.Model, s.Key, opts)
	}
	if err != nil {
		return err
	}
	return h.Rebuild()
}

// forced reports which switches the command line or environment turned on (the box does);
// the panel shows them on and locked.
func (h *hotCore) forced() (shell, auto bool) {
	shell = os.Getenv("RAYGENT_DEV_UNSANDBOXED") == "1"
	auto = os.Getenv("RAYGENT_AUTO") == "1"
	for _, a := range h.args {
		shell = shell || a == "--dev-unsandboxed"
		auto = auto || a == "--auto"
	}
	return shell, auto
}

func (h *hotCore) Settings(context.Context) (map[string]any, error) {
	st := cli.LoadSettings(h.paths)
	fs, fa := h.forced()
	files, err := cli.RuleFiles(h.paths)
	if err != nil {
		return nil, err
	}
	model := func(role string) map[string]any {
		m, ok := cli.ModelOf(h.paths, role)
		if !ok {
			return nil
		}
		return map[string]any{"base_url": m.BaseURL, "model": m.Model, "provider": m.Provider, "api": m.API, "reasoning_effort": m.ReasoningEffort, "solcrypt": cli.VaultReference(m.Key), "raypass": cli.VaultReference(m.Key)}
	}
	h.mu.RLock()
	b := h.built
	h.mu.RUnlock()
	out := map[string]any{
		"notify": st.Notify, "notify_device": st.NotifyDevice, "shell": st.Shell || fs, "shell_locked": fs, "auto": st.Auto || fa, "auto_locked": fa,
		"boxed": os.Getenv("RAYGENT_SHELL_UID") != "",
		"main":  model(config.RoleMain), "cheap": model(config.RoleCheap),
		"agent_md": cli.AgentMD(h.paths), "rules": files,
		"workdir": st.WorkDir, "workdir_now": cli.ResolveWorkDir(h.paths, ""), "agent_name": st.AgentName, "agent_icon": st.AgentIcon,
		"offers": st.Offers, "offers_per_day": st.OffersPerDay, "skills_from_work": st.SkillsFromWork,
		"soldrive": config.SolDrive() != "", "brain": h.brainDir(),
		"client_only": clientOnly(), "host_auto": st.HostAuto, "local_runner": st.Local, "sol": h.sol != nil, "host": st.Host, "host_name": st.HostName, "devices": h.devices(),
	}
	if b != nil {
		out["sandbox"] = b.Sandbox
	}
	return out, nil
}

func (h *hotCore) SaveSettings(_ context.Context, c solapp.SettingsChange) error {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	if c.AgentMD != nil {
		if err := cli.SaveAgentMD(h.paths, *c.AgentMD); err != nil {
			return err
		}
	}
	if c.RuleFile != nil {
		if err := cli.SaveRuleFile(h.paths, c.RuleFile.Name, c.RuleFile.Text); err != nil {
			return err
		}
	}
	if c.Notify != nil || c.NotifyDevice != nil || c.Shell != nil || c.Auto != nil || c.WorkDir != nil || c.Host != nil || c.AgentName != nil || c.AgentIcon != nil || c.Offers != nil || c.OffersPerDay != nil || c.SkillsFromWork != nil {
		st := cli.LoadSettings(h.paths)
		if c.Offers != nil {
			st.Offers = *c.Offers
		}
		if c.OffersPerDay != nil {
			if *c.OffersPerDay < 0 || *c.OffersPerDay > 20 {
				return errors.New("choose 1 to 20 suggestions a day, or 0 for the default")
			}
			st.OffersPerDay = *c.OffersPerDay
		}
		if c.SkillsFromWork != nil {
			v, err := cli.CleanSkillsFromWork(*c.SkillsFromWork)
			if err != nil {
				return err
			}
			st.SkillsFromWork = v
		}
		if c.AgentName != nil {
			n, err := cli.CleanAgentName(*c.AgentName)
			if err != nil {
				return err
			}
			st.AgentName = n
		}
		if c.AgentIcon != nil {
			n, err := cli.CleanAgentIcon(*c.AgentIcon)
			if err != nil {
				return err
			}
			st.AgentIcon = n
		}
		if c.Notify != nil {
			st.Notify = *c.Notify
		}
		if c.NotifyDevice != nil {
			id := *c.NotifyDevice
			if id != "" {
				found := false
				for _, d := range h.devices() {
					if d["id"] == id {
						found = true
					}
				}
				if !found {
					return fmt.Errorf("choose another paired device")
				}
			}
			st.NotifyDevice = id
		}
		if c.Host != nil {
			if c.Host.ID == "local" && clientOnly() {
				return errors.New("choose a paired runner on this client")
			}
			st.Local = c.Host.ID == "local" && !clientOnly()
			st.Host, st.HostName, st.HostAuto = c.Host.ID, c.Host.Name, false
			h.mu.Lock()
			h.moved = ""
			h.mu.Unlock()
			if st.Local {
				st.Host, st.HostName = "", ""
			}
		}
		if c.WorkDir != nil {
			d := strings.TrimSpace(*c.WorkDir)
			if d != "" {
				if fi, err := os.Stat(cli.ResolveWorkDir(h.paths, d)); err != nil || !fi.IsDir() {
					return fmt.Errorf("%s is not a folder", d)
				}
			}
			st.WorkDir = d
		}
		if c.Shell != nil {
			st.Shell = *c.Shell
		}
		if c.Auto != nil {
			st.Auto = *c.Auto
		}
		if err := cli.SaveSettings(h.paths, st); err != nil {
			return err
		}
	}
	// New rules or switches take effect in a fresh agent; sessions stay on disk. AGENT.md
	// needs no restart: each new session reads it.
	if c.Shell != nil || c.Auto != nil || c.RuleFile != nil || c.WorkDir != nil || c.Host != nil {
		_ = h.Rebuild()
	}
	return nil
}

func (h *hotCore) Models(ctx context.Context) (string, []string, error) {
	h.mu.RLock()
	b := h.built
	h.mu.RUnlock()
	if b == nil {
		return "", nil, errNoModel
	}
	list, err := b.Models(ctx)
	return b.Model, list, err
}

var _ solapp.ModelLister = (*hotCore)(nil)

// ListModels lists an endpoint's models for the settings panel; see cli.ListModelsFor.
func (h *hotCore) ListModels(ctx context.Context, role, baseURL, key string) ([]string, error) {
	return cli.ListModelsFor(ctx, h.paths, role, baseURL, key)
}

func (h *hotCore) SetModel(_ context.Context, name string) error {
	h.settingsMu.Lock()
	defer h.settingsMu.Unlock()
	h.mu.RLock()
	b := h.built
	h.mu.RUnlock()
	if b == nil {
		return errNoModel
	}
	return b.SwitchModel(name)
}

func (h *hotCore) Explain(_ context.Context, line string) (string, error) {
	return cli.Explain(h.paths, strings.Fields(line))
}

// noteMove records an automatic change of runner, so the UI can say it happened.
func (h *hotCore) noteMove(from, to string) {
	if from == "" {
		from = "this device"
		if clientOnly() {
			return // a client's first runner is not a change
		}
	}
	if from == to {
		return
	}
	h.mu.Lock()
	h.moved = fmt.Sprintf("Tasks now run on %s instead of %s. Choose a runner yourself to keep it fixed.", to, from)
	h.mu.Unlock()
}

// Status is the runner's state, with the runner itself spelled out.
func (h *hotCore) Status(ctx context.Context) solapp.Status {
	st := h.status(ctx)
	set := cli.LoadSettings(h.paths)
	h.mu.RLock()
	c, on, moved := h.c, h.remoteOn, h.moved
	h.mu.RUnlock()
	r := solapp.Runner{Name: h.paths.Node, Local: on == "", Choice: "owner", State: remote.StateReady, Reason: st.Note, Changed: moved}
	switch {
	case on == "":
		if !set.Local {
			r.Choice = "automatic"
		}
		if c != nil && r.Name == "" {
			r.Name = c.Node()
		}
		if h.sol != nil {
			wctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			if me, err := h.sol.API().WhoAmI(wctx); err == nil {
				r.ID, r.Name = me.Device.ID, me.Device.Name
			}
			cancel()
		}
		if !st.ModelConfigured {
			r.State = "setup"
		}
	case set.Host == "":
		r.Name, r.Choice, r.State = "", "none", remote.StateOffline
	default:
		r.ID, r.Name = set.Host, on
		if set.HostAuto {
			r.Choice = "automatic"
		}
		if !st.ModelConfigured {
			r.State = st.Runner.State
		}
	}
	if r.State == remote.StateReady {
		r.Reason = ""
	}
	st.Runner = r
	return st
}

func (h *hotCore) status(ctx context.Context) solapp.Status {
	h.mu.RLock()
	b, c, on := h.built, h.c, h.remoteOn
	h.mu.RUnlock()
	if on != "" {
		st := solapp.Status{Remote: true, Model: "agent on " + on}
		switch c := c.(type) {
		case remote.Unavailable:
			st.Runner.State = remote.State(remote.Info{}, c.Cause)
			if c.Say != "" {
				st.Model, st.Note = "no computer to run on", c.Say
				break
			}
			st.Note = "Tasks run on " + on + ", which can't be reached from here (" + c.Cause.Error() + "). Nothing runs on this device. Check Run tasks on in Settings."
		case *remote.Client:
			pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
			info, err := c.Hello(pctx)
			cancel()
			switch {
			case err != nil:
				st.Runner.State = remote.State(info, err)
				st.Note = "Cannot reach " + on + ". Nothing runs on this device. Check Run tasks on in Settings."
			case remote.State(info, nil) != remote.StateReady:
				st.Runner.State = remote.StateOld
				st.Note = on + " cannot run this version of Raygent. Choose a compatible runner in Settings."
			case !info.ModelConfigured:
				st.Runner.State = "setup"
				st.Note = "Check model setup on " + on + " or choose another runner in Settings."
			default:
				st.ModelConfigured = true
				st.CoderShell = info.CoderShell
				if info.Model != "" {
					st.Model = info.Model
				}
			}
		}
		return st
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if b == nil {
		note := "No model set up yet. Until there is one, this is a scripted demo."
		if h.err != nil && !strings.Contains(h.err.Error(), "[models.main]") {
			note = "The agent could not start: " + h.err.Error() + ". Until it does, this is a scripted demo."
		}
		return solapp.Status{Note: note}
	}
	st := solapp.Status{ModelConfigured: true, Model: b.Model, Sandbox: b.Sandbox, CoderShell: "project"}
	if b.HostShell {
		st.CoderShell = "host"
		if b.Auto {
			st.CoderShell = "host-auto"
		}
	}
	return st
}

var _ solapp.Reacher = (*hotCore)(nil)

// Reachable says whether tasks can run now: always here, and on another device only when it
// answers. An unavailable device is an error, never a reason to run here.
func (h *hotCore) Reachable(ctx context.Context) error {
	h.mu.RLock()
	c := h.c
	h.mu.RUnlock()
	switch c := c.(type) {
	case remote.Unavailable:
		_, err := c.Start(ctx, core.NewSession{})
		return err
	case *remote.Client:
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if err := c.Ping(pctx); err != nil {
			return fmt.Errorf("the agent on %s is not reachable now (%v); nothing runs on this device", c.Node(), err)
		}
	}
	return nil
}

func (h *hotCore) Close() error {
	if h.jobs != nil {
		h.stopJobs()
		h.jobs.Close()
	}
	if h.planner != nil {
		h.planner.Close()
	}
	if h.coding != nil {
		h.coding.Close()
	}
	h.stopLibrary()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.built != nil {
		return h.built.Agent.Close()
	}
	return nil
}

func (h *hotCore) cur() core.Core { h.mu.RLock(); defer h.mu.RUnlock(); return h.c }

func (h *hotCore) Node() string { return h.cur().Node() }
func (h *hotCore) Start(ctx context.Context, s core.NewSession) (core.SessionInfo, error) {
	h.mu.RLock()
	local := h.remoteOn == ""
	target := h.c
	ready := h.built != nil && h.err == nil
	h.mu.RUnlock()
	if core.HasPicture(ctx) {
		if _, ok := target.(*core.Agent); !ok || !local || !ready {
			return core.SessionInfo{}, errors.New("pictures need a configured local Chat runner")
		}
	}
	if s.Dispatch != nil {
		if s.Mode != core.ModeCoder || s.Project == "" || h.sol == nil || (!local && !h.paired(ctx, s.ProjectDevice)) {
			return core.SessionInfo{}, errors.New("verify this Chat's Sol runner before dispatch")
		}
	}
	if s.Mode != core.ModeChat && s.Project != "" {
		if local && !ready {
			return core.SessionInfo{}, errors.New("configure the selected runner before opening a project")
		}
		if local && s.ProjectDevice != "" {
			if h.sol == nil {
				return core.SessionInfo{}, errors.New("project runner unavailable")
			}
			me, e := h.sol.API().WhoAmI(ctx)
			if e != nil || me.Device.ID != s.ProjectDevice {
				return core.SessionInfo{}, errors.New("project runner changed, choose the project again")
			}
		}
		if !local && (s.ProjectDevice == "" || s.ProjectDevice != cli.LoadSettings(h.paths).Host) {
			return core.SessionInfo{}, errors.New("project runner changed, choose the project again")
		}
	}
	if local && s.Mode == core.ModeChat {
		if h.planner.HasBrief() && s.Origin == core.OriginClient && s.Parent == "" {
			if me, e := h.sol.API().WhoAmI(ctx); e == nil {
				ctx = core.WithPlanning(ctx, h.planner.Brief(me.Person.ID, me.Device.ID, time.Now()))
			}
		}
		s.Grants = h.defaultChatGrants(ctx) // the host decides, so a phone and a laptop agree
	}
	info, err := target.Start(ctx, s)
	if err == nil {
		h.mirrored(info.ID)
	}
	return info, err
}
func (h *hotCore) Prompt(ctx context.Context, id core.SessionID, text string) error {
	c := h.cur()
	if core.HasPicture(ctx) {
		if _, ok := c.(*core.Agent); !ok {
			return errors.New("pictures need a configured local Chat runner")
		}
	}
	if client, ok := c.(*remote.Client); ok {
		current, err := client.Session(ctx, id)
		if err != nil {
			return err
		}
		if current.Mode != core.ModeChat && current.Project == "" {
			return errors.New("open a new isolated Coder task and select a project on the updated runner")
		}
	}
	if a, ok := c.(*core.Agent); ok {
		if info, err := a.Session(ctx, id); err == nil && info.Mode == core.ModeChat {
			if err := a.UseChatTools(id, chatDefaults(a.GrantStatus(ctx))); err != nil {
				return err
			}
		}
	}
	err := c.Prompt(ctx, id, text)
	if err == nil {
		h.mirrored(id)
	}
	return err
}
func (h *hotCore) Cancel(ctx context.Context, id core.SessionID) error {
	return h.cur().Cancel(ctx, id)
}
func (h *hotCore) Confirm(ctx context.Context, id core.SessionID, confirmID string, a core.Answer) error {
	return h.cur().Confirm(ctx, id, confirmID, a)
}
func (h *hotCore) Sessions(ctx context.Context) ([]core.SessionInfo, error) {
	return h.cur().Sessions(ctx)
}
func (h *hotCore) Session(ctx context.Context, id core.SessionID) (core.SessionInfo, error) {
	return h.cur().Session(ctx, id)
}
func (h *hotCore) Events(ctx context.Context, id core.SessionID, after int64) (<-chan core.Event, error) {
	return h.cur().Events(ctx, id, after)
}
func (h *hotCore) Rename(ctx context.Context, id core.SessionID, title string) error {
	return h.cur().Rename(ctx, id, title)
}

var _ core.Granter = (*hotCore)(nil)

// SetGrants forwards to the current core; a remote desktop's agent doesn't take it yet.
func (h *hotCore) SetGrants(ctx context.Context, id core.SessionID, grants []string) (core.SessionInfo, error) {
	c := h.cur()
	if info, err := c.Session(ctx, id); err == nil && info.Mode == core.ModeChat {
		return info, nil
	}
	if g, ok := c.(core.Granter); ok {
		return g.SetGrants(ctx, id, grants)
	}
	return core.SessionInfo{}, errors.New("changing a conversation's tools isn't available here yet")
}

// GrantStatus says which grants work here; none until a model is set up.
func (h *hotCore) GrantStatus(ctx context.Context) []tools.GrantInfo {
	if a, ok := h.cur().(interface {
		GrantStatus(context.Context) []tools.GrantInfo
	}); ok {
		return a.GrantStatus(ctx)
	}
	var out []tools.GrantInfo
	for _, g := range tools.GrantNames {
		out = append(out, tools.GrantInfo{Name: g, Label: tools.GrantLabels[g], Reason: "not available until a model is set up here"})
	}
	return out
}

var _ remote.SolViewer = (*hotCore)(nil)

// SolView is the owner's Sol as the selected runner sees it, read now.
func (h *hotCore) SolView(ctx context.Context) (sollink.Env, error) {
	h.mu.RLock()
	c, on := h.c, h.remoteOn
	h.mu.RUnlock()
	if on != "" {
		if v, ok := c.(remote.SolViewer); ok {
			return v.SolView(ctx)
		}
		return sollink.Env{}, errors.New("the selected runner cannot be reached")
	}
	return remote.LookAtSol(ctx, h.sol)
}

var _ core.Archiver = (*hotCore)(nil)

// Archive forwards to the current core, local or remote.
func (h *hotCore) Archive(ctx context.Context, id core.SessionID, archived bool) error {
	if ar, ok := h.cur().(core.Archiver); ok {
		return ar.Archive(ctx, id, archived)
	}
	return errors.New("archiving isn't available until a model is set up")
}

// Resume goes on with paused work. A core that lacks the control, like an older paired runner,
// continues on any message.
func (h *hotCore) Resume(ctx context.Context, id core.SessionID) error {
	if r, ok := h.cur().(core.Resumer); ok {
		return r.Resume(ctx, id)
	}
	return h.Prompt(ctx, id, "Continue.")
}

// Typing into a command and reading a whole output go to the core that holds the chat.
var (
	_ core.ProcessTyper = (*hotCore)(nil)
	_ core.ToolLogger   = (*hotCore)(nil)
)

func (h *hotCore) TypeProcess(ctx context.Context, id core.SessionID, process, input string) error {
	if c, ok := h.cur().(core.ProcessTyper); ok {
		return c.TypeProcess(ctx, id, process, input)
	}
	return core.ErrNoControl
}

func (h *hotCore) ToolLog(ctx context.Context, id core.SessionID, call string, after int64, maxBytes int) (core.LogChunk, error) {
	if c, ok := h.cur().(core.ToolLogger); ok {
		return c.ToolLog(ctx, id, call, after, maxBytes)
	}
	return core.LogChunk{}, core.ErrNoControl
}

var _ core.OfferController = (*hotCore)(nil)

// AcceptOffer and DeclineOffer forward to the core that holds the chat, local or remote.
func (h *hotCore) AcceptOffer(ctx context.Context, id core.SessionID, offer string) (core.OfferInfo, error) {
	if c, ok := h.cur().(core.OfferController); ok {
		return c.AcceptOffer(ctx, id, offer)
	}
	return core.OfferInfo{}, core.ErrNoOffer
}

func (h *hotCore) DeclineOffer(ctx context.Context, id core.SessionID, offer string) (core.OfferInfo, error) {
	if c, ok := h.cur().(core.OfferController); ok {
		return c.DeclineOffer(ctx, id, offer)
	}
	return core.OfferInfo{}, core.ErrNoOffer
}

func (h *hotCore) Delete(ctx context.Context, id core.SessionID) error {
	h.mu.RLock()
	c, remoteOn, lib := h.c, h.remoteOn, h.lib
	h.mu.RUnlock()
	if err := c.Delete(ctx, id); err != nil {
		return err
	}
	if remoteOn == "" {
		var out *chatlib.Lib
		var err error
		if lib != nil {
			out = lib.lib
		} else if root := h.chatsRoot(); root != "" {
			out, err = chatlib.Open(root, "reader")
		}
		if err == nil && out != nil {
			err = out.RecordSessionDelete(chatlib.ChatID(id))
		}
		if err != nil {
			return fmt.Errorf("runner deleted the chat but could not sync library removal: %w", err)
		}
	}
	// The session's artifacts go with it, on the device that holds both: here, or (through
	// the other device's own Delete) there.
	if remoteOn == "" && h.arts != nil {
		if err := h.arts.DeleteSession(string(id)); err != nil {
			log.Printf("artifacts of a deleted session not removed: %v", err)
		}
	}
	return nil
}
func (h *hotCore) Wait(ctx context.Context, id core.SessionID) (string, error) {
	return h.cur().Wait(ctx, id)
}

// Artifacts is this node's artifact store (nil if it could not be opened).
func (h *hotCore) Artifacts() *artifact.Store { return h.arts }

var _ artifact.Source = (*hotCore)(nil)

// artSource is where artifacts are: the other device's when tasks run there (the artifacts
// are made where the session runs), else this device's store.
func (h *hotCore) artSource() (artifact.Source, error) {
	h.mu.RLock()
	c, remoteOn := h.c, h.remoteOn
	h.mu.RUnlock()
	if remoteOn != "" {
		if src, ok := c.(artifact.Source); ok {
			return src, nil
		}
		return nil, errors.New("artifacts on " + remoteOn + " can't be reached from here")
	}
	if h.arts == nil {
		return nil, errors.New("artifacts are not available on this device")
	}
	return artifact.Local{Store: h.arts}, nil
}

func (h *hotCore) ArtifactList(ctx context.Context, session string) ([]artifact.Meta, error) {
	src, err := h.artSource()
	if err != nil {
		return nil, err
	}
	return src.ArtifactList(ctx, session)
}
func (h *hotCore) ArtifactContent(ctx context.Context, id string, rev int) (artifact.Meta, []byte, error) {
	src, err := h.artSource()
	if err != nil {
		return artifact.Meta{}, nil, err
	}
	return src.ArtifactContent(ctx, id, rev)
}
func (h *hotCore) ArtifactCreate(ctx context.Context, n artifact.New) (artifact.Meta, error) {
	src, err := h.artSource()
	if err != nil {
		return artifact.Meta{}, err
	}
	return src.ArtifactCreate(ctx, n)
}
func (h *hotCore) ArtifactSave(ctx context.Context, id string, content []byte, parent int, note string) (artifact.Meta, error) {
	src, err := h.artSource()
	if err != nil {
		return artifact.Meta{}, err
	}
	return src.ArtifactSave(ctx, id, content, parent, note)
}
func (h *hotCore) ArtifactRestore(ctx context.Context, id string, rev int) (artifact.Meta, error) {
	src, err := h.artSource()
	if err != nil {
		return artifact.Meta{}, err
	}
	return src.ArtifactRestore(ctx, id, rev)
}
func (h *hotCore) ArtifactDuplicate(ctx context.Context, id string, rev int) (artifact.Meta, error) {
	src, err := h.artSource()
	if err != nil {
		return artifact.Meta{}, err
	}
	return src.ArtifactDuplicate(ctx, id, rev)
}

var _ core.Workspaces = (*hotCore)(nil)

// Workspace forwards to the current core, local or remote.
func (h *hotCore) Workspace(ctx context.Context, id core.SessionID) (workspace.Status, error) {
	if w, ok := h.cur().(core.Workspaces); ok {
		return w.Workspace(ctx, id)
	}
	return workspace.Status{Files: []workspace.File{}, Note: "Set up a model to work in a folder."}, nil
}

// WorkspaceDiff forwards to the current core, local or remote.
func (h *hotCore) WorkspaceDiff(ctx context.Context, id core.SessionID, path string) (workspace.FileDiff, error) {
	if w, ok := h.cur().(core.Workspaces); ok {
		return w.WorkspaceDiff(ctx, id, path)
	}
	return workspace.FileDiff{}, workspace.ErrNotChanged
}

var _ core.ProcessKeeper = (*hotCore)(nil)

var errNoProcesses = errors.New("this agent can't show running commands")

func (h *hotCore) processes() (core.ProcessKeeper, error) {
	if p, ok := h.cur().(core.ProcessKeeper); ok {
		return p, nil
	}
	return nil, errNoProcesses
}

// Processes, ProcessLog and StopProcess forward to the current core, local or remote.
func (h *hotCore) Processes(ctx context.Context, id core.SessionID) ([]core.ProcessInfo, error) {
	p, err := h.processes()
	if err != nil {
		return nil, err
	}
	return p.Processes(ctx, id)
}
func (h *hotCore) ProcessLog(ctx context.Context, id core.SessionID, q core.ProcessQuery) (core.ProcessLog, error) {
	p, err := h.processes()
	if err != nil {
		return core.ProcessLog{}, err
	}
	return p.ProcessLog(ctx, id, q)
}
func (h *hotCore) StopProcess(ctx context.Context, id core.SessionID, process string) (core.ProcessInfo, error) {
	p, err := h.processes()
	if err != nil {
		return core.ProcessInfo{}, err
	}
	return p.StopProcess(ctx, id, process)
}

// Learning: memory and skills of the real agent (nil-safe until a model is set up).

func (h *hotCore) learner() *cli.BuiltCore {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.built
}

func (h *hotCore) SharedIndex(ctx context.Context, c sol.Caller) (learn.Index, error) {
	if h.sol == nil {
		return learn.Index{}, errNoModel
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil || !h.AllowModel(ctx, c, me.Device.ID) {
		return learn.Index{}, errNoModel
	}
	if b := h.learner(); b != nil {
		return b.Learner.Index(), nil
	}
	return learn.Index{}, errNoModel
}
func (h *hotCore) List() ([]learn.Skill, []learn.Memory) {
	if c, ok := h.cur().(*remote.Client); ok {
		idx, err := c.Index(context.Background())
		if err != nil {
			return nil, nil
		}
		var skills []learn.Skill
		for _, s := range idx.Skills {
			skills = append(skills, learn.Skill{Name: s.Name, State: "active", Description: s.Description})
		}
		return skills, idx.Memories
	}

	if b := h.learner(); b != nil {
		return b.Learner.List()
	}
	return nil, nil
}

func (h *hotCore) Act(name, action string, revision ...string) error {
	if b := h.learner(); b != nil {
		return b.Learner.Act(name, action, revision...)
	}
	return errNoModel
}

func (h *hotCore) Forget(name string) error {
	if b := h.learner(); b != nil {
		return b.Learner.Forget(name)
	}
	return errNoModel
}

// EditSkill, ImportSkill and ChangeFact are the owner's own edits in Memory & skills. They
// need the runner that keeps the brain.
func (h *hotCore) EditSkill(ctx context.Context, e learn.SkillEdit) error {
	b := h.learner()
	if b == nil {
		return errNoModel
	}
	_, err := b.Learner.EditSkill(ctx, e)
	return err
}

func (h *hotCore) ImportSkill(ctx context.Context, path string) (learn.Skill, error) {
	if b := h.learner(); b != nil {
		return b.Learner.Import(ctx, path)
	}
	return learn.Skill{}, errNoModel
}

func (h *hotCore) ChangeFact(ctx context.Context, op string, n learn.Note) (learn.Receipt, error) {
	b := h.learner()
	if b == nil {
		return learn.Receipt{}, errNoModel
	}
	switch op {
	case "remember", "correct":
		if (op == "correct") != (n.Old != "") {
			return learn.Receipt{}, errors.New("name the fact to correct")
		}
		return b.Learner.Remember(ctx, n)
	case "forget":
		return b.Learner.ForgetFact(ctx, n.Subject, n.Old)
	case "done":
		return b.Learner.CloseFact(ctx, n.Old)
	}
	return learn.Receipt{}, errors.New("unknown change")
}

func (h *hotCore) Draft(ctx context.Context, id core.SessionID) (string, error) {
	h.mu.RLock()
	b, local := h.built, h.remoteOn == ""
	h.mu.RUnlock()
	if !local {
		return "", errors.New("open this chat on its execution runner to test and review the recipe")
	}
	if b == nil {
		return "", errNoModel
	}
	return b.Agent.DraftWorkflow(ctx, id)
}

var errNoModel = errors.New("set up a model first")

func (h *hotCore) brainDir() string {
	p, err := config.ResolvePaths(h.paths)
	if err != nil {
		return ""
	}
	return p.AgentDir
}

// devices lists the person's other devices, for "Run tasks on".
func (h *hotCore) devices() []map[string]any {
	if h.sol == nil {
		return nil
	}
	var out []map[string]any
	for _, r := range h.runners(context.Background()) {
		out = append(out, map[string]any{"id": r.ID, "name": r.Name, "online": r.Online, "anchor": r.Anchor, "state": r.State,
			"configure_plan": slices.Contains(r.Info.Caps, remote.PlanCapability), "configure_model": slices.Contains(r.Info.Caps, remote.ModelCapability), "model_configured": r.Info.ModelConfigured, "sandbox": r.Info.Sandbox, "version": r.Info.Version})
	}
	return out
}

func (h *hotCore) Coding(ctx context.Context, q coding.Request) (coding.View, error) {
	if q.Host == "local" && h.coding != nil {
		return h.coding.Coding(ctx, q)
	}
	if q.Host == "" || q.Host == "local" || h.sol == nil {
		return coding.View{}, errors.New("select a connected host")
	}
	me, err := h.sol.API().WhoAmI(ctx)
	if err != nil {
		return coding.View{}, err
	}
	devices, err := h.sol.Devices(ctx)
	if err != nil {
		return coding.View{}, err
	}
	for _, d := range devices {
		if d.ID == q.Host && d.ID != me.Device.ID {
			if !d.Online {
				return coding.View{}, errors.New("selected host is offline")
			}
			c := remote.NewClient(remote.Dialer(h.sol.API(), me.Person.ID, d.ID), d.Name)
			return c.Coding(ctx, q)
		}
	}
	return coding.View{}, errors.New("unknown paired host")
}

func (h *hotCore) VoiceName() string { return cli.LoadSettings(h.paths).AgentName }

// VoiceSelection belongs to the client. Browser and native phone calls
// use the same local preference, even when synthesis is on a paired host.
func (h *hotCore) VoiceSelection() phonon.Selection {
	p, err := config.ResolvePaths(h.paths)
	if err != nil {
		return phonon.Default()
	}
	return phonon.Load(p.ConfigDir)
}

// Pin browser capture to the exact client seen at call start. Switching
// runners during a partial or the one retry must never reroute the audio.
func (h *hotCore) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	h.mu.Lock()
	c, on := h.c, h.remoteOn
	client, _ := c.(*remote.Client)
	if h.voiceBinding == "" || h.voiceClient != client {
		h.voiceClient, h.voiceBinding = client, rand.Text()
	}
	binding := h.voiceBinding
	h.mu.Unlock()
	if q.Binding != "" && q.Binding != binding {
		return voice.Result{}, voice.ErrRunnerChanged
	}
	engine := voice.Local
	if svc, ok := c.(voice.Service); ok {
		engine = svc.Voice
	} else if on != "" {
		return voice.Result{Error: "The selected execution device is unavailable."}, nil
	}
	changed := func() bool {
		h.mu.RLock()
		defer h.mu.RUnlock()
		now, _ := h.c.(*remote.Client)
		return now != client || h.remoteOn != on || h.voiceBinding != binding
	}
	save := q.Op == "select"
	if save {
		if q.Binding == "" || !q.Selection.Known() {
			return voice.Result{}, phonon.ErrSelection
		}
		q.Op, q.Fallback = "validate", false
	}
	if q.Op == "speak" {
		if q.Selection == (phonon.Selection{}) {
			q.Selection, q.Fallback = h.VoiceSelection(), true
		}
		if send := q.PCM; send != nil {
			q.PCM = func(b []byte) error {
				if changed() {
					return voice.ErrRunnerChanged
				}
				return send(b)
			}
		}
	}
	out, err := engine(ctx, q)
	if changed() {
		return voice.Result{}, voice.ErrRunnerChanged
	}
	if err != nil || out.Error != "" {
		return out, err
	}
	if q.Op == "status" {
		out.Binding = binding
		if out.Ready {
			out.Selection, err = phonon.Selected(out.Packs, h.VoiceSelection())
		}
	}
	if save {
		if !out.Ready || out.Playback != voice.Playback || out.Selection != q.Selection {
			return voice.Result{}, phonon.ErrSelection
		}
		if err := ctx.Err(); err != nil {
			return voice.Result{}, err
		}
		p, err := config.ResolvePaths(h.paths)
		if err != nil {
			return voice.Result{}, err
		}
		// A runner change must not commit a preview intended for another host.
		h.mu.RLock()
		defer h.mu.RUnlock()
		now, _ := h.c.(*remote.Client)
		if now != client || h.remoteOn != on || h.voiceBinding != binding {
			return voice.Result{}, voice.ErrRunnerChanged
		}
		if err := phonon.Save(p.ConfigDir, q.Selection); err != nil {
			return voice.Result{}, err
		}
		out.Selection, out.Binding, out.Ready = q.Selection, binding, true
	}
	return out, err
}

// PhoneRunner pins the exact client, including its dial target. Never use the
// mutable hotCore as the speech or chat destination of a background call.
func (h *hotCore) PhoneRunner(ctx context.Context, host string) (core.Core, func() bool) {
	h.mu.RLock()
	client, ok := h.c.(*remote.Client)
	bound := h.phoneHost
	h.mu.RUnlock()
	if !ok || bound == "" || bound != host {
		return nil, nil
	}
	info, err := client.Hello(ctx)
	if remote.State(info, err) != remote.StateReady || !info.ModelConfigured {
		return nil, nil
	}
	return client, func() bool {
		h.mu.RLock()
		defer h.mu.RUnlock()
		return h.c == client && h.phoneHost == host
	}
}

func (h *hotCore) ChatControl(ctx context.Context, id core.SessionID, op, name string) (core.ChatResult, error) {
	c, ok := h.cur().(core.ChatController)
	if !ok {
		return core.ChatResult{}, errors.New("chat controls unavailable on the selected runner")
	}
	return c.ChatControl(ctx, id, op, name)
}

func (h *hotCore) LocalPictures() bool { _, ok := h.cur().(*core.Agent); return ok }
