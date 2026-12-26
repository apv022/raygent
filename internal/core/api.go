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
	StateFailed     State = "failed"     // the last task ended in an error or a limit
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
	ProjectAccess AccessMode `json:"project_access,omitempty"`
	ID            SessionID  `json:"id"`
	Title         string     `json:"title"`
	Owner         string     `json:"owner"` // node name
	Origin        Origin     `json:"origin"`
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
	Created  time.Time `json:"created"`
	Updated  time.Time `json:"updated"`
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
	OnceOnly bool         `json:"once_only,omitempty"`
	ID       string       `json:"id"`
	Call     ToolCallInfo `json:"call"`
	Rules    []string     `json:"rules"`
	Reason   string       `json:"reason"`
	Node     string       `json:"node"`
	Match    string       `json:"match"` // what "always" would save, shown before saving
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
	ProjectAccess AccessMode `json:"project_access,omitempty"`
	ProjectDevice string     `json:"project_device,omitempty"`
	Prompt        string     `json:"prompt"`
	Origin        Origin     `json:"origin"`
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
