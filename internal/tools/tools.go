// Package tools implements the tools Raygent offers the model (spec section 4), with their JSON
// Schemas. docs/SHELL.md describes shell, process and the file tools.
//
// A tool call goes through two steps, so the rules engine always sees a call
// before anything happens:
//
//  1. Prepare parses the model's arguments and returns a Prepared call: the
//     structured rules.Call the engine decides on (paths already resolved) and a
//     Run function bound to exactly those resolved values.
//  2. The core decides, and only then calls Run.
//
// Invariants:
//   - Run acts on the values the rules engine saw, never on the raw arguments
//     again (a path is resolved once, in Prepare).
//   - Tools never read or send secrets. fetch adds no credentials, sol and
//     shell get no secret environment from this package.
//   - Tool descriptions are short: they sit in every prompt.
package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/mcp"
	"github.com/apv022/raygent/internal/preview"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/sandbox"
)

// Result is the outcome of running a tool, before the core caps and redacts it.
type Result struct {
	Output  string
	IsError bool
	// Taints is set when the result taints the session whatever the rules say,
	// such as the answer of a tainted child session.
	Taints bool
	// TaintReason says why, for the session's taint event.
	TaintReason string
}

// errorf builds an error Result for the model.
func errorf(format string, a ...any) Result {
	return Result{Output: fmt.Sprintf(format, a...), IsError: true}
}

// Prepared is a parsed call: what the rules decide on, and how to run it.
type Prepared struct {
	// PublicLookup qualifies an external web GET for Chat's read policy only.
	PublicLookup bool
	// Also are further calls the rules decide on, for a tool that touches several files. The
	// strictest answer holds for all.
	Also []rules.Call
	// Folder marks a call that acts through the workbox or project folder.
	Folder bool
	// Env is what the session's shell exports, for judging a command that uses it.
	Env map[string]string
	// Refuse, when set, is why this call cannot work where the session is. The owner is not asked
	// about it, because no answer of theirs would make it work.
	Refuse string
	// ConfirmOnce requires explicit one-time approval even with full access.
	ConfirmOnce string
	// Rule is the call as the rules engine sees it.
	Rule rules.Call
	// Run performs the call. It must honour ctx cancellation.
	Run func(ctx context.Context) Result
	// NoRule, when set, says why this call needs no rules decision: it reads or writes only
	// Raygent's own memory of procedures (the skills grant), which grants nothing.
	NoRule string
	// Effect is what the call can do, for the Chat access levels. Zero is EffectChange: a tool
	// that does not say is never treated as a read.
	Effect Effect
}

// Tool is one tool offered to the model.
type Tool interface {
	// Def is the tool's name, description and JSON Schema for the model.
	Def() llm.Tool
	// Prepare parses args (JSON text from the model) for session s.
	Prepare(s *Session, args string) (*Prepared, error)
}

// Session is the per-session state tools see. It is safe for concurrent use,
// because parallel tool calls of one session share it.
type Session struct {
	// LocalNow is the trusted clock for planner calls in the current conversation.
	LocalNow func() time.Time
	// CanRecall filters memory search hits through the session's file rules.
	CanRecall   func(path string) bool
	RecallChats func(context.Context, string) []ChatMatch
	// OwnerWords are the messages the owner wrote in this conversation, without attached
	// files: what a fact about them is checked against.
	OwnerWords func() []string
	// ID is the session's id, used to label sandbox connections and delegations.
	ID string
	// Tainted reports the session's current taint, for delegate.
	Tainted func() bool

	// CanRead says whether the session's rules allow reading a path, for the files a search
	// finds. nil allows every path.
	CanRead func(path string) bool
	// ReadsOnly says whether a change would need the owner's yes right now. Commands that count
	// as reads then run without the right to write. nil means yes.
	ReadsOnly func() bool
	// OnHost says whether the session's commands and files are the device's own right now; nil
	// means never. Folder is where it starts there, "" for the owner's home.
	OnHost func() bool
	Folder string
	// StateFile keeps the shell's folder and exported variables across restarts; "" does not.
	StateFile string
	// Secret reports a value that must not be written to StateFile.
	Secret func(string) bool

	mu          sync.Mutex
	shells      [2]shellCarry // in the box, and on the host: a folder of one means nothing in the other
	lastProject string
	tested      fixture
	untrusted   atomic.Bool // a call of this session brings in untrusted content
}

// shellState is what the shell of a session carries from one call to the next.
type shellState struct {
	Dir   string            `json:"dir,omitempty"`
	Env   map[string]string `json:"env,omitempty"`
	Unset []string          `json:"unset,omitempty"`
}

type shellCarry struct {
	file   string // "" is not kept across restarts
	dir    string
	env    map[string]string
	unset  map[string]bool
	loaded bool
}

// shell locks the session and returns what its shell carries where it works now.
func (s *Session) shell() *shellCarry {
	host := s.OnHost != nil && s.OnHost() // before the lock: it asks the engine
	s.mu.Lock()
	c := &s.shells[0]
	if host {
		c = &s.shells[1]
	}
	if c.loaded {
		return c
	}
	c.loaded = true
	c.env, c.unset = map[string]string{}, map[string]bool{}
	if c.file = s.StateFile; c.file != "" && host {
		c.file = strings.TrimSuffix(c.file, ".json") + "-host.json"
	}
	var st shellState
	if b, err := os.ReadFile(c.file); c.file == "" || err != nil || json.Unmarshal(b, &st) != nil {
		return c
	}
	c.dir = st.Dir
	for k, v := range st.Env {
		c.env[k] = v
	}
	for _, k := range st.Unset {
		c.unset[k] = true
	}
	return c
}

func (s *Session) saveShellLocked(c *shellCarry) {
	if c.file == "" {
		return
	}
	st := shellState{Dir: c.dir, Env: map[string]string{}, Unset: sortedKeys(c.unset)}
	for k, v := range c.env {
		if s.Secret == nil || !s.Secret(k+"="+v) {
			st.Env[k] = v
		}
	}
	if b, err := json.Marshal(st); err == nil && os.WriteFile(c.file+".tmp", b, 0o600) == nil {
		_ = os.Rename(c.file+".tmp", c.file)
	}
}

// exported returns the variables the next command gets, and those it does not get any more.
func (s *Session) exported() (map[string]string, []string) {
	if s == nil {
		return nil, nil
	}
	c := s.shell()
	defer s.mu.Unlock()
	return maps.Clone(c.env), sortedKeys(c.unset)
}

// left records what a command left behind for the next one. sameDir keeps the folder: the call
// had one of its own.
func (s *Session) left(st proc.State, sameDir bool) {
	c := s.shell()
	defer s.mu.Unlock()
	if (sameDir || st.Dir == "" || st.Dir == c.dir) && len(st.Env) == 0 && len(st.Unset) == 0 {
		return
	}
	if st.Dir != "" && !sameDir {
		c.dir = st.Dir
	}
	for k, v := range st.Env {
		c.env[k] = v
		delete(c.unset, k)
	}
	for _, k := range st.Unset {
		delete(c.env, k)
		c.unset[k] = true
	}
	s.saveShellLocked(c)
}

func (s *Session) guarded() bool { return s.ReadsOnly == nil || s.ReadsOnly() }

// ShellDir returns the shell working directory remembered for the session, "" for the start.
func (s *Session) ShellDir() string {
	if s == nil {
		return ""
	}
	c := s.shell()
	defer s.mu.Unlock()
	return c.dir
}

// SetShellDir records the shell working directory for the next call.
func (s *Session) SetShellDir(d string) {
	c := s.shell()
	defer s.mu.Unlock()
	c.dir = d
	s.saveShellLocked(c)
}

func (s *Session) tainted() bool { return s != nil && s.Tainted != nil && s.Tainted() }

// DelegateRequest asks another node to run a child session.
type DelegateRequest struct {
	Parent  string // the delegating session
	Node    string // target node
	Prompt  string
	Tainted bool // the parent is tainted, so the child starts tainted
}

// DelegateResult is a child session's outcome.
type DelegateResult struct {
	Answer  string
	Tainted bool // the child became tainted, so its answer taints the parent
}

// DelegateFunc starts a child session on another node and waits for its answer.
// It must fail at once when the node is unreachable (spec section 3).
type DelegateFunc func(ctx context.Context, r DelegateRequest) (DelegateResult, error)

// Config configures the tool set of a node.
type Config struct {
	WorkboxOnly bool // No host filesystem tools or raw host CLI for container Coder.
	// AgentDir is the resolved agent directory. Relative file paths are taken
	// relative to AgentDir/workspace.
	AgentDir string
	// StateDir holds node-local state (sessions, workspace); empty means AgentDir.
	StateDir string
	// SecretsPath is the secrets file, which read refuses (a hard floor).
	SecretsPath string

	// Procs starts and keeps the commands of every session. core.New makes it.
	Procs *proc.Manager
	// Private are folders and files of this machine no tool reads or writes, beside Raygent's own.
	Private []string

	// Sandbox is the box Coder's shell runs in; nil means no shell tool (a phone node).
	Sandbox sandbox.Runner
	// Host is this device as its ordinary user, where sessions work that the owner put on Host.
	// nil means there is none, and NoHost says why. HostDir is where their shell starts, "" for
	// the owner's home.
	Host    *sandbox.Host
	NoHost  string
	HostDir string
	// WorkDir is where the agent works: relative file paths resolve here and the shell
	// starts here. Empty means agent/workspace.
	WorkDir string
	// ShellDir is where a session's shell starts. Default WorkDir.
	ShellDir string
	// ShellUID and ShellGID, when ShellUID > 0, are the user shell commands run as. File tools
	// then act as that user inside the workspace, the part of the disk that user can change.
	ShellUID, ShellGID int
	// ShellTimeout is how long a call waits for its command. Default 2 minutes.
	ShellTimeout time.Duration

	// Now is the device clock (and, through its Location, time zone) for relative dates such as
	// "next" and "upcoming"; nil means time.Now. Tests fix it.
	Now func() time.Time

	// SolPath is the sol binary. Empty means look up "sol" in PATH at call time.
	SolPath string
	// SolTimeout caps one sol command. Default 60 seconds.
	SolTimeout time.Duration

	// Fetch configures the fetch tool.
	Fetch FetchConfig

	// Delegate starts child sessions; nil means no delegate tool.
	Delegate DelegateFunc

	// Sol is the owner's Sol. With a whole connection (SolApps) it gives sol_find and sol_do;
	// nil leaves Sol out.
	Sol SolActions

	// MCP holds the owner's configured MCP servers; nil: none.
	MCP *mcp.Manager

	// Web configures the web_search and web_read grants.
	Web WebConfig
	// Skills is where the skills grant finds and saves procedures; nil: unavailable.
	Skills SkillStore
	// Runner runs the run grant's jobs; nil: unavailable (never the host).
	Runner runner.Runner
	// Previews starts and stops local preview servers for the run grant; nil: unavailable.
	Previews *preview.Manager
}

// FetchConfig configures fetch.
type FetchConfig struct {
	// AllowHTTP permits plain http URLs. Off by default: https only.
	AllowHTTP bool
	// DenyHosts are never fetched, whatever the rules say: the model provider's
	// endpoints (a hard floor, spec section 6).
	DenyHosts []string
	// MaxBody caps the response body read. Default 1 MiB.
	MaxBody int64
	// Timeout caps one request. Default 30 seconds.
	Timeout time.Duration
	// Client overrides the HTTP client, for tests. It must not follow redirects.
	Client *http.Client
}

// Set is the tools of a node, in a fixed order so the prompt prefix is stable.
type Set struct {
	cfg    Config
	tools  []Tool
	grants map[string][]Tool
	legacy []Tool // no longer offered; sessions that were offered them keep them
}

// NewSet builds the tool set for cfg.
func NewSet(cfg Config) *Set {
	if cfg.ShellDir == "" && cfg.WorkDir != "" {
		cfg.ShellDir = cfg.WorkDir
	}
	if cfg.SolTimeout == 0 {
		cfg.SolTimeout = 60 * time.Second
	}
	s := &Set{cfg: cfg}
	here := &place{cfg: &s.cfg, start: cmp.Or(cfg.ShellDir, cfg.base()), onHost: s.cfg.hostPlace()}
	if cfg.Sandbox != nil {
		here.boxes = cfg.Sandbox
		s.tools = append(s.tools, &shellTool{here}, &processTool{here})
	}
	if cfg.Sandbox != nil || !cfg.WorkboxOnly {
		s.tools = append(s.tools, fileTools(here)...)
		s.legacy = append(s.legacy, &listTool{here})
	}
	s.tools = append(s.tools, newFetchTool(cfg.Fetch))
	if !cfg.WorkboxOnly {
		s.tools = append(s.tools, &solTool{cfg: cfg})
	}
	if cfg.Sol != nil {
		s.legacy = append(s.legacy, &solActionsTool{cfg: cfg}, &solCallTool{cfg: cfg})
	}
	if cfg.solApps() != nil {
		s.tools = append(s.tools, &solFindTool{cfg: cfg}, &solDoTool{cfg: cfg})
	}
	if cfg.Delegate != nil {
		s.tools = append(s.tools, &delegateTool{fn: cfg.Delegate})
	}
	if t := s.MCP(); t != nil {
		s.tools = append(s.tools, t)
	}
	s.grants = newGrantTools(&s.cfg)
	return s
}

// Available returns the tools to offer a session starting now. The shell, and the file tools
// where they need its box, are left out when it cannot run, so the model never tries them.
func (s *Set) Available() []Tool {
	out := make([]Tool, 0, len(s.tools))
	down := s.cfg.Host == nil && s.cfg.Sandbox != nil && !s.cfg.Sandbox.Status().Available
	for _, t := range s.tools {
		if b, ok := t.(boxed); ok && down {
			if _, shell := t.(*shellTool); shell || !b.where().host() {
				continue
			}
			if _, process := t.(*processTool); process {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

// boxed is a tool that works in a session's place.
type boxed interface{ where() *place }

func (t *shellTool) where() *place   { return t.p }
func (t *processTool) where() *place { return t.p }

// Close lets go of the running commands; they go on.
func (s *Set) Close() {
	if s.cfg.Procs != nil {
		s.cfg.Procs.Close()
	}
}

// NewSession returns fresh per-session tool state.
func (s *Set) NewSession(id string, tainted func() bool) *Session {
	return &Session{ID: id, Tainted: tainted}
}

// Defs returns the definitions of tools, for the model request.
func Defs(ts []Tool) []llm.Tool {
	out := make([]llm.Tool, len(ts))
	for i, t := range ts {
		out[i] = t.Def()
	}
	return out
}

// decode parses the model's JSON arguments into v, with an error the model can act on.
func decode(args string, v any) error {
	if args == "" {
		args = "{}"
	}
	if err := json.Unmarshal([]byte(args), v); err != nil {
		return fmt.Errorf("arguments are not valid JSON for this tool: %v", err)
	}
	return nil
}

// schema builds a JSON Schema object from properties and required names.
func schema(props map[string]any, required ...string) json.RawMessage {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	b, err := json.Marshal(s)
	if err != nil {
		panic(err) // static input; cannot fail
	}
	return b
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func boolean(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}
func integer(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}
