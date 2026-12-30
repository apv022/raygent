package core

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
)

// subscriberBuffer is how many events a subscriber may fall behind before it is
// dropped. Dropping, rather than blocking, keeps a slow client (a phone on Tor)
// from ever stalling the loop; the client reconnects with its last Seq and gets
// the backlog from memory.
const subscriberBuffer = 1024

// session is one session's state. mu guards every field below it.
type session struct {
	zone                 string
	dispatchMu           sync.Mutex
	effort               *effortChoice // protected by mu
	deleting             bool
	startID, startDigest string // immutable once published
	a                    *Agent

	narrowed      int64             // times access was narrowed, protected by mu (decide.go)
	ranSchedule   map[string]bool   // schedule run IDs this chat has seen, protected by mu
	reminders     []string          // shown during a task, not yet in the history; protected by mu
	approvedLater map[string]Answer // answers to approvals an unattended run left, protected by mu

	mu        sync.Mutex
	info      SessionInfo
	term      int
	accessRev string // changes with every choice of location or level
	log       *sessionLog

	// The fixed prompt prefix.
	system string
	tmu    sync.RWMutex // guards tools and defs, which a running task's calls read
	tools  []tools.Tool
	defs   []llm.Tool
	// pending is the grants asked for during a task, applied when the next one starts;
	// revoked names grants taken away mid-task (so a stale call is refused with the reason).
	pending []string
	revoked map[string]bool
	tsess   *tools.Session

	history  []llm.Message
	sentTail sentTail // the runner state the model last saw
	// lastInput is the provider's count for the last main-model call and lastEstimate this
	// engine's own for the same request; together they correct the next estimate. Reset by
	// compaction. History before trimTo is sent shortened (trim.go).
	lastInput, lastEstimate, trimTo int
	summaryFailed                   time.Time

	// The work on the owner's current objective (plan.go, work.go): the durable plan, the
	// owner's messages it comes from, and what the calls really did.
	plan     *PlanInfo
	owner    []string
	turnOpen bool // the owner wrote and has no final answer yet
	work     workLog

	noticeWake  bool            // after a restart: an unread notice asked for a turn
	failedCalls map[string]bool // of the round in progress
	notices     []Notice        // arrived, not yet in the history
	seenNotice  map[string]bool // delivered or waiting, by ID
	resumes     int             // automatic resumes since the owner last wrote
	wakes       int             // turns that news from the runner started since then
	wakeAt      int             // outdates a pending automatic resume when it changes
	promptVer   int             // the prompt version s.system was built with
	interrupted bool            // a restart found its task unfinished
	batch       *batch          // the open batch, nil when there is none

	lastUser int64 // Seq of the latest prompt: the turn a new artifact belongs to

	offers  []*offer // suggestions of this chat (offers.go)
	notes   string   // memory that matches the owner's last message (butler.go)
	notesAt int64    // the message notes are for

	receipts map[string]receipt
	awaiting []followUp // follow-ups drained into history but not yet confirmed
	queue    []followUp // follow-up prompts for the running task
	task     *task      // nil when idle

	lastAnswer string
	lastErr    error

	events []Event
	subs   map[*subscriber]struct{}
}

// task is the state of one running task.
type task struct {
	pic           *picture
	picturePrompt string
	job           *scheduled
	cancel        context.CancelCauseFunc
	done          chan struct{} // closed when the task has ended
	started       time.Time

	pending   map[string]chan Answer // confirmations waiting for an answer
	asking    map[string]tools.Scope // what each open prompt would cover
	approvals map[string]bool        // kinds of call (tools.Scope parts) allowed "for this task"

	interrupt context.CancelCauseFunc // stops the step in progress, not the task
	clock     time.Time               // started, on the monotonic clock
	waited    time.Duration           // time spent waiting for confirmations
	waitFrom  time.Time               // set while waiting

	gate     gate
	earlier  string // what the owner had asked for when a newer message of theirs came in the middle
	repeated map[string]*repeat
	refused  int // calls in a row refused because they only repeat an earlier one
	okCalls  int // calls that worked, the engine's own tools aside
	outcome  Outcome

	iterations  int
	tokens      int // input + output, all roles
	toolCalls   int
	denials     map[string]int // by rule
	confirms    map[string]int // by rule
	input       int
	cached      *int
	output      int
	cost        float64
	costUnknown bool
}

// answeredLocked ends a wait for the owner. s.mu must be held.
func (t *task) answeredLocked() {
	if len(t.pending) == 0 && !t.waitFrom.IsZero() {
		t.waited += time.Since(t.waitFrom)
		t.waitFrom = time.Time{}
	}
}

type subscriber struct {
	ch   chan Event
	gone chan struct{} // closed when dropped for lagging
}

// snapshot returns the session's info.
func (s *session) snapshot() SessionInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	info := s.info
	info.PendingGrants = s.pending
	info.Location, info.Access = s.ownLocationLocked(), s.ownModeLocked().shown()
	info.Offer = s.offerInfoLocked()
	info.WaitingApprovals = s.a.approvals.waitingFor(info.ID)
	if info.ChatParent != "" && info.State == StateConfirming {
		info.CoderStatus = "confirming"
	}
	return info
}

// emitLocked records an event and fans it out. s.mu must be held.
func (s *session) emitLocked(e Event) {
	e.Session = s.info.ID
	e.Seq = int64(len(s.events)) + 1
	if e.Time.IsZero() {
		e.Time = s.a.now()
	}
	s.info.Updated = e.Time
	s.events = append(s.events, e)
	for sub := range s.subs {
		select {
		case sub.ch <- e:
		default:
			delete(s.subs, sub)
			close(sub.gone)
			close(sub.ch)
		}
	}
}

// emit is emitLocked for callers that do not hold s.mu.
func (s *session) emit(e Event) {
	s.mu.Lock()
	s.emitLocked(e)
	s.mu.Unlock()
}

// setStateLocked changes the state and emits EvState when it changed.
func (s *session) setStateLocked(st State) {
	if s.info.State == st {
		return
	}
	s.info.State = st
	s.emitLocked(Event{Type: EvState, State: st})
}

// subscribe returns the events after `after`, then live ones until ctx ends.
func (s *session) subscribe(ctx context.Context, after int64) <-chan Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	var backlog []Event
	if after < int64(len(s.events)) {
		backlog = s.events[max(after, 0):]
	}
	sub := &subscriber{ch: make(chan Event, len(backlog)+subscriberBuffer), gone: make(chan struct{})}
	for _, e := range backlog {
		sub.ch <- e
	}
	if s.subs == nil {
		s.subs = map[*subscriber]struct{}{}
	}
	s.subs[sub] = struct{}{}
	go func() {
		select {
		case <-ctx.Done():
		case <-sub.gone:
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if _, ok := s.subs[sub]; ok {
			delete(s.subs, sub)
			close(sub.ch)
		}
	}()
	return sub.ch
}

// rulesSession is the session state rules `when` conditions test.
func (s *session) rulesSession() rules.Session {
	s.mu.Lock()
	defer s.mu.Unlock()
	return rules.Session{Tainted: s.info.Tainted, Origin: string(s.info.Origin), Node: s.a.node, Scheduled: s.task != nil && s.task.job != nil}
}

// tainted reports the current taint, for tools.
func (s *session) tainted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info.Tainted
}

// taint marks the session tainted, emitting EvTainted the first time only.
func (s *session) taint(why string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.info.Tainted {
		return
	}
	s.info.Tainted = true
	s.a.logEntry(s, entry{Type: entTainted, Text: why})
	s.emitLocked(Event{Type: EvTainted, Text: s.a.red.String(why)})
}

// tool returns the session's tool by name, nil if it was not offered.
func (s *session) tool(name string) tools.Tool {
	s.tmu.RLock()
	defer s.tmu.RUnlock()
	for _, t := range s.tools {
		if t.Def().Name == name {
			return t
		}
	}
	return nil
}

type projectSandbox interface {
	Bind(context.Context, string, string) (string, error)
	Check(string, string) error
	Remove(context.Context, string, string) error
}

// projectsOnly reports the UI's runner, whose Coder tasks always name a project.
func (a *Agent) projectsOnly() bool {
	_, ok := a.toolCfg.Sandbox.(projectSandbox)
	return ok
}

// newSession creates a session, its log and its fixed prompt prefix.
func (a *Agent) newSession(ctx context.Context, ns NewSession) (*session, error) {
	if ns.Origin == "" {
		ns.Origin = OriginClient
	}
	mode, err := ParseMode(string(ns.Mode))
	if err != nil {
		return nil, err
	}
	if ns.ProjectAccess != "" && (oldAccess(string(ns.ProjectAccess)) == AccessOff || ns.Project == "" || ns.Dispatch != nil || mode != ModeCoder) {
		return nil, errors.New("choose an access level on a dedicated Coder project")
	}
	choice, err := a.newChoice(ns, mode)
	if err != nil {
		return nil, err
	}
	grants, err := tools.ParseGrants(ns.Grants)
	if err != nil {
		return nil, err
	}
	now := a.now()
	s := &session{
		a:    a,
		term: 1,
		info: SessionInfo{
			StreamEpoch: randomHex(16), Location: choice.Location, Access: choice.Access,
			ID:     newID(a.node),
			Title:  a.red.String(title(ns.Prompt)),
			Owner:  a.node,
			Origin: ns.Origin,
			Mode:   mode,
			Grants: grants,
			State:  StateIdle,
			// Replies are parsed for artifacts only in sessions that were offered the format.
			Artifacts: a.arts != nil,
			Tainted:   ns.Tainted,
			Parent:    ns.Parent,
			Created:   now,
			Updated:   now,
		},
	}
	if mode != ModeChat {
		if choice.Location == OnHost && a.toolCfg.Host != nil {
			if len(grants) != 0 && a.projectsOnly() {
				return nil, errors.New("Chat grants cannot be attached to a Coder task")
			}
			if ns.Project != "" {
				if s.info.Project, err = hostProject(ns.Project); err != nil {
					return nil, err
				}
			} else if a.projectsOnly() {
				return nil, errors.New("choose a project folder on the device for this Coder task")
			}
		} else if projects, ok := a.toolCfg.Sandbox.(projectSandbox); ok {
			if ns.Project == "" || ns.Origin != OriginClient || ns.Parent != "" {
				return nil, errors.New("choose a project on the runner for this Coder task")
			}
			if len(grants) != 0 {
				return nil, errors.New("Chat grants cannot be attached to project containers")
			}
			if d := ns.Dispatch; d != nil {
				approved, ok := projects.(approvedProjects)
				if !ok {
					return nil, errors.New("runner cannot verify project approval")
				}
				s.info.ChatParent = d.Chat
				s.info.Project, err = approved.BindApproved(ctx, string(s.info.ID), ns.Project, d.Identity, d.Network)
			} else {
				s.info.Project, err = projects.Bind(ctx, string(s.info.ID), ns.Project)
			}
			if policy, ok := projects.(interface{ NewProjectNetwork() string }); ok {
				s.info.ProjectNetwork = policy.NewProjectNetwork()
			}
			if err != nil {
				return nil, err
			}
		} else if ns.Project != "" {
			return nil, errors.New("update the runner to support isolated Coder projects")
		}
	}
	s.tools = a.toolsFor(mode, grants)
	if ns.Dispatch != nil {
		// The project's shell and files. No delegate, Sol, separate fetch or Chat tools.
		s.tools = slices.DeleteFunc(slices.Clone(s.tools), func(t tools.Tool) bool { return !coderTools[t.Def().Name] })
		if s.tool("shell") == nil {
			return nil, errors.New("project shell unavailable")
		}
	}
	s.defs = tools.Defs(s.tools)
	s.system, s.promptVer = a.systemFor(s), promptVersion
	if brief, ok := ctx.Value(planningKey{}).(string); ok && mode == ModeChat && ns.Origin == OriginClient && ns.Parent == "" {
		s.system += brief
	}
	s.initToolSession(a)
	if s.log, err = openLog(a.state, s.info.ID, a.node, s.term, a.red); err != nil {
		return nil, err
	}
	names := make([]string, len(s.tools))
	for i, t := range s.tools {
		names[i] = t.Def().Name
	}
	info := s.info
	first := ""
	if ns.RequestID != "" {
		s.startID, s.startDigest = ns.RequestID, startDigest(ctx, ns)
		first = ns.Prompt
	}
	if err := s.log.append(entry{Type: entSession, RequestID: s.startID, Digest: s.startDigest, Text: first, Term: s.term, Time: now, Session: &info, System: s.system, Tools: names, Version: promptVersion}); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *session) initToolSession(a *Agent) {
	s.tsess = a.tools.NewSession(string(s.info.ID), s.tainted)
	s.tsess.LocalNow = func() time.Time {
		s.mu.Lock()
		defer s.mu.Unlock()
		now := a.now()
		if zone := s.turnZone(s.task); zone != "" {
			if loc, err := time.LoadLocation(zone); err == nil {
				return now.In(loc)
			}
		}
		if a.toolCfg.Now != nil {
			return a.toolCfg.Now()
		}
		return now.UTC()
	}
	if s.info.Mode == ModeChat && s.info.Parent == "" && s.info.Origin == OriginClient {
		s.tsess.RecallChats = func(ctx context.Context, q string) []tools.ChatMatch { return a.recall(ctx, s, q) }
	}
	s.tsess.OwnerWords = s.ownerWords
	s.tsess.StateFile = filepath.Join(a.state, "sessions", string(s.info.ID), "shell.json")
	s.tsess.Secret = func(v string) bool { return a.red.String(v) != v }
	s.tsess.ReadsOnly = func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.modeLocked() != AccessFull
	}
	s.tsess.OnHost = func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.locationLocked() == OnHost && a.boxLocation(s.info.Mode) != OnHost
	}
	s.tsess.Folder = s.info.Project
	s.tsess.CanRead = func(path string) bool {
		return a.decider.Decide(rules.Call{Tool: "read", Path: path}, s.rulesSession()).Action != rules.Deny
	}
	s.tsess.CanRecall = func(path string) bool {
		d := a.decider.Decide(rules.Call{Tool: "read", Path: path}, s.rulesSession())
		return d.Action == rules.Allow && !d.Taints
	}
}

// toolsFor is the part of the node's tools a session may use. Chat gets none of the node's
// tools (no shell, files, fetch or Sol calls): only the grants the owner turned on for it, each
// a separately scoped tool. Coder gets the node's tools plus its grants. The loop refuses a call
// to any tool the session was not offered, so this list is the enforcement, not a hint.
func (a *Agent) toolsFor(m Mode, grants []string) []tools.Tool {
	var out []tools.Tool
	if m != ModeChat {
		out = append(out, a.tools.Available()...)
	} else if _, ok := a.toolCfg.Sandbox.(approvedProjects); ok {
		out = append(out, coderTask{a})
	}
	if m != ModeChat && (a.toolCfg.Sandbox != nil || a.access != nil) {
		// Coder works in its own box, never in Chat's.
		grants = slices.DeleteFunc(slices.Clone(grants), func(g string) bool { return g == tools.GrantRun })
	}
	for _, t := range a.tools.ForGrants(grants) { // a grant may name what Coder has anyway
		name := t.Def().Name
		if !slices.ContainsFunc(out, func(o tools.Tool) bool { return o.Def().Name == name }) {
			out = append(out, t)
		}
	}
	if t := a.tools.MCP(); t != nil && m == ModeChat && len(grants) > 0 {
		out = append(out, t)
	}
	if m != ModeChat && a.toolCfg.Skills != nil && !slices.Contains(grants, tools.GrantSkills) {
		// Coder works with the same notes and skills; neither grants anything.
		out = append(out, a.tools.ForGrants([]string{tools.GrantSkills})...)
	}
	return out
}

// title is the first line of the prompt, shortened.
func title(prompt string) string {
	t := strings.TrimSpace(prompt)
	if i := strings.IndexByte(t, '\n'); i >= 0 {
		t = t[:i]
	}
	const n = 60
	if utf8.RuneCountInString(t) > n {
		t = string([]rune(t)[:n]) + "…"
	}
	return t
}
