// Package core is Raygent's agent: sessions, the loop, tools and their log.
//
// This file is the contract between the core and its clients (the Sol app layer,
// the web UI bridge, the CLI). Clients use only Core and the types here. The
// implementation lives in this package's other files.
package core

import (
	"context"
	"fmt"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/workspace"
)

// SessionID identifies a session on every node: "<node>-<random>".
type SessionID string

// Origin is how a session started (spec section 6, `when.origin`).
type Origin string

const (
	OriginClient   Origin = "client"
	OriginSchedule Origin = "schedule"
	OriginDelegate Origin = "delegate"
)

// Mode is the kind of workspace a session is. It is fixed when the session starts and decides
// which tools the model is offered, in the core itself, so no client switch can widen it.
type Mode string

const (
	// ModeChat uses the runner's available Chat grants and Workbox access.
	// The dedicated project shell belongs to Coder.
	ModeChat Mode = "chat"
	// ModeCoder is project work: the node's tools under its rules, as every session had
	// before modes existed.
	ModeCoder Mode = "coder"
)

// ParseMode checks a mode from a client. Empty means ModeCoder, so existing callers (the CLI,
// the TUI, raygent.ask from other agents, old remote phones) keep exactly the tools they had
// and nothing is widened by the change; the web UI asks for chat explicitly.
func ParseMode(m string) (Mode, error) {
	switch Mode(m) {
	case "", ModeCoder:
		return ModeCoder, nil
	case ModeChat:
		return ModeChat, nil
	}
	return "", fmt.Errorf("unknown mode %q (chat or coder)", m)
}

// State of a session.
type State string

const (
	StateIdle       State = "idle"       // waiting for a prompt
	StateRunning    State = "running"    // the loop is working
	StateConfirming State = "confirming" // paused on a confirmation
	StateFailed     State = "failed"     // the last task ended in an error
	// StatePaused: work stopped at a limit, a provider outage or a restart with its plan and
	// progress saved. Sending any message (or Resume) continues the same work.
	StatePaused State = "paused"
)

// SessionInfo is a session as listed.
type SessionInfo struct {
	ScheduleNotice  string    `json:"schedule_notice,omitempty"`
	ChatParent      SessionID `json:"chat_parent,omitempty"`
	CoderStatus     string    `json:"coder_status,omitempty"`
	ProjectNetwork  string    `json:"project_network,omitempty"`
	ReasoningEffort string    `json:"reasoning_effort,omitempty"`

	ModelOverride string     `json:"model_override,omitempty"`
	StreamEpoch   string     `json:"stream_epoch,omitempty"`
	Project       string     `json:"project,omitempty"`
	ProjectAccess AccessMode `json:"project_access,omitempty"` // the level of a task from before Access
	// Location and Access are where this session's commands run and how freely. A session from
	// before v0.3.34 has none in its log; clients see what applies to it.
	Location Location   `json:"location,omitempty"`
	Access   AccessMode `json:"access,omitempty"`
	ID       SessionID  `json:"id"`
	Title    string     `json:"title"`
	Owner    string     `json:"owner"` // node name
	Origin   Origin     `json:"origin"`
	// Mode is chat or coder. Sessions from before modes load as coder and keep the tools
	// their log recorded, never more.
	Mode Mode `json:"mode,omitempty"`
	// Grants are the tools the owner turned on for this conversation, each separately
	// (tools.GrantNames: web_search, web_read, tasks, calendar, skills, run). A Chat with grants
	// gets exactly those tools and still no shell or file tools.
	Grants []string `json:"grants,omitempty"`
	// PendingGrants are grants asked for while a task ran; they start with the next task of
	// the conversation (taking one away applies at once).
	PendingGrants []string `json:"pending_grants,omitempty"`
	// Artifacts is set when the session was offered the artifact format (see artifacts.go);
	// sessions without it never have their replies parsed for artifacts.
	Artifacts bool `json:"artifacts,omitempty"`
	// Archived sessions are kept and readable but left out of the main list.
	Archived bool      `json:"archived,omitempty"`
	State    State     `json:"state"`
	Tainted  bool      `json:"tainted"`
	Parent   SessionID `json:"parent,omitempty"`
	// WaitingApprovals are steps an unattended run skipped because they needed the owner.
	// Confirm answers them; allowing one tells the chat to do that step now.
	WaitingApprovals []ConfirmInfo `json:"waiting_approvals,omitempty"`
	// Plan is the current objective and progress, nil when the chat has none.
	Plan *PlanInfo `json:"plan,omitempty"`
	// Processes are this chat's live background processes.
	Processes []ProcessInfo `json:"processes,omitempty"`
	// Offer is the suggestion waiting for the owner's answer, nil when there is none.
	Offer   *OfferInfo `json:"offer,omitempty"`
	Created time.Time  `json:"created"`
	Updated time.Time  `json:"updated"`
}

// EventType names what an Event carries.
type EventType string

const (
	EvQueued       EventType = "queued"        // Text: accepted follow-up, not sent to the model yet
	EvPickup       EventType = "pickup"        // Text: a follow-up in a successful main model request
	EvWaiting      EventType = "waiting"       // Text: the task ended before the follow-up ran
	EvUser         EventType = "user"          // Text: a prompt
	EvText         EventType = "text"          // Text: a piece of assistant text (streamed)
	EvReasoning    EventType = "reasoning"     // Text: a piece of reasoning (streamed)
	EvToolStart    EventType = "tool_start"    // Call: decided and about to run
	EvToolResult   EventType = "tool_result"   // Call + Result
	EvToolDenied   EventType = "tool_denied"   // Call + Decision
	EvConfirm      EventType = "confirm"       // Confirm: waiting for an answer
	EvConfirmed    EventType = "confirmed"     // Confirm.ID + Answer
	EvTainted      EventType = "tainted"       // Text: why
	EvState        EventType = "state"         // State
	EvModelStart   EventType = "model_start"   // Text: main model requested for the in-flight call
	EvUsage        EventType = "usage"         // Usage for one model call
	EvError        EventType = "error"         // Text
	EvCoder        EventType = "coder_status"  // live Chat notice; durable status is on the linked session
	EvDone         EventType = "done"          // the task finished; Text: final answer
	EvCompacted    EventType = "compacted"     // history was compacted
	EvSessionTitle EventType = "session_title" // Text: new title
	EvArtifact     EventType = "artifact"      // Artifact: an artifact or a new revision of one
	EvPlan         EventType = "plan"          // Plan: the objective and its steps changed
	EvToolOutput   EventType = "tool_output"   // Call.ID + Text: live output of a running call; never logged
	EvProcess      EventType = "process"       // Process: a background process started, changed or ended
	EvContinue     EventType = "continue"      // Text: why the engine kept the task going (shown quietly)
	EvRetry        EventType = "retry"         // Text: a model call is being retried
	EvNotice       EventType = "notice"        // Notice: a process, schedule or hook reported into this chat
	EvOffer        EventType = "offer"         // Offer: a one-tap suggestion (task, reminder, schedule, skill)
	EvAccess       EventType = "access"        // Text: the owner changed where this session works or how freely
)

// Event is one thing that happened in a session. Seq increases by one per
// session, so a client that reconnects asks for events after the last Seq it saw.
type Event struct {
	RequestID string    `json:"request_id,omitempty"`
	Session   SessionID `json:"session"`
	Seq       int64     `json:"seq"`
	Time      time.Time `json:"time"`
	Type      EventType `json:"type"`

	Text     string        `json:"text,omitempty"`
	Call     *ToolCallInfo `json:"call,omitempty"`
	Result   *ToolResult   `json:"result,omitempty"`
	Decision *DecisionInfo `json:"decision,omitempty"`
	Confirm  *ConfirmInfo  `json:"confirm,omitempty"`
	Answer   Answer        `json:"answer,omitempty"`
	State    State         `json:"state,omitempty"`
	Usage    *UsageInfo    `json:"usage,omitempty"`
	Artifact *ArtifactRef  `json:"artifact,omitempty"`
	Plan     *PlanInfo     `json:"plan,omitempty"`
	Process  *ProcessInfo  `json:"process,omitempty"`
	Notice   *Notice       `json:"notice,omitempty"`
	Offer    *OfferInfo    `json:"offer,omitempty"`
	// Outcome qualifies EvDone and a pause.
	Outcome Outcome `json:"outcome,omitempty"`
}

// Outcome is how a task ended, judged from recorded state and not from the model's wording.
type Outcome string

const (
	OutcomeDone     Outcome = "done"     // answered, and nothing in the plan is open
	OutcomePartial  Outcome = "partial"  // ended with open steps
	OutcomeBlocked  Outcome = "blocked"  // needs something only the owner or the outside world can give
	OutcomePaused   Outcome = "paused"   // a limit, outage or restart; progress is saved
	OutcomeFailed   Outcome = "failed"   // an error that retrying will not fix
	OutcomeCanceled Outcome = "canceled" // the owner stopped it
)

// PlanInfo is a session's durable objective and progress. It lives outside the model's
// history, so neither compaction nor a restart can lose it.
type PlanInfo struct {
	Objective string     `json:"objective"`
	Criteria  []string   `json:"criteria,omitempty"` // what must be true to call it done
	Items     []PlanItem `json:"items,omitempty"`
	Batch     *BatchInfo `json:"batch,omitempty"`
	Outcome   Outcome    `json:"outcome,omitempty"` // empty while active
	Blocker   string     `json:"blocker,omitempty"`
	Updated   time.Time  `json:"updated"`
}

// PlanItem is one step. Status is open, active, done, blocked or dropped.
type PlanItem struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Status   string `json:"status"`
	Evidence string `json:"evidence,omitempty"` // what showed it was done
}

// BatchInfo is the counted progress of a job over many items. The engine counts it, never the model.
type BatchInfo struct {
	ID      string `json:"id"`
	Total   int    `json:"total"`
	Done    int    `json:"done"`
	Failed  int    `json:"failed,omitempty"`
	Skipped int    `json:"skipped,omitempty"`
}

// ProcessInfo is a background or interactive process of a session.
type ProcessInfo struct {
	ID       string    `json:"id"`
	Command  string    `json:"command"` // redacted, shortened
	State    string    `json:"state"`   // running, exited, killed, lost
	PTY      bool      `json:"pty,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
	Started  time.Time `json:"started"`
	Ended    time.Time `json:"ended,omitzero"`
	Bytes    int64     `json:"bytes,omitempty"`
	Tail     string    `json:"tail,omitempty"` // last lines, redacted
}

// Notice is something that happened while no one was typing: a process ended, a schedule or
// hook fired. It enters the conversation as data from the runner, never as the owner's words.
type Notice struct {
	ID     string `json:"id"`   // deduplicates delivery across restarts
	Kind   string `json:"kind"` // process, schedule, hook
	Title  string `json:"title"`
	Text   string `json:"text,omitempty"`
	Source string `json:"source,omitempty"` // process or schedule id
}

// OfferInfo is a suggestion the owner can take with one tap or a plain "yes".
type OfferInfo struct {
	ID   string `json:"id"`
	Kind string `json:"kind"` // task, event, reminder, schedule, skill, memory
	Text string `json:"text"`
	// Detail is the engine's own description of what a yes does, taken from the call itself.
	Detail string `json:"detail,omitempty"`
	State  string `json:"state"` // open, accepted, declined, expired
}

// Notifier delivers a Notice into a session. While a task runs the model sees it at its next
// step; otherwise, with wake, a new task starts in the same chat with the chat's own tools,
// access mode and ordinary limits. Delivering the same Notice.ID twice does nothing.
type Notifier interface {
	Notify(ctx context.Context, id SessionID, n Notice, wake bool) error
}

// ProcessKeeper is implemented by a Core whose chats run commands that outlive a call. The owner
// lists them, reads their output and stops them. Older hosts lack it.
type ProcessKeeper interface {
	// Processes lists a chat's background and terminal commands, newest first.
	Processes(ctx context.Context, id SessionID) ([]ProcessInfo, error)
	// ProcessLog reads the output of one, running or ended.
	ProcessLog(ctx context.Context, id SessionID, q ProcessQuery) (ProcessLog, error)
	// StopProcess ends one and everything it started, and returns how it ended.
	StopProcess(ctx context.Context, id SessionID, process string) (ProcessInfo, error)
}

// ProcessQuery says which part of a process's output to read. With only ID it is the end of it;
// give Next of the last answer as After to follow it. A negative After starts at the beginning.
type ProcessQuery struct {
	ID    string `json:"id"`
	After int64  `json:"after,omitempty"`
	// From and Count read numbered lines; a negative From counts from the end.
	From  int64 `json:"from,omitempty"`
	Count int64 `json:"count,omitempty"`
	// Grep returns only matching lines, numbered.
	Grep string `json:"grep,omitempty"`
	// Screen returns a terminal as it looks now.
	Screen bool `json:"screen,omitempty"`
}

// ProcessLog is a piece of a process's output, redacted and without escape codes.
type ProcessLog struct {
	Process ProcessInfo `json:"process"`
	Text    string      `json:"text"`
	Next    int64       `json:"next"`          // After for what comes next
	Lines   int64       `json:"lines"`         // in the whole output
	Cut     bool        `json:"cut,omitempty"` // earlier output is not in Text
}

// Interrupter stops the step a task is in and hands it the owner's new message at once,
// instead of at the next step. The task, its plan and its progress go on. When nothing runs it
// is an ordinary Prompt.
type Interrupter interface {
	Interrupt(ctx context.Context, id SessionID, text string) error
}

// Automator lists and controls the schedules of all chats on a runner, for the owner's own
// interfaces. The model uses the schedule tool instead. See docs/SCHEDULES.md.
type Automator interface {
	Automations(ctx context.Context, a jobs.Action) (jobs.Automations, error)
}

// Resumer continues paused work without a new prompt from the owner.
type Resumer interface {
	Resume(ctx context.Context, id SessionID) error
}

// ArtifactRef points at a saved artifact revision (internal/artifact holds the content). The
// event attaches it to the turn it was made in; clients fetch the saved revision, never re-run
// a model to show it.
type ArtifactRef struct {
	ID    string `json:"id"`
	Rev   int    `json:"rev"`
	Title string `json:"title"`
	Kind  string `json:"kind"` // html | markdown
}

// ToolCallInfo is a tool call as shown to clients.
type ToolCallInfo struct {
	ID        string `json:"id"`
	Tool      string `json:"tool"`
	Arguments string `json:"arguments"` // JSON text, redacted
}

// ToolResult is the outcome of a tool call as shown to clients.
type ToolResult struct {
	Output    string `json:"output"` // redacted, truncated like the model sees it
	IsError   bool   `json:"is_error"`
	Truncated bool   `json:"truncated"`
	SavedAt   string `json:"saved_at,omitempty"` // full output path when truncated
	Millis    int64  `json:"millis"`
	// Interrupted marks a call that started but never finished because the
	// process stopped; it was not re-run (spec section 3).
	Interrupted bool `json:"interrupted,omitempty"`
}

// DecisionInfo is the rules decision for a call.
type DecisionInfo struct {
	Action string   `json:"action"` // allow | confirm | deny
	Rules  []string `json:"rules"`  // names of the matching rules
	Reason string   `json:"reason,omitempty"`
}

// ConfirmInfo is a pending confirmation.
type ConfirmInfo struct {
	OnceOnly bool `json:"once_only,omitempty"`
	// Later is set when an unattended run skipped the step: nothing is waiting, and the owner
	// can answer at any time, also after the run ended.
	Later  bool         `json:"later,omitempty"`
	ID     string       `json:"id"`
	Call   ToolCallInfo `json:"call"`
	Rules  []string     `json:"rules"`
	Reason string       `json:"reason"`
	Node   string       `json:"node"`
	// Location is where a shell or file call will run; empty for other calls.
	Location Location `json:"location,omitempty"`
	Match    string   `json:"match"` // what "for this task" and "always" cover, in words
}

// Answer to a confirmation.
type Answer string

const (
	AnswerOnce   Answer = "once"
	AnswerTask   Answer = "task"
	AnswerDeny   Answer = "deny"
	AnswerAlways Answer = "always"
)

// UsageInfo is one model call's tokens. Cached is nil when unknown.
type UsageInfo struct {
	Model   string   `json:"model"`
	Input   int      `json:"input"`
	Cached  *int     `json:"cached,omitempty"`
	Output  int      `json:"output"`
	CostUSD *float64 `json:"cost_usd,omitempty"`
	// Role is the model role of the call (main, compaction); empty in a task's total.
	Role string `json:"role,omitempty"`
	// Millis is how long the call took; FirstMillis until its first streamed token.
	Millis      int64 `json:"millis,omitempty"`
	FirstMillis int64 `json:"first_millis,omitempty"`
}

// NewSession describes a session to start.
type NewSession struct {
	Dispatch      *Dispatch  `json:"dispatch,omitempty"`
	RequestID     string     `json:"request_id,omitempty"`
	Project       string     `json:"project,omitempty"`
	ProjectAccess AccessMode `json:"project_access,omitempty"` // from clients older than Access
	// Location and Access are the owner's choice for this session; empty takes the device's
	// choice for new work.
	Location Location   `json:"location,omitempty"`
	Access   AccessMode `json:"access,omitempty"`
	// Unplaced is set for a start from a paired device that knows no locations yet.
	Unplaced      bool   `json:"-"`
	ProjectDevice string `json:"project_device,omitempty"`
	Prompt        string `json:"prompt"`
	Origin        Origin `json:"origin"`
	// Mode is chat or coder; empty is coder (see ParseMode).
	Mode Mode `json:"mode,omitempty"`
	// Grants turn on separately scoped tools for this conversation (see SessionInfo.Grants).
	Grants []string `json:"grants,omitempty"`
	// NoDefaultGrants says the owner picked "no tools" on purpose: the app's default Chat tools
	// (web search and reading, where they work) are not added. The core itself never adds any.
	NoDefaultGrants bool      `json:"no_default_grants,omitempty"`
	Parent          SessionID `json:"parent,omitempty"`
	// Tainted starts the session tainted (a child of a tainted session).
	Tainted bool `json:"tainted,omitempty"`
}

// Core is the agent, as its clients see it. Every method is safe for concurrent use.
type Core interface {
	// Node is this node's name.
	Node() string
	// Start creates a session and runs its first prompt in the background.
	Start(ctx context.Context, s NewSession) (SessionInfo, error)
	// Prompt sends a follow-up prompt. If a task is running, the prompt is queued
	// and reaches the model at its next step.
	Prompt(ctx context.Context, id SessionID, text string) error
	// Cancel stops the running task of a session. It is not an error if nothing runs.
	Cancel(ctx context.Context, id SessionID) error
	// Confirm answers a pending confirmation.
	Confirm(ctx context.Context, id SessionID, confirmID string, a Answer) error
	// Sessions lists sessions, newest first.
	Sessions(ctx context.Context) ([]SessionInfo, error)
	// Session returns one session.
	Session(ctx context.Context, id SessionID) (SessionInfo, error)
	// Events returns the events of a session with Seq > after, then follows new
	// ones until ctx ends. The channel closes when ctx ends.
	Events(ctx context.Context, id SessionID, after int64) (<-chan Event, error)
	// Wait blocks until the session's current task ends and returns its final answer.
	Wait(ctx context.Context, id SessionID) (string, error)
	// Rename gives a session a new title.
	Rename(ctx context.Context, id SessionID, title string) error
	// Delete stops a session's task and removes the session and its logs for good.
	Delete(ctx context.Context, id SessionID) error
}

// Workspaces is implemented by a Core that can show a Coder session's working folder: its
// repository, branch and changed files, each marked as changed by the session's task or already
// changed when it started, and the diff of one changed file. Both only read. An empty id reads
// the folder new Coder sessions would use, without the comparison.
type Workspaces interface {
	Workspace(ctx context.Context, id SessionID) (workspace.Status, error)
	WorkspaceDiff(ctx context.Context, id SessionID, path string) (workspace.FileDiff, error)
}

// Archiver puts a session away (archived) or back. An archived session keeps its log, its
// artifacts and its tools; only lists leave it out. Cores that predate archiving lack it.
type Archiver interface {
	Archive(ctx context.Context, id SessionID, archived bool) error
}

// Granter changes a conversation's grants between tasks. The change is logged, the tools of
// the next model call follow it, and nothing else about the session changes (its mode stays).
type Granter interface {
	SetGrants(ctx context.Context, id SessionID, grants []string) (SessionInfo, error)
}

// ErrNoWorkspace is returned for the working folder of a Chat session, which has none.
var ErrNoWorkspace = fmt.Errorf("chat sessions have no working folder")
