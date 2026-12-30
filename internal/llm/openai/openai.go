// Package openai is a chat-completions client for OpenAI-compatible endpoints,
// written with the standard library only.
//
// Servers differ in how they stream tool calls: some send each call's arguments
// across many chunks keyed by index, some send a whole call in one chunk, some
// omit the index. The assembler below accepts all of these.
package openai

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// Client calls one OpenAI-compatible endpoint.
type Client struct {
	// BaseURL ends before /chat/completions, e.g. https://api.openai.com/v1.
	BaseURL string
	// APIKey is sent as a bearer token when not empty.
	APIKey string
	// StreamUsage asks for usage in the final chunk (stream_options.include_usage).
	StreamUsage bool
	// HTTP is the client used for requests; nil means a default with no overall
	// timeout, since a stream may legitimately run for minutes.
	HTTP *http.Client
	// MaxRetries is how often a call is sent again before any output arrives. Zero means
	// llm.DefaultRetries, a negative number none.
	MaxRetries int
	// Idle is how long the stream may be silent; zero means llm.DefaultIdle.
	Idle time.Duration
	// Sleep waits between retries; nil means a context-aware time.Sleep. Tests replace it.
	Sleep func(ctx context.Context, d time.Duration) error
	// ReasoningEffort is sent as reasoning_effort when set. See Client.effort for GPT-6 Luna.
	ReasoningEffort string
}

// CompatError is a request this endpoint can't take, found before anything was sent.
type CompatError struct{ Message string }

func (e *CompatError) Error() string { return e.Message }

// luna reports whether model is OpenAI's GPT-6 Luna on OpenAI's own endpoint. Its Chat
// Completions route takes tools only with reasoning_effort "none"; other OpenAI-compatible
// providers never get that setting from here.
func (c *Client) luna(model string) bool {
	if c.host() != "api.openai.com" {
		return false
	}
	m := strings.ToLower(model)
	return strings.HasPrefix(m, "gpt-6-luna") || strings.HasPrefix(m, "gpt-6.0-luna")
}

// effort is the reasoning_effort to send, or a CompatError for a combination this endpoint
// refuses (it would answer 400).
func (c *Client) effort(req llm.Request) (string, error) {
	effort := req.ReasoningEffort
	if effort == "" {
		effort = c.ReasoningEffort
	}
	if len(req.Tools) == 0 || !c.luna(req.Model) {
		return effort, nil
	}
	switch effort {
	case "", "none":
		return "none", nil
	}
	return "", &CompatError{Message: fmt.Sprintf(`%s can't combine reasoning (reasoning_effort = %q) with tools on Chat Completions: `+
		`set api = "responses" for this model's role to keep both, or reasoning_effort = "none". Nothing was sent.`, req.Model, effort)}
}

// AllowsReasoningEffort reports the known transport restriction for agent turns with tools.
func (c *Client) AllowsReasoningEffort(model, effort string) bool {
	return !c.luna(model) || effort == "none"
}

var _ llm.Client = (*Client)(nil)

// APIError is a refusal from the server; see llm.Error for what it means.
type APIError = llm.APIError

// ErrTruncated means the stream ended before the server said it was done.
var ErrTruncated = llm.ErrTruncated

const reasoningHint = `In Settings, choose Responses for this API model on the selected runner (api = "responses"). Use reasoning_effort = "none" only if the model supports it`

// quirks are optional fields an endpoint turned out to refuse.
var quirks llm.Quirks

// scope says where an answer came from, for replaying its reasoning only there.
func (c *Client) scope(model string) string { return "chat|" + c.endpoint() + "|" + model }

func (c *Client) endpoint() string { return strings.TrimRight(c.BaseURL, "/") }

func (c *Client) host() string {
	u, err := url.Parse(c.BaseURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// Stream sends req and streams the answer.
func (c *Client) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	effort, err := c.effort(req)
	if err != nil {
		return nil, err
	}
	req.Messages = llm.Pair(req.Messages, false)
	scope, quirk := c.scope(req.Model), c.endpoint()+"|"+req.Model
	call := llm.Call{HTTP: c.HTTP, Retries: c.MaxRetries, Idle: c.Idle, Sleep: c.Sleep, Secrets: []string{c.APIKey},
		Request: func(ctx context.Context) (*http.Request, error) {
			w := c.encode(req)
			w.ReasoningEffort = effort
			body, err := json.Marshal(w)
			if err != nil {
				return nil, err
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint()+"/chat/completions", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "text/event-stream")
			if c.APIKey != "" {
				r.Header.Set("Authorization", "Bearer "+c.APIKey)
			}
			return r, nil
		},
		Read: func(body io.Reader, emit func(llm.Event)) (*llm.Response, error) {
			return decodeStream(body, emit)
		},
		Refine: func(e *llm.Error, body []byte) {
			var api *APIError
			if errors.As(e, &api) && e.Kind == llm.ErrInvalid && e.Mentions(body, "reasoning") {
				api.Hint = reasoningHint
			}
		},
		// A field this endpoint refuses is left out from now on. The owner's own choices (the
		// effort, the model) never are: those refusals are reported.
		Fix: func(e *llm.Error, body []byte) bool {
			drop := func(field string, sent bool, words ...string) bool {
				if !sent || quirks.Off(quirk, field) || e.Kind != llm.ErrInvalid || !e.Mentions(body, words...) {
					return false
				}
				quirks.Refuse(quirk, field)
				return true
			}
			w := c.encode(req)
			return drop("max_tokens", w.MaxTokens != 0, "max_completion_tokens") ||
				drop("max_completion_tokens", w.MaxCompletionTokens != 0, "max_completion_tokens") ||
				drop("usage", w.StreamOptions != nil, "stream_options", "include_usage") ||
				drop("cache_key", w.PromptCacheKey != "", "prompt_cache_key") ||
				drop("replay", replays(w), "reasoning_content", "reasoning_details", "extra_content", "'reasoning'", `"reasoning"`, "property reasoning")
		},
	}
	resp, err := call.Do(ctx, onEvent)
	if err != nil {
		return nil, err
	}
	if raw := resp.Message.State; raw != nil {
		llm.SealState(&resp.Message, scope, req.Model, raw)
	}
	return resp, nil
}

func replays(w wireRequest) bool {
	for _, m := range w.Messages {
		if m.ReasoningContent != nil || m.Reasoning != nil || m.ReasoningDetails != nil {
			return true
		}
		for _, tc := range m.ToolCalls {
			if tc.Extra != nil {
				return true
			}
		}
	}
	return false
}

// Wire types.

type wireRequest struct {
	Model     string        `json:"model"`
	Messages  []wireMessage `json:"messages"`
	Tools     []wireTool    `json:"tools,omitempty"`
	MaxTokens int           `json:"max_tokens,omitempty"`
	// MaxCompletionTokens replaces max_tokens for endpoints that ask for it.
	MaxCompletionTokens int `json:"max_completion_tokens,omitempty"`
	// PromptCacheKey keeps a conversation on servers that hold its cached prefix.
	PromptCacheKey string         `json:"prompt_cache_key,omitempty"`
	Stream         bool           `json:"stream"`
	StreamOptions  *streamOptions `json:"stream_options,omitempty"`
	// ReasoningEffort is OpenAI's reasoning_effort; omitted unless set.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    any            `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
	// What the endpoint sent as reasoning goes back to it in the field it used.
	ReasoningContent *string         `json:"reasoning_content,omitempty"`
	Reasoning        *string         `json:"reasoning,omitempty"`
	ReasoningDetails json.RawMessage `json:"reasoning_details,omitempty"`
}

// state is what an answer's reasoning needs to be replayed (llm.Message.State).
type state struct {
	ReasoningContent string            `json:"reasoning_content,omitempty"`
	Reasoning        string            `json:"reasoning,omitempty"`
	Details          []json.RawMessage `json:"details,omitempty"`
	// Extra is each call's extra_content (Gemini's thought signatures), by position.
	Extra []json.RawMessage `json:"extra,omitempty"`
}

type wireToolCall struct {
	Index    *int         `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function wireFunction `json:"function"`
	// Extra is Google's extra_content, which holds the thought signature its models need back.
	Extra json.RawMessage `json:"extra_content,omitempty"`
}

type wireFunction struct {
	Name      string    `json:"name,omitempty"`
	Arguments arguments `json:"arguments"`
}

// arguments is a JSON string, or from some local servers the object itself.
type arguments string

func (a *arguments) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*a = arguments(s)
		return nil
	}
	if string(b) != "null" {
		*a = arguments(b)
	}
	return nil
}

type wireTool struct {
	Type     string           `json:"type"`
	Function wireToolFunction `json:"function"`
}

type wireToolFunction struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

func (c *Client) encode(req llm.Request) wireRequest {
	w := wireRequest{Model: req.Model, MaxTokens: req.MaxTokens, Stream: true}
	quirk, scope := c.endpoint()+"|"+req.Model, c.scope(req.Model)
	official, mistral := c.host() == "api.openai.com", strings.HasSuffix(c.host(), ".mistral.ai")
	if official || quirks.Off(quirk, "max_tokens") {
		w.MaxTokens, w.MaxCompletionTokens = 0, w.MaxTokens
		if quirks.Off(quirk, "max_completion_tokens") {
			w.MaxTokens, w.MaxCompletionTokens = w.MaxCompletionTokens, 0
		}
	}
	if official && !quirks.Off(quirk, "cache_key") {
		w.PromptCacheKey = llm.CacheKey(req.CacheKey)
	}
	if c.StreamUsage && !quirks.Off(quirk, "usage") {
		w.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	for _, m := range req.Messages {
		wm := wireMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		if mistral && wm.ToolCallID != "" {
			wm.ToolCallID = mistralID(wm.ToolCallID)
		}
		var st state
		if !quirks.Off(quirk, "replay") && llm.OpenState(m, scope, &st) {
			switch {
			case len(st.Details) > 0:
				wm.ReasoningDetails, _ = json.Marshal(st.Details)
			case st.ReasoningContent != "":
				wm.ReasoningContent = &st.ReasoningContent
			case st.Reasoning != "":
				wm.Reasoning = &st.Reasoning
			}
		}
		// An assistant message with only tool calls sends null content; every other
		// message sends a string, even an empty one.
		if m.Content != "" || len(m.ToolCalls) == 0 {
			content := m.Content
			wm.Content = &content
			if m.Role == llm.RoleUser && m.ImageURL != "" {
				wm.Content = []any{map[string]string{"type": "text", "text": content}, map[string]any{"type": "image_url", "image_url": map[string]string{"url": m.ImageURL}}}
			}
		}
		for i, tc := range m.ToolCalls {
			wc := wireToolCall{ID: tc.ID, Type: "function", Function: wireFunction{Name: tc.Name, Arguments: arguments(tc.Arguments)}}
			if mistral {
				wc.ID = mistralID(tc.ID)
			}
			if i < len(st.Extra) && string(st.Extra[i]) != "null" {
				wc.Extra = st.Extra[i]
			}
			wm.ToolCalls = append(wm.ToolCalls, wc)
		}
		w.Messages = append(w.Messages, wm)
	}
	for _, t := range req.Tools {
		params := t.Parameters
		if len(params) == 0 {
			params = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		w.Tools = append(w.Tools, wireTool{Type: "function", Function: wireToolFunction{
			Name: t.Name, Description: t.Description, Parameters: params,
		}})
	}
	return w
}

// mistralID is a call id in the one form Mistral takes: nine letters or digits.
func mistralID(id string) string {
	if len(id) == 9 && !strings.ContainsAny(id, "_-") {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:])[:9]
}

type chunk struct {
	Choices []struct {
		Delta   wireDelta `json:"delta"`
		Message wireDelta `json:"message"` // a server that ignores stream sends the whole answer
		// FinishReason is null until the last chunk.
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens *int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CacheHit *int `json:"prompt_cache_hit_tokens"` // DeepSeek
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

type wireDelta struct {
	Content          text              `json:"content"`
	ReasoningContent string            `json:"reasoning_content"`
	Reasoning        text              `json:"reasoning"`
	ReasoningDetails []json.RawMessage `json:"reasoning_details"`
	Refusal          string            `json:"refusal"`
	ToolCalls        []wireToolCall    `json:"tool_calls"`
}

// text is a string, or a list of parts whose text is joined (Mistral's reasoning models).
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil {
		*t = text(s)
		return nil
	}
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(b, &parts) == nil {
		for _, p := range parts {
			*t += text(p.Text)
		}
	}
	return nil
}

// finishReason maps what servers send to llm.Finish*.
func finishReason(r string, calls int) string {
	switch strings.ToLower(r) {
	case "length", "max_tokens", "model_length":
		return llm.FinishLength
	case "content_filter", "refusal", "safety":
		return llm.FinishRefusal
	case "stop", "tool_calls", "function_call", "tool_use", "end_turn", "eos", "eos_token", "stop_sequence", "":
		if calls > 0 {
			return llm.FinishTools
		}
		return llm.FinishStop
	}
	return r
}

// decodeStream reads server-sent events until [DONE] or EOF.
func decodeStream(r io.Reader, onEvent func(llm.Event)) (*llm.Response, error) {
	emit := func(e llm.Event) {
		if onEvent != nil {
			onEvent(e)
		}
	}
	var (
		content strings.Builder
		calls   toolCalls
		out     llm.Response
		st      state
		finish  string
		done    bool
	)
	err := llm.ReadSSE(r, func(_, data string) error {
		if strings.TrimSpace(data) == "[DONE]" {
			done = true
			return llm.ErrStreamDone
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return &llm.Error{Kind: llm.ErrRetry, Err: fmt.Errorf("the model's stream held a broken chunk: %w", err)}
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			return llm.Classify(0, nil, []byte(data))
		}
		if u := ch.Usage; u != nil {
			out.Usage = &llm.Usage{Input: u.PromptTokens, Output: u.CompletionTokens, Cached: u.CacheHit}
			if d := u.PromptTokensDetails; d != nil && d.CachedTokens != nil {
				out.Usage.Cached = d.CachedTokens
			}
		}
		if len(ch.Choices) == 0 {
			return nil
		}
		choice := ch.Choices[0]
		for _, d := range []wireDelta{choice.Delta, choice.Message} {
			if s := string(d.Content) + d.Refusal; s != "" {
				content.WriteString(s)
				emit(llm.Event{Kind: llm.EventText, Text: s})
			}
			st.ReasoningContent += d.ReasoningContent
			st.Reasoning += string(d.Reasoning)
			st.Details = append(st.Details, d.ReasoningDetails...)
			if s := cmp.Or(d.ReasoningContent, string(d.Reasoning)); s != "" {
				emit(llm.Event{Kind: llm.EventReasoning, Text: s})
			}
			for _, tc := range d.ToolCalls {
				if idx, isNew := calls.add(tc); isNew {
					emit(llm.Event{Kind: llm.EventToolCallStart, Index: idx, Name: calls.list[idx].Name})
				}
			}
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			finish, done = *choice.FinishReason, true
		}
		return nil
	})
	var e *llm.Error
	if err != nil && (finish == "" || errors.As(err, &e)) {
		return nil, err // after the finish reason only usage can be missing
	}
	if !done {
		return nil, ErrTruncated
	}
	if finish == "error" {
		return nil, &llm.Error{Kind: llm.ErrRetry, Err: errors.New("the model's provider failed during its answer")}
	}
	out.FinishReason = finishReason(finish, len(calls.list))
	out.Message = llm.Message{Role: llm.RoleAssistant, Content: content.String(), ToolCalls: llm.FinishCalls(calls.list, out.FinishReason)}
	if len(out.Message.ToolCalls) == len(calls.extra) {
		for _, x := range calls.extra {
			if x != nil {
				st.Extra = calls.extra
			}
		}
	}
	if st.ReasoningContent != "" || st.Reasoning != "" || len(st.Details) > 0 || len(st.Extra) > 0 {
		st.Details = mergeDetails(st.Details)
		out.Message.State, _ = json.Marshal(st)
	}
	return &out, nil
}

// mergeDetails joins streamed pieces of the same reasoning_details entry (OpenRouter): entries
// with one index and type are one block whose text grew.
func mergeDetails(in []json.RawMessage) []json.RawMessage {
	var out []json.RawMessage
	var last map[string]any
	flush := func() {
		if last != nil {
			b, _ := json.Marshal(last)
			out = append(out, b)
		}
	}
	for _, raw := range in {
		var m map[string]any
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		if last == nil || last["index"] != m["index"] || last["type"] != m["type"] || m["index"] == nil {
			flush()
			last = m
			continue
		}
		for k, v := range m {
			old, isText := last[k].(string)
			piece, ok := v.(string)
			if ok && isText && (k == "text" || k == "summary" || k == "data") {
				last[k] = old + piece
			} else if v != nil {
				last[k] = v
			}
		}
	}
	flush()
	return out
}

// toolCalls assembles streamed tool-call fragments into whole calls.
type toolCalls struct {
	list  []llm.ToolCall
	extra []json.RawMessage
	at    map[int]int // the server's index → position in list
}

// add merges one fragment and returns the call's position and whether it is new. Servers differ:
// some key fragments by index, some by id, some by neither, some give every parallel call
// index 0, and some repeat a finished call.
func (c *toolCalls) add(f wireToolCall) (int, bool) {
	idx := -1
	if f.ID != "" {
		for i, tc := range c.list {
			if tc.ID == f.ID {
				idx = i
			}
		}
	}
	if idx < 0 && f.Index != nil {
		if i, ok := c.at[*f.Index]; ok && (f.ID == "" || c.list[i].ID == "") {
			idx = i
		}
	}
	if idx < 0 && f.Index == nil && f.ID == "" && len(c.list) > 0 {
		last := len(c.list) - 1
		// Neither index nor id: more of the last call, unless it names a tool again and the
		// last call is already whole.
		if f.Function.Name == "" || !json.Valid([]byte(c.list[last].Arguments)) {
			idx = last
		}
	}
	isNew := idx < 0
	if isNew {
		idx = len(c.list)
		c.list = append(c.list, llm.ToolCall{})
		c.extra = append(c.extra, nil)
	}
	if f.Index != nil {
		if c.at == nil {
			c.at = map[int]int{}
		}
		c.at[*f.Index] = idx
	}
	tc := &c.list[idx]
	if f.ID != "" {
		tc.ID = f.ID
	}
	if f.Function.Name != "" && tc.Name == "" {
		tc.Name = f.Function.Name
	}
	if len(f.Extra) > 0 && string(f.Extra) != "null" {
		c.extra[idx] = f.Extra
	}
	args := string(f.Function.Arguments)
	if args != "" && args == tc.Arguments && json.Valid([]byte(args)) && strings.HasPrefix(args, "{") {
		return idx, isNew // the finished call once more
	}
	tc.Arguments += args
	return idx, isNew
}

func (c *Client) PictureScope(model string) string {
	return c.scope(model)
}
