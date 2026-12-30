// Package llm holds Raygent's provider-neutral message types and the client
// interface. Provider adapters convert to and from these types (spec section 11).
package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"
)

// Errors from listing an endpoint's models (GET /models), so a settings panel can say what to
// do next.
var (
	// ErrListUnsupported: the endpoint has no models listing (404, 405 or 501); enter the
	// model's name by hand.
	ErrListUnsupported = errors.New("this endpoint doesn't list its models")
	// ErrListAuth: the endpoint refused the request (401 or 403): no key, or the wrong one.
	ErrListAuth = errors.New("the endpoint refused the key")
)

// Role of a message in the conversation.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// Message is one entry in the conversation.
type Message struct {
	ImageURL string `json:"-"` // ephemeral, only in the main request
	Role     Role
	Content  string
	// ToolCalls are requested by an assistant message.
	ToolCalls []ToolCall
	// ToolCallID links a tool message to the call it answers.
	ToolCallID string
	// State is opaque provider data of an assistant message (encrypted reasoning, thinking
	// signatures) that must go back unchanged. Send it only to the same StateModel.
	State      json.RawMessage
	StateModel string
	// Tail is engine text the core sends after Content (clock, plan). Adapters never see it:
	// the core folds it into Content when it builds a request.
	Tail string
	// Error marks a tool result that failed, for providers with a field for it.
	Error bool
}

// ToolCall is a model's request to run a tool. Arguments is the raw JSON text
// exactly as the model produced it; it may be invalid JSON.
type ToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// Tool describes a tool offered to the model. Parameters is a JSON Schema object.
type Tool struct {
	Name        string
	Description string
	Parameters  json.RawMessage
}

// EffortPreset is a request-level choice advertised by the model catalog.
type EffortPreset struct {
	Effort string `json:"effort"`
}

type ModelChoice struct {
	InputModalities []string       `json:"input_modalities,omitempty"`
	ID              string         `json:"id"`
	Efforts         []EffortPreset `json:"supported_reasoning_levels"`
	// Window is the context window the endpoint advertises, 0 when it doesn't.
	Window int `json:"context_window,omitempty"`
}

// ReasoningLevels extracts only actual wire values, not descriptions, unknown values
// or Codex-specific orchestration presets such as Ultra.
func (m ModelChoice) ReasoningLevels() []string {
	var out []string
	for _, p := range m.Efforts {
		switch p.Effort {
		case "none", "minimal", "low", "medium", "high", "xhigh", "max":
			if !slices.Contains(out, p.Effort) {
				out = append(out, p.Effort)
			}
		}
	}
	return out
}

// Request is one model call.
type Request struct {
	ReasoningEffort string // blank preserves the configured role behavior
	Model           string
	Messages        []Message
	Tools           []Tool
	MaxTokens       int
	// CacheKey is stable per conversation, for providers that route prompt caching by key.
	CacheKey string
}

// Finish reasons, normalized by every adapter. Anything else is passed through.
const (
	FinishStop    = "stop"
	FinishLength  = "length"     // cut at the output limit: text and tool calls may be incomplete
	FinishTools   = "tool_calls" // the model wants tools run
	FinishRefusal = "refusal"
	// FinishContinue: the provider ended the response but the model's turn is not over.
	FinishContinue = "continue"
)

// ErrorKind says what a failed model call means for the loop.
type ErrorKind string

const (
	ErrRetry    ErrorKind = "retry"    // transport, 5xx, overload, rate limit, broken or idle stream
	ErrOverflow ErrorKind = "overflow" // the request does not fit the context window
	ErrQuota    ErrorKind = "quota"    // the plan or balance is used up; RetryAfter may say until when
	ErrAuth     ErrorKind = "auth"     // sign in again or fix the key
	ErrInvalid  ErrorKind = "invalid"  // the request itself is wrong; retrying cannot help
)

// Error is a classified failure of a model call. Adapters return it for every failure they can
// classify; Partial is text already streamed before the failure.
type Error struct {
	Kind       ErrorKind
	Status     int // HTTP status, 0 when none
	RetryAfter time.Duration
	Partial    string
	// Limit is the context window an overflow error named, 0 when it named none.
	Limit int
	Err   error
}

func (e *Error) Error() string { return e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

// KindOf returns the kind of a model error, "" when it is not classified.
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return ""
}

// Usage is the token count the provider reported. Cached is nil when the
// provider did not report it: unknown, not zero.
type Usage struct {
	Input  int
	Output int
	Cached *int
}

// Response is the complete result of a call, assembled from the stream.
type Response struct {
	Message      Message
	FinishReason string
	// Usage is nil when the provider reported none.
	Usage *Usage
	// Model is the model that answered when it is not the requested one (a configured fallback).
	Model string
}

// EventKind says what a streamed Event carries.
type EventKind int

const (
	// EventText is a piece of assistant text.
	EventText EventKind = iota
	// EventReasoning is a piece of reasoning text, for providers that stream it separately.
	EventReasoning
	// EventToolCallStart announces a tool call by index and name; arguments follow in the Response.
	EventToolCallStart
	// EventRetry says in Text why a call is being sent again and after how long. Nothing of the
	// answer had arrived, so nothing shown so far is taken back.
	EventRetry
)

// Event is one streamed piece of a response, for showing progress as it happens.
type Event struct {
	Kind  EventKind
	Text  string
	Index int    // tool call index, for EventToolCallStart
	Name  string // tool name, for EventToolCallStart
}

// Client makes model calls. onEvent, if not nil, is called from the calling
// goroutine for each streamed piece before Stream returns.
type Client interface {
	Stream(ctx context.Context, req Request, onEvent func(Event)) (*Response, error)
}

// DoAPIRequest confines API credentials and request bodies to the configured
// endpoint. Even a redirect to another port on the same host can carry auth.
func DoAPIRequest(client *http.Client, r *http.Request) (*http.Response, error) {
	c := *client
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c.Do(r)
}

// VisionModel limits image sends to known multimodal IDs. Never infer support
// from an arbitrary compatible endpoint's name or switch models on failure.
func VisionModel(model string) bool {
	switch model {
	case "gpt-4o", "gpt-4o-mini", "gpt-4.1", "gpt-4.1-mini", "gpt-4.1-nano", "gpt-5", "gpt-5-mini", "gpt-5-nano", "gpt-5.1", "gpt-5.2", "gpt-5.3-codex", "gpt-5.4", "gpt-5.4-mini", "gpt-5.5":
		return true
	}
	return false
}
