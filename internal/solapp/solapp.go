// Package solapp is Raygent as a Sol app: the HTTP handler Sol forwards to (SOL_APP_LISTEN),
// serving the web UI, the app's actions and the live event streams the UI follows.
//
// Invariants:
//   - everything requires a Sol-Self caller (my own devices and my own agents); a peer, who
//     reaches Raygent through Sol's proxy without Sol-Self, gets 403 on every path, UI included;
//   - the UI and the actions use only core.Core; this package knows nothing of models, rules
//     or the sandbox beyond the status it is handed;
//   - write actions are gated by Sol itself through app.json's "approval" field, so an agent's
//     raygent.ask waits in the person's inbox before it reaches this code;
//   - nothing from a session (prompts, tool output) is written to a log line.
package solapp

import (
	"context"
	"errors"
	"github.com/apv022/raygent/internal/chatgpt"
	"github.com/apv022/raygent/internal/remote"
	"io/fs"
	"net/http"
	"strings"
	"sync"

	"github.com/apv022/raygent"
	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/drive"
	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/version"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/js"
	"github.com/apv022/sol/ui/kit"
)

// Status is what raygent.status reports besides the node name: the facts of this node that the
// core does not own.
type Status struct {
	CoderShell string // Empty for an unknown or older runner.
	Remote     bool   // A remote runner owns provider setup.
	// ModelConfigured is whether the main model has an endpoint and a key.
	ModelConfigured bool
	// Model is the main model's name, when configured.
	Model string
	// Sandbox is the sandbox runner's status; the zero value reads as "not available".
	Sandbox sandbox.Status
	// Note is shown to the person as a banner, for example "demo core, not the real agent".
	Note string
	// Runner is where tasks run: chosen by whom, reachable or not, and why not.
	Runner Runner
}

// Runner is the place this app's tasks run, spelled out so the UI never has to guess.
type Runner struct {
	// ID is the device's Sol id, "" for this device without Sol.
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	// Local: tasks run on the device that serves this page.
	Local bool `json:"local"`
	// Choice is "owner" (picked in Settings, never replaced), "automatic" (the Anchor or the only
	// ready device, which may change) or "none" (nothing to run on).
	Choice string `json:"choice"`
	// State is ready, offline, no_app, not_running, denied, old or setup (no model there).
	State string `json:"state"`
	// Reason says in a sentence why it cannot run tasks now. Nothing runs elsewhere instead.
	Reason string `json:"reason,omitempty"`
	// Changed says that an automatic choice moved, and from where.
	Changed string `json:"changed,omitempty"`
}

// SettingsChange is one save from the settings panel; nil fields are left alone.
type SettingsChange struct {
	Notify       *bool   `json:"notify"`
	NotifyDevice *string `json:"notify_device"`
	Shell        *bool   `json:"shell"`
	Auto         *bool   `json:"auto"`
	AgentMD      *string `json:"agent_md"`
	WorkDir      *string `json:"workdir"`
	AgentName    *string `json:"agent_name"`
	AgentIcon    *string `json:"agent_icon"`
	// Offers, OffersPerDay and SkillsFromWork are cli.Settings of the same name.
	Offers         *bool   `json:"offers"`
	OffersPerDay   *int    `json:"offers_per_day"`
	SkillsFromWork *string `json:"skills_from_work"`
	Host           *struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"host"`
	RuleFile *struct {
		Name string `json:"name"`
		Text string `json:"text"`
	} `json:"rule_file"`
}

// SettingsPanel is everything the command line can set, for the UI's settings panel.
type SettingsPanel interface {
	Settings(ctx context.Context) (map[string]any, error)
	SaveSettings(ctx context.Context, c SettingsChange) error
	// Models lists the main endpoint's models; SetModel switches the main model at once.
	Models(ctx context.Context) (current string, models []string, err error)
	SetModel(ctx context.Context, name string) error
	// Explain answers `raygent rules explain <line>`.
	Explain(ctx context.Context, line string) (string, error)
}

// ChatGPTPanel is the optional "Sign in with ChatGPT" part of Settings (a SettingsPanel that
// implements it shows the section). API-key setup stays separate; nothing falls back to a key.
type ChatGPTPanel interface {
	ChatGPTStatus(ctx context.Context) (ChatGPTState, error)
	// ChatGPTLogin starts a browser sign-in and returns the address to open.
	ChatGPTLogin(ctx context.Context) (string, error)
	// ChatGPTWait returns when the sign-in in progress ends (or ctx does).
	ChatGPTWait(ctx context.Context) (ChatGPTState, error)
	ChatGPTLogout(ctx context.Context) error
	// ChatGPTUse makes role (main or cheap) use the plan with model.
	ChatGPTUse(ctx context.Context, role, model string) error
}

// ChatGPTState is the sign-in as Settings shows it. It never holds a token.
type ChatGPTState struct {
	chatgpt.Status
	Roles      []string `json:"roles"`             // the roles that use the plan
	Pending    bool     `json:"pending,omitempty"` // a browser sign-in is waiting
	URL        string   `json:"url,omitempty"`     // its address, while pending
	LoginError string   `json:"login_error,omitempty"`
}

// Learning is what the UI does with memory and skills.
type Learning interface {
	List() ([]learn.Skill, []learn.Memory)
	Act(name, action string, revision ...string) error
	Forget(name string) error
	// Draft makes a skill from a session now; it returns the skill's name.
	Draft(ctx context.Context, session core.SessionID) (string, error)
}

// Config is how an App is set up.
type Config struct {
	// Core is the agent. Required.
	Core core.Core
	// Status reports sandbox and model facts; nil means all unknown (not configured).
	Status func(ctx context.Context) Status
	// Setup saves a new main model and restarts the agent on it; nil means the UI cannot set
	// the model (raygent.setup answers not_implemented).
	Setup func(ctx context.Context, s Setup) error
	// Remote serves this agent to the person's other devices (remote.Path); nil serves nothing.
	Remote http.Handler
	// Settings backs the settings panel; nil hides it.
	Settings SettingsPanel
	// Learning is the agent's memory and skills; nil hides them.
	Learning Learning
	// Artifacts is where the UI's artifacts are: this node's store (artifact.Local), or the
	// app's core, which reaches the desktop's when tasks run there. nil answers not_implemented.
	Artifacts artifact.Source
	// Drive saves an artifact into the owner's Sol Drive through the Files app's actions
	// (sollink.Link); nil answers not_implemented.
	Drive drive.Actions
	// Library reads the shared chat library (SolDrive/Raygent/Chats), whichever runner is
	// selected; nil answers not_implemented. Reading never runs, resumes or authorizes anything.
	Library Library
	// Logf receives diagnostics; nil discards them. Never given session content.
	Logf func(format string, args ...any)
}

// App is one running Raygent Sol app.
type App struct {
	api      sol.API // nil in tests that do not need Sol
	cfg      Config
	manifest *sol.Manifest
	handler  http.Handler

	me, dev string // this device's person and device ids, for external mode

	desktop     *desktopShare // desktop.go: portal capture for the desktop assistant page
	desktopOnce sync.Once
}

// New creates the app. api is the Sol app API (nil only in tests that never touch it).
func New(api sol.API, cfg Config) *App {
	if cfg.Core == nil {
		panic("solapp: Config.Core is required")
	}
	m, err := sol.ParseManifest(raygent.ManifestJSON)
	if err != nil {
		panic("solapp: bad embedded app.json: " + err.Error())
	}
	a := &App{api: api, cfg: cfg, manifest: m}
	a.handler = a.buildHandler()
	return a
}

// Handler serves the UI, the action endpoints and the event streams.
func (a *App) Handler() http.Handler { return a.handler }

// Start learns this device's identity from Sol (needed by external mode). It is a no-op
// without an API.
func (a *App) Start(ctx context.Context) error {
	if a.api == nil {
		return nil
	}
	who, err := a.api.WhoAmI(ctx)
	if err != nil {
		return err
	}
	a.me, a.dev = who.Person.ID, who.Device.ID
	return nil
}

// Run starts the app and serves on SOL_APP_LISTEN until ctx ends.
func (a *App) Run(ctx context.Context) error {
	if err := a.Start(ctx); err != nil {
		return err
	}
	err := sol.Serve(ctx, a.api, a.handler)
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (a *App) logf(format string, args ...any) {
	if a.cfg.Logf != nil {
		a.cfg.Logf(format, args...)
	}
}

func (a *App) buildHandler() http.Handler {
	mux := http.NewServeMux()
	act := sol.NewActions(a.manifest)
	a.registerActions(act)
	if miss := act.Missing(); len(miss) > 0 {
		panic("solapp: actions without a handler: " + strings.Join(miss, ", "))
	}
	mux.Handle("POST /_sol/actions/", act)
	mux.HandleFunc("GET /api/coding", a.streamCoding)
	mux.HandleFunc("POST /api/runner-model", a.runnerModel)
	mux.HandleFunc("POST /api/runner-plan", a.runnerModel)
	mux.HandleFunc("POST /api/daily-planning", a.daily)
	mux.HandleFunc("POST /api/schedules", a.schedules)
	mux.HandleFunc("POST /api/process-input", a.processInput)
	mux.HandleFunc("POST /api/tool-log", a.toolLog)
	mux.HandleFunc("POST /api/resume", a.resume)
	mux.HandleFunc("POST /api/automations", a.automations)
	mux.HandleFunc("POST /api/runner-kokoro", a.runnerKokoro)
	mux.HandleFunc("POST /api/memory-correction", a.correctMemory)
	mux.HandleFunc("POST /api/drive-selection", a.browseSelection)
	mux.HandleFunc("GET /api/access", a.access)
	mux.HandleFunc("POST /api/access", a.access)
	mux.HandleFunc("POST /api/project-folder", a.projectFolder)
	mux.HandleFunc("POST /api/chat-coder", a.chatCoder)
	mux.HandleFunc("GET /api/voice/status", a.handleVoice)
	mux.HandleFunc("POST /api/voice/transcribe", a.handleVoice)
	mux.HandleFunc("POST /api/voice/speak", a.handleVoice)
	mux.HandleFunc("GET /api/sessions/stream", a.streamSessions)
	mux.HandleFunc("GET /api/sessions/{id}/events", a.streamEvents)
	mux.HandleFunc("GET /api/artifacts/{id}/{rev}/view", a.viewArtifact)
	mux.HandleFunc("GET /api/desktop/status", a.desktopStatus)
	mux.HandleFunc("POST /api/desktop/share", a.desktopCapture)
	mux.Handle("GET /kit/", http.StripPrefix("/kit/", http.FileServerFS(kit.FS)))
	mux.HandleFunc("GET /sol.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		b, _ := js.FS.ReadFile("sol.js")
		_, _ = w.Write(b)
	})
	var ui fs.FS = raygent.UI()
	mux.Handle("GET /", http.FileServerFS(ui))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Sol sets Sol-Self itself; a request without it is a peer or something that bypassed
		// Sol. Nothing here is for them, not even the static files.
		if r.Header.Get("Sol-Self") != "1" {
			sol.WriteError(w, sol.Errorf("forbidden", "only your own devices and agents can use Raygent"))
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		// Added, not set: external mode's stricter policy stays in force too.
		w.Header().Add("Content-Security-Policy", appCSP)
		// Sessions carry prompts and tool output: never let anything cache them.
		if strings.HasPrefix(r.URL.Path, "/_sol/actions/") || strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		// Route upgraded streams after the self check, outside the GET-only UI mux.
		if r.URL.Path == "/_raygent/remote" && a.cfg.Remote != nil {
			a.cfg.Remote.ServeHTTP(w, r)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

// apiError turns an error from the core into a Sol API error. The core has no error
// vocabulary of its own yet, so an unknown session is recognised by its message.
func apiError(err error) error {
	switch remote.Kind(err) { // the full sentence: which device, and why nothing ran here
	case remote.KindDenied:
		return sol.Errorf("forbidden", err.Error())
	case remote.KindUnavailable:
		return sol.Errorf("unavailable", err.Error())
	}
	var se *sol.Error
	if errors.As(err, &se) {
		return se
	}
	if errors.Is(err, fs.ErrNotExist) || strings.Contains(strings.ToLower(err.Error()), "not found") || strings.Contains(strings.ToLower(err.Error()), "no such session") {
		return sol.Errorf("not_found", err.Error())
	}
	return sol.Errorf("internal", err.Error())
}

// versionString is the build version, for raygent.status.
func versionString() string { return version.Version }
