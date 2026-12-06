// Package llm holds Raygent's provider-neutral message types and the client
// interface. Provider adapters convert to and from these types (spec section 11).
package llm

import (
	"context"
	"encoding/json"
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
	Role    Role
	Content string
	// ToolCalls are requested by an assistant message.
	ToolCalls []ToolCall
	// ToolCallID links a tool message to the call it answers.
	ToolCallID string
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

// Request is one model call.
type Request struct {
	Model     string
	Messages  []Message
	Tools     []Tool
	MaxTokens int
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
