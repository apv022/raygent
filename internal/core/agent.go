package core

// The implementation of Core.
//
// Invariants, which the rest of the package relies on:
//   - A session's prompt prefix (system text and tool definitions) is built once,
//     when the session starts, and never changes; only compaction rewrites the
//     history after it (spec section 4).
//   - Every tool call is decided by the rules.Decider before it runs. A confirm
//     waits for an answer or for cancellation, never for a timeout.
//   - The session log entry `started` is written before a tool runs and
//     `finished` after; a denied call gets `denied` and never `started`.
//   - Everything written to disk (logs, metrics, saved outputs) and every event
//     shown to clients passes through the redactor first. Only the model sees
//     unredacted tool output.
//   - The loop never blocks on a client: event fan-out drops a subscriber that
//     falls behind (see subscribe).
//   - Taint is sticky: once a session is tainted it stays tainted, for every
//     later task too, since the untrusted content stays in its history.
//
// Locking: session.mu guards a session's state; it may be held while appending
// to that session's log (which has its own lock), never the other way round.
// Model calls and tool runs happen without holding session.mu.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/artifact"
	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/redact"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/tools"
)

// Model is a model client for one role, with what the loop needs to know about it.
type Model struct {
	Client          llm.Client
	EffortScope     string // opaque provider identity for saved effort choices
	ReasoningEffort string // per-request override, set only for the main turn
	// Name is sent in requests and used to look up prices.
	Name string
	// MaxTokens caps one reply; zero means the provider's default.
	MaxTokens int
	// ContextWindow is the model's context size in tokens; zero means Limits.ContextWindow.
	ContextWindow int
	// Window is ContextWindow for another model of the same endpoint (a chat's own choice);
	// nil or 0 means unknown.
	Window func(model string) int
	// Local is set for a model on the owner's own network, which may be slow.
	Local bool
}

// ModelFunc returns the model for a role (config.RoleMain, RoleCheap, RoleCompaction).
// It is called for every model call, so it should cache its clients.
type ModelFunc func(role string) (Model, error)

// Limits are the hard caps of a task (spec section 4).
type Limits struct {
	// MaxIterations caps model calls per task.
	MaxIterations int
	// MaxTaskTokens caps input plus output tokens per task.
	MaxTaskTokens int
	// MaxTaskTime caps a task's wall-clock time.
	MaxTaskTime time.Duration
	// DailyTokens caps tokens per day on this node, across sessions.
	DailyTokens int
	// ContextWindow is used for models that do not declare theirs.
	ContextWindow int
	// CompactAt is the fraction of the context window that triggers compaction.
	CompactAt float64
	// KeepMessages, when set, is the least number of recent messages compaction keeps.
	// Normally it keeps by size (compact.go).
	KeepMessages int

	windowSet bool // ContextWindow was given and is not the default
}

// Defaults for Limits fields left at zero (after the config's values).
const (
	DefaultContextWindow = 128_000
	DefaultCompactAt     = 0.8
)

// Approval is what "always" asks to save: a saved approval (spec section 6).
type Approval struct {
	Call    rules.Call
	Confirm ConfirmInfo
}

// Options configure an Agent.
type Options struct {
	Schedules *Schedules
	// SharedContext reads the Anchor index for a local execution override.
	SharedContext func(context.Context) (string, error)
	// Node is this node's name.
	Node string
	// AgentDir is the agent/ directory: the brain (AGENT.md, memory, skills, rules).
	AgentDir string
	// StateDir holds node-local state: sessions, metrics, workspace. Empty means AgentDir.
	StateDir string
	// Config supplies limits, prices and the model endpoints fetch must never
	// reach. May be nil.
	Config *config.Config
	// Models returns the client for each role. Required.
	Models           ModelFunc
	ListModels       func(context.Context) ([]string, error)
	ListModelChoices func(context.Context) ([]llm.ModelChoice, error)
	// Decider is the rules engine. Required.
	Decider rules.Decider
	// Sandbox runs shell; nil means no shell tool (a phone node).
	Sandbox sandbox.Runner
	// Redactor holds the secret values; nil redacts patterns only.
	Redactor *redact.Redactor
	// Logger is the process log; nil discards.
	Logger *slog.Logger
	// Now is the clock for timestamps; nil means time.Now.
	Now func() time.Time
	// Delegate starts child sessions on other nodes; nil means no delegate tool.
	Delegate tools.DelegateFunc
	// SaveApproval stores an "always" answer; nil means "always" acts as
	// "for this task" and a warning is logged.
	SaveApproval func(Approval) error
	// SolIndex summarises the owner's Sol apps for the prompt; nil or "" leaves Sol out.
	SolIndex func(ctx context.Context) string
	// Notify tells the owner, away from the screen, that a session needs them or finished.
	// kind is "confirm", "done" or "failed". nil sends nothing.
	Notify func(kind, chat, event string, duration time.Duration)
	// AfterTask is called in the background when a task ends (memory and skill learning).
	AfterTask func(ctx context.Context, d TaskDone)
	// Butler returns the owner's choices about suggestions; nil means the defaults.
	Butler func() ButlerSettings
	// OnRead is called with the path of every read the rules allowed (skill use tracking).
	OnRead func(path string)
	// Artifacts is the node's artifact store. With it, new sessions are offered the artifact
	// format and the artifacts their replies hold are saved here; nil offers nothing.
	Artifacts *artifact.Store
	// Limits override the config's limits; zero fields fall back.
	Limits Limits
	// Tools configures the tool set. AgentDir, Sandbox and Delegate are taken
	// from these Options; the model endpoints are added to Fetch.DenyHosts.
	Tools tools.Config
	// Access is the owner's Chat access level on this runner (access.go). nil: Chat tool calls
	// are decided by the rules alone, as before access levels existed (tests, terminal tools).
	Access *ChatAccess
	// ResumeInterrupted goes on with the tasks a restart or crash cut off, when this process
	// is the only one using the state directory.
	ResumeInterrupted bool
}

// Agent implements Core.
type Agent struct {
	schedules     *Schedules
	sharedContext func(context.Context) (string, error)

	node       string
	dir        string // the brain
	state      string // node-local: sessions, metrics, workspace
	cfg        *config.Config
	models     ModelFunc
	listModels func(context.Context) ([]string, error)
	modelMenu  func(context.Context) ([]llm.ModelChoice, error)
	decider    rules.Decider
	red        *redact.Redactor
	log        *slog.Logger
	now        func() time.Time
	save       func(Approval) error
	after      func(context.Context, TaskDone)
	solIndex   func(context.Context) string
	notify     func(kind, chat, event string, duration time.Duration)
	onRead     func(string)
	butler     func() ButlerSettings
	ledger     *offerLedger
	limits     Limits
	resumes    bool // see Options.ResumeInterrupted
	tools      *tools.Set
	toolCfg    tools.Config
	metrics    *metrics
	arts       *artifact.Store // where replies' artifacts are saved; nil: the format isn't offered
	ctx        context.Context // ends at Close; parent of every task
	stop       context.CancelCauseFunc
	procs      *proc.Manager  // nil where no command can run
	procDir    string         // a one-shot's own list of commands
	wg         sync.WaitGroup // running tasks
	mu         sync.Mutex
	sessions   map[SessionID]*session
	linked     map[SessionID]*session // Chat to its retained Coder, guarded by mu
	starting   map[string]chan struct{}

	access       *ChatAccess
	accessID     string
	accessChange sync.Mutex
	accessMu     sync.Mutex

	stateLock *os.File // held while this process may resume interrupted tasks
	approvals *approvalStore
}

var _ Core = (*Agent)(nil)

// Errors returned by Core methods.
var (
	ErrNoSession   = errors.New("no such session")
	ErrNotOwner    = errors.New("session is owned by another node")
	ErrNoConfirm   = errors.New("no such pending confirmation")
	ErrCanceled    = errors.New("canceled")
	ErrLimit       = errors.New("limit reached")
	errTimeLimit   = fmt.Errorf("%w: task wall-clock time", ErrLimit)
	errClosed      = errors.New("agent closed")
	errEmptyPrompt = errors.New("prompt is empty")
	// errScheduledTurn refuses a message while a schedule has the chat.
	errScheduledTurn = errors.New("scheduled turn in progress. Stop it or wait before sending")
)

// New creates an Agent and loads the sessions already on disk.
func New(o Options) (*Agent, error) {
	if o.Node == "" || o.AgentDir == "" || o.Models == nil || o.Decider == nil {
		return nil, errors.New("core: Node, AgentDir, Models and Decider are required")
	}
	dir, err := filepath.Abs(o.AgentDir)
	if err != nil {
		return nil, err
	}
	if o.StateDir == "" {
		o.StateDir = o.AgentDir
	}
	state, err := prepareDir(o.StateDir)
	if err != nil {
		return nil, err
	}
	a := &Agent{
		schedules:     o.Schedules,
		sharedContext: o.SharedContext,

		node:       o.Node,
		dir:        dir,
		state:      state,
		cfg:        o.Config,
		models:     o.Models,
		listModels: o.ListModels,
		modelMenu:  o.ListModelChoices,
		decider:    o.Decider,
		red:        o.Redactor,
		log:        o.Logger,
		now:        o.Now,
		save:       o.SaveApproval,
		after:      o.AfterTask,
		solIndex:   o.SolIndex,
		notify:     o.Notify,
		onRead:     o.OnRead,
		butler:     o.Butler,
		ledger:     newOfferLedger(dir, o.Node),
		arts:       o.Artifacts,
		limits:     resolveLimits(o.Limits, o.Config),
		sessions:   map[SessionID]*session{},
		linked:     map[SessionID]*session{},
		access:     o.Access,
		accessID:   randomHex(16),
	}
	if a.red == nil {
		a.red = redact.New()
	}
	if a.log == nil {
		a.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if a.now == nil {
		a.now = time.Now
	}
	tc := o.Tools
	tc.Web.Redactor = a.red
	a.ctx, a.stop = context.WithCancelCause(context.Background())
	a.resumes = o.ResumeInterrupted
	if a.resumes {
		a.lockState()
	}
	if (o.Sandbox != nil || tc.Runner != nil) && proc.Supported() {
		if a.procs, err = a.openProcesses(); err != nil {
			return nil, fmt.Errorf("commands: %w", err)
		}
	}
	tc.Procs = a.procs
	tc.AgentDir, tc.StateDir, tc.Sandbox, tc.Delegate = dir, state, o.Sandbox, o.Delegate
	tc.Fetch.DenyHosts = append(append([]string(nil), tc.Fetch.DenyHosts...), modelHosts(o.Config)...)
	a.tools = tools.NewSet(tc)
	a.toolCfg = tc
	a.approvals = openApprovals(state)
	a.metrics = newMetrics(filepath.Join(state, "metrics"), a.now)
	if err := a.loadSessions(); err != nil {
		return nil, err
	}
	a.reattach()
	if a.stateLock != nil {
		a.resumeInterrupted()
	}
	return a, nil
}

// prepareDir resolves the agent directory (so rule paths and tool paths agree on
// one spelling) and creates the parts the core writes.
func prepareDir(d string) (string, error) {
	abs, err := filepath.Abs(d)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return "", err
	}
	if abs, err = filepath.EvalSymlinks(abs); err != nil {
		return "", err
	}
	for _, sub := range []string{"sessions", "metrics", filepath.Join("workspace", ".outputs")} {
		if err := os.MkdirAll(filepath.Join(abs, sub), 0o755); err != nil {
			return "", err
		}
	}
	return abs, nil
}

// resolveLimits fills zero fields from the config, then from the defaults.
func resolveLimits(l Limits, c *config.Config) Limits {
	cl := config.DefaultLimits
	if c != nil {
		cl = c.Limits
	}
	pick := func(v *int, fallback, def int) {
		if *v == 0 {
			*v = fallback
		}
		if *v == 0 {
			*v = def
		}
	}
	d := config.DefaultLimits
	pick(&l.MaxIterations, cl.MaxIterations, d.MaxIterations)
	pick(&l.MaxTaskTokens, cl.MaxTaskTokens, d.MaxTaskTokens)
	pick(&l.DailyTokens, cl.DailyTokens, d.DailyTokens)
	if l.MaxTaskTime == 0 {
		secs := cl.MaxTaskSeconds
		if secs == 0 {
			secs = d.MaxTaskSeconds
		}
		l.MaxTaskTime = time.Duration(secs) * time.Second
	}
	l.windowSet = l.ContextWindow > 0
	pick(&l.ContextWindow, 0, DefaultContextWindow)
	if l.CompactAt == 0 {
		l.CompactAt = DefaultCompactAt
	}
	return l
}

// modelHosts are the model endpoints' hosts, which fetch must never reach.
func modelHosts(c *config.Config) []string {
	if c == nil {
		return nil
	}
	return c.ProviderHosts()
}

// Close cancels every running task and waits for them to end.
func (a *Agent) Close() error {
	why := context.Canceled
	if a.stateLock != nil {
		why = tools.ErrClosing // commands go on, and the next start finds them
	}
	a.stop(why)
	a.wg.Wait()
	a.closeProcesses()
	if a.stateLock != nil {
		defer a.stateLock.Close()
	}
	a.toolCfg.MCP.Close()
	a.mu.Lock()
	defer a.mu.Unlock()
	var errs []error
	for _, s := range a.sessions {
		errs = append(errs, s.log.close())
	}
	return errors.Join(errs...)
}

// Node is this node's name.
func (a *Agent) Node() string { return a.node }

// AgentDir is the resolved agent directory.
func (a *Agent) AgentDir() string { return a.dir }

// Start creates a session and runs its first prompt in the background.
func (a *Agent) Start(ctx context.Context, ns NewSession) (SessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return SessionInfo{}, err
	}
	if a.ctx.Err() != nil {
		return SessionInfo{}, errClosed
	}
	if ns.Prompt == "" {
		return SessionInfo{}, errEmptyPrompt
	}
	pic, err := a.picture(ctx, ns.Mode, "")
	if err != nil {
		return SessionInfo{}, err
	}
	if ns.RequestID != "" {
		prev, release, e := a.reserveStart(ctx, ns)
		if e != nil {
			return SessionInfo{}, e
		}
		if prev != nil {
			return prev.snapshot(), nil
		}
		defer release()
	}
	if ns.Dispatch != nil {
		release, e := a.admitDispatch(ns)
		if e != nil {
			return SessionInfo{}, e
		}
		defer release()
	}
	s, err := a.newSession(ctx, ns)
	if err != nil {
		return SessionInfo{}, err
	}
	if s.info.Mode != ModeChat {
		a.recordBaseline(s.info) // before the task can touch anything
	}
	a.mu.Lock()
	s.mu.Lock()
	a.sessions[s.info.ID] = s
	if s.info.ChatParent != "" {
		a.linked[s.info.ChatParent] = s
	}
	a.mu.Unlock()
	a.startTaskLocked(s, []followUp{{text: ns.Prompt, zone: Zone(ctx), pic: pic}})
	s.mu.Unlock()
	return s.snapshot(), nil
}

// Prompt sends a follow-up prompt, queued if a task is running.
func (a *Agent) Prompt(ctx context.Context, id SessionID, text string) error {
	if text == "" {
		return errEmptyPrompt
	}
	s, err := a.owned(id)
	if err != nil {
		return err
	}
	// The capability lookup can contact the configured model catalog.
	// Never hold the session lock across it.
	var pic *picture
	var override string
	if HasPicture(ctx) {
		info := s.snapshot()
		override = info.ModelOverride
		pic, err = a.picture(ctx, info.Mode, override)
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleting {
		return ErrNoSession
	}
	if pic != nil && s.info.ModelOverride != override {
		return errors.New("chat model changed. Review the destination before sending")
	}
	if s.info.Mode != ModeChat {
		if err := a.checkProject(s.info, s.ownLocationLocked()); err != nil {
			return err
		}
	}
	if a.ctx.Err() != nil {
		return errClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.task != nil && s.task.job != nil {
		return errScheduledTurn
	}
	if pic != nil && s.task != nil {
		return errors.New("wait for this turn to finish before sending a picture")
	}
	f := followUp{zone: Zone(ctx), id: RequestID(ctx), text: text, queued: s.task != nil, pic: pic}
	if f.queued && f.id == "" {
		f.id = randomHex(16)
	}
	if f.id != "" {
		admitted, err := a.admitLocked(s, f)
		if err != nil || !admitted {
			return err
		}
	}
	if f.queued {
		s.queue = append(s.queue, f)
		return nil
	}
	if f.id != "" {
		receipt := f
		receipt.pic = nil
		s.awaiting = append(s.awaiting, receipt)
	}
	a.startTaskLocked(s, []followUp{f})
	return nil
}

// Cancel stops the running task of a session.
func (a *Agent) Cancel(ctx context.Context, id SessionID) error {
	s, err := a.get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.task != nil {
		s.task.cancel(ErrCanceled)
	}
	if b := s.batch; b != nil && b.running() {
		go b.pause("paused") // the owner stopped the work; resume or a new message goes on
	}
	return nil
}

// Confirm answers a pending confirmation.
func (a *Agent) Confirm(ctx context.Context, id SessionID, confirmID string, ans Answer) error {
	switch ans {
	case AnswerOnce, AnswerTask, AnswerDeny, AnswerAlways:
	default:
		return fmt.Errorf("unknown answer %q", ans)
	}
	s, err := a.get(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	var ch chan Answer
	if s.task != nil {
		ch = s.task.pending[confirmID]
		delete(s.task.pending, confirmID)
	}
	s.mu.Unlock()
	if ch == nil {
		return a.confirmLater(ctx, s, confirmID, ans)
	}
	ch <- ans // buffered, and only one sender: the entry was removed above
	return nil
}

// Sessions lists sessions, newest first.
func (a *Agent) Sessions(ctx context.Context) ([]SessionInfo, error) {
	a.mu.Lock()
	list := make([]*session, 0, len(a.sessions))
	for _, s := range a.sessions {
		list = append(list, s)
	}
	a.mu.Unlock()
	out := make([]SessionInfo, len(list))
	for i, s := range list {
		out[i] = s.snapshot()
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.After(out[j].Created)
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Session returns one session.
func (a *Agent) Session(ctx context.Context, id SessionID) (SessionInfo, error) {
	s, err := a.get(id)
	if err != nil {
		return SessionInfo{}, err
	}
	return s.snapshot(), nil
}

// Events returns the session's events with Seq > after, then follows new ones.
// A subscriber that falls more than subscriberBuffer events behind has its
// channel closed; it should reconnect with the last Seq it saw.
func (a *Agent) Events(ctx context.Context, id SessionID, after int64) (<-chan Event, error) {
	s, err := a.get(id)
	if err != nil {
		return nil, err
	}
	return s.subscribe(ctx, after), nil
}

// Wait blocks until the session's current task ends and returns its final answer.
func (a *Agent) Wait(ctx context.Context, id SessionID) (string, error) {
	s, err := a.get(id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	if s.task == nil {
		defer s.mu.Unlock()
		return s.lastAnswer, s.lastErr
	}
	done := s.task.done
	s.mu.Unlock()
	select {
	case <-done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastAnswer, s.lastErr
}

var _ Archiver = (*Agent)(nil)

// Archive puts a session away or back, kept in its log.
func (a *Agent) Archive(ctx context.Context, id SessionID, archived bool) error {
	s, err := a.owned(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleting {
		return ErrNoSession
	}
	if s.info.Project != "" && s.task != nil {
		return errors.New("finish or cancel this task before archiving")
	}
	if s.info.Archived == archived {
		return nil
	}
	s.info.Archived = archived
	text := ""
	if archived {
		text = "archived"
	}
	a.logEntry(s, entry{Type: entArchived, Text: text})
	return nil
}

// Rename gives a session a new title, kept in its log.
func (a *Agent) Rename(ctx context.Context, id SessionID, title string) error {
	s, err := a.get(id)
	if err != nil {
		return err
	}
	title = strings.TrimSpace(strings.ReplaceAll(title, "\n", " "))
	if title == "" {
		return errors.New("the title is empty")
	}
	if r := []rune(title); len(r) > 200 {
		title = string(r[:200])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.info.Title = title
	a.logEntry(s, entry{Type: entTitle, Text: title})
	s.emitLocked(Event{Type: EvSessionTitle, Text: title})
	return nil
}

// DeleteOptions pins destructive project operations to the exact runner session
// shown to the owner. Cleanup must be requested separately from history removal.
type DeleteOptions struct {
	Epoch   string `json:"project_epoch,omitempty"`
	Cleanup bool   `json:"cleanup,omitempty"`
}
type deleteKey struct{}

func WithDeleteOptions(ctx context.Context, o DeleteOptions) context.Context {
	return context.WithValue(ctx, deleteKey{}, o)
}
func Deletion(ctx context.Context) DeleteOptions {
	o, _ := ctx.Value(deleteKey{}).(DeleteOptions)
	return o
}

// Delete removes a session. Project history never needs to launch its sandbox.
func (a *Agent) Delete(ctx context.Context, id SessionID) error {
	s, err := a.owned(id)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	if child := a.linkedCoder(id); child != nil {
		return errors.New("delete the linked Coder task first")
	}
	o := Deletion(ctx)
	s.mu.Lock()
	t := s.task
	project := s.info.Project
	if s.deleting || (project != "" && t != nil) {
		s.mu.Unlock()
		return errors.New("finish or cancel this task before deleting")
	}
	if project != "" && (o.Epoch == "" || o.Epoch != s.info.StreamEpoch) || project == "" && (o.Epoch != "" || o.Cleanup) {
		s.mu.Unlock()
		return errors.New("runner or task changed. Refresh history and confirm deletion again")
	}
	s.deleting = true
	s.mu.Unlock()
	removed := false
	defer func() {
		if !removed {
			s.mu.Lock()
			s.deleting = false
			s.mu.Unlock()
		}
	}()
	if t != nil {
		t.cancel(ErrCanceled)
		select {
		case <-t.done:
		case <-time.After(10 * time.Second):
			return errors.New("session is still stopping")
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if o.Cleanup {
		projects, ok := a.toolCfg.Sandbox.(projectSandbox)
		if !ok {
			return errors.New("cleanup requires the original Coder runner")
		}
		if err := projects.Remove(ctx, string(id), project); err != nil {
			return err
		}
	}
	if a.procs != nil {
		stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		err := a.procs.Forget(stop, string(id))
		cancel()
		if err != nil {
			a.log.Warn("commands of a deleted chat", "session", id, "err", err)
		}
	}
	removed = true
	a.mu.Lock()
	delete(a.sessions, id)
	if a.linked[s.info.ChatParent] == s {
		delete(a.linked, s.info.ChatParent)
	}
	a.mu.Unlock()
	s.mu.Lock()
	for sub := range s.subs {
		delete(s.subs, sub)
		close(sub.gone)
		close(sub.ch)
	}
	if s.log != nil {
		_ = s.log.close()
	}
	s.mu.Unlock()
	dir := filepath.Join(a.state, "sessions", string(id))
	if filepath.Dir(dir) != filepath.Join(a.state, "sessions") {
		return errors.New("bad session id")
	}
	return os.RemoveAll(dir)
}

func (a *Agent) get(id SessionID) (*session, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrNoSession, id)
	}
	return s, nil
}

// owned returns a session this node may run.
func (a *Agent) owned(id SessionID) (*session, error) {
	s, err := a.get(id)
	if err != nil {
		return nil, err
	}
	if s.info.Owner != a.node {
		return nil, fmt.Errorf("%w: %s", ErrNotOwner, s.info.Owner)
	}
	return s, nil
}

// newID returns "<node>-<random>".
func newID(node string) SessionID {
	return SessionID(node + "-" + randomHex(6))
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b) // never fails (crypto/rand)
	return hex.EncodeToString(b)
}
