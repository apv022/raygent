// Package anthropic is a client for Anthropic's Messages API, written with the standard library
// only.
package anthropic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// DefaultBase is Anthropic's own API.
const DefaultBase = "https://api.anthropic.com"

const (
	version = "2026-10-21"
	// oldVersion is for compatible servers that know only the first version.
	oldVersion = "2023-06-01"
	// bindingBeta lets thinking.block_binding be set: thinking that no longer fits an edited
	// history (after compaction, say) is dropped by the API instead of failing the request.
	bindingBeta = "thinking-binding-controls-2026-08-01"
)

// Client calls one Messages API endpoint.
type Client struct {
	BaseURL string // with or without a trailing /v1; default DefaultBase
	APIKey  string // sent as x-api-key when not empty
	// Effort is the default effort: none, minimal, low, medium, high, xhigh or max. Empty leaves
	// it to the model.
	Effort string
	HTTP   *http.Client
	// MaxRetries, Idle and Sleep are llm.Call's; the zero values are its defaults.
	MaxRetries int
	Idle       time.Duration
	Sleep      func(context.Context, time.Duration) error
}

var _ llm.Client = (*Client)(nil)

var quirks llm.Quirks

func (c *Client) base() string {
	b := strings.TrimRight(c.BaseURL, "/")
	if b == "" {
		return DefaultBase
	}
	return strings.TrimSuffix(b, "/v1")
}

func (c *Client) scope(model string) string { return "anthropic|" + c.base() + "|" + model }

func (c *Client) headers(r *http.Request, old bool) {
	v := version
	if old {
		v = oldVersion
	}
	r.Header.Set("anthropic-version", v)
	if c.APIKey != "" {
		r.Header.Set("x-api-key", c.APIKey)
	}
}

// Stream sends req and streams the answer.
func (c *Client) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	req.Messages = llm.Pair(req.Messages, true)
	if req.ReasoningEffort == "" {
		req.ReasoningEffort = c.Effort
	}
	scope := c.scope(req.Model)
	replay := true
	var sent request
	call := llm.Call{HTTP: c.HTTP, Retries: c.MaxRetries, Idle: c.Idle, Sleep: c.Sleep, Secrets: []string{c.APIKey},
		Request: func(ctx context.Context) (*http.Request, error) {
			sent = encode(req, scope, replay)
			body, err := json.Marshal(sent)
			if err != nil {
				return nil, err
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base()+"/v1/messages", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "text/event-stream")
			c.headers(r, quirks.Off(scope, "version"))
			if sent.Thinking != nil && sent.Thinking.Binding != nil {
				r.Header.Set("anthropic-beta", bindingBeta)
			}
			return r, nil
		},
		Read: decode,
		Fix: func(e *llm.Error, body []byte) bool {
			if e.Kind != llm.ErrInvalid {
				return false
			}
			drop := func(field string, sent bool, words ...string) bool {
				if !sent || quirks.Off(scope, field) || !e.Mentions(body, words...) {
					return false
				}
				quirks.Refuse(scope, field)
				return true
			}
			if replay && e.Mentions(body, "signature", "thinking block", "thinking blocks", "`thinking` or `redacted_thinking`") {
				replay = false // this answer goes without the earlier thinking
				return true
			}
			return drop("binding", sent.Thinking != nil && sent.Thinking.Binding != nil, "block_binding", "anthropic-beta", bindingBeta) ||
				drop("version", true, "anthropic-version") ||
				drop("effort", sent.Output != nil, "output_config: extra", "field output_config", "unknown field", "output_config is not") ||
				drop("thinking", sent.Thinking != nil, "thinking") ||
				drop("cache", true, "cache_control")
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

// ---- models ----

var familyPattern = regexp.MustCompile(`claude-(opus|sonnet|haiku|fable|mythos)-(\d+)(?:[-.](\d{1,2})(?:\D|$))?`)

// family reads a model's family and version; ok is false for names it does not know.
func family(model string) (name string, major, minor int, ok bool) {
	m := familyPattern.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return "", 0, 0, false
	}
	major, _ = strconv.Atoi(m[2])
	minor, _ = strconv.Atoi(m[3])
	return m[1], major, minor, true
}

// adaptive reports whether model decides itself how much to think (Claude 4.6 and later, and
// any name not known here).
func adaptive(model string) bool {
	_, major, minor, ok := family(model)
	if !ok {
		return !strings.Contains(strings.ToLower(model), "claude-3") && !strings.Contains(strings.ToLower(model), "claude-2")
	}
	return major > 4 || major == 4 && minor >= 6
}

// canDisable reports whether adaptive thinking can be turned off for model. The others think
// always, and "none" becomes the lowest effort.
func canDisable(model string) bool {
	name, major, minor, ok := family(model)
	if !ok || !adaptive(model) {
		return false
	}
	switch name {
	case "opus", "sonnet":
		return major == 4 || major == 5 && minor == 0
	case "haiku":
		return true
	}
	return false
}

// Efforts are the efforts to offer for model, nil when it has no such setting.
func Efforts(model string) []llm.EffortPreset {
	name, major, minor, ok := family(model)
	if !ok {
		return nil
	}
	var names []string
	if !adaptive(model) {
		if major != 4 || name != "haiku" && minor < 5 {
			return nil
		}
		names = []string{"none", "low", "medium", "high"} // sent as a thinking budget
	} else {
		if canDisable(model) {
			names = append(names, "none")
		}
		names = append(names, "low", "medium", "high")
		if major > 4 || minor >= 7 {
			names = append(names, "xhigh")
		}
		names = append(names, "max")
	}
	var out []llm.EffortPreset
	for _, n := range names {
		out = append(out, llm.EffortPreset{Effort: n})
	}
	return out
}

// maxTokens is the answer limit when none is configured. The API requires one; it only bounds
// an answer and costs nothing unused.
func maxTokens(model string) int {
	_, major, _, ok := family(model)
	switch {
	case ok && adaptive(model):
		return 64_000
	case ok && major == 4:
		return 32_000
	case strings.Contains(strings.ToLower(model), "claude-3"):
		return 4_096
	}
	return 32_000
}

// budgets are the thinking tokens for models that take a budget instead of an effort.
var budgets = map[string]int{"low": 4_096, "medium": 10_000, "high": 20_000, "xhigh": 28_000, "max": 28_000}

// Models lists the models the key can use, with their context windows.
func (c *Client) Models(ctx context.Context) ([]llm.ModelChoice, error) {
	var out []llm.ModelChoice
	after := ""
	for range 10 {
		var page struct {
			Data []struct {
				ID     string `json:"id"`
				Window int    `json:"max_input_tokens"`
			} `json:"data"`
			More bool   `json:"has_more"`
			Last string `json:"last_id"`
		}
		q := "?limit=1000"
		if after != "" {
			q += "&after_id=" + after
		}
		if err := llm.GetModels(ctx, c.HTTP, c.base()+"/v1/models"+q, func(r *http.Request) { c.headers(r, false) }, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Data {
			out = append(out, llm.ModelChoice{ID: m.ID, Efforts: Efforts(m.ID), Window: m.Window})
		}
		if !page.More || !plainID.MatchString(page.Last) {
			break
		}
		after = page.Last
	}
	return out, nil
}

var plainID = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// ---- wire ----

type cacheControl struct {
	Type string `json:"type"`
}

var ephemeral = &cacheControl{"ephemeral"}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Cache     *cacheControl   `json:"cache_control,omitempty"`
	raw       json.RawMessage // a thinking block, sent back unchanged
}

func (b block) MarshalJSON() ([]byte, error) {
	if b.raw != nil {
		return b.raw, nil
	}
	type plain block
	return json.Marshal(plain(b))
}

type message struct {
	Role    string  `json:"role"`
	Content []block `json:"content"`
}

type tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
	Cache       *cacheControl   `json:"cache_control,omitempty"`
}

type thinking struct {
	Type    string   `json:"type"`
	Display string   `json:"display,omitempty"`
	Budget  int      `json:"budget_tokens,omitempty"`
	Binding *binding `json:"block_binding,omitempty"`
}

type binding struct {
	Mismatch string `json:"prefix_mismatch_behavior"`
}

type outputConfig struct {
	Effort string `json:"effort"`
}

type request struct {
	Model     string        `json:"model"`
	MaxTokens int           `json:"max_tokens"`
	Stream    bool          `json:"stream"`
	System    []block       `json:"system,omitempty"`
	Tools     []tool        `json:"tools,omitempty"`
	Messages  []message     `json:"messages"`
	Thinking  *thinking     `json:"thinking,omitempty"`
	Output    *outputConfig `json:"output_config,omitempty"`
}

// stateItem is one block of an answer, in order (llm.Message.State). Text and calls are only
// pointed at: they live in the message itself.
type stateItem struct {
	Raw  json.RawMessage `json:"raw,omitempty"` // thinking or redacted_thinking, with its signature
	From int             `json:"from,omitempty"`
	To   int             `json:"to,omitempty"`
	Call int             `json:"call,omitempty"` // 1 is the first tool call
}

func encode(req llm.Request, scope string, replay bool) request {
	w := request{Model: req.Model, MaxTokens: req.MaxTokens, Stream: true, Messages: []message{}}
	if w.MaxTokens <= 0 {
		w.MaxTokens = maxTokens(req.Model)
	}
	w.think(req, scope)
	replay = replay && w.Thinking != nil && w.Thinking.Type != "disabled"

	add := func(role string, bs ...block) {
		if len(bs) == 0 {
			return
		}
		if n := len(w.Messages); n > 0 && w.Messages[n-1].Role == role {
			w.Messages[n-1].Content = append(w.Messages[n-1].Content, bs...)
			return
		}
		w.Messages = append(w.Messages, message{Role: role, Content: bs})
	}
	text := func(role, s string) {
		if strings.TrimSpace(s) != "" { // the API refuses blank text
			add(role, block{Type: "text", Text: s})
		}
	}
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleSystem:
			if len(w.Messages) > 0 {
				text("user", m.Content)
			} else if strings.TrimSpace(m.Content) != "" {
				w.System = append(w.System, block{Type: "text", Text: m.Content})
			}
		case llm.RoleTool:
			add("user", block{Type: "tool_result", ToolUseID: m.ToolCallID, Content: m.Content, IsError: m.Error})
		case llm.RoleAssistant:
			if len(w.Messages) == 0 && len(m.ToolCalls) == 0 {
				text("user", m.Content) // the conversation must start with the user (a summary, say)
				continue
			}
			if len(w.Messages) == 0 {
				text("user", "Continue the work below.")
			}
			if replay {
				if bs := replayBlocks(m, scope); bs != nil {
					add("assistant", bs...)
					continue
				}
			}
			// The end of an assistant turn may not be white space.
			text("assistant", strings.TrimRight(m.Content, " \t\r\n"))
			for _, tc := range m.ToolCalls {
				add("assistant", block{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: json.RawMessage(tc.Arguments)})
			}
		default:
			text("user", m.Content)
		}
	}
	if n := len(w.Messages); n == 0 || w.Messages[n-1].Role == "assistant" {
		// No model continues an assistant turn; ask in words.
		text("user", "Continue.")
	}
	for _, t := range req.Tools {
		p := t.Parameters
		if len(p) == 0 {
			p = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		w.Tools = append(w.Tools, tool{Name: t.Name, Description: t.Description, InputSchema: p})
	}
	if !quirks.Off(scope, "cache") {
		w.markCache()
	}
	return w
}

// think sets the thinking and effort fields for req's effort.
func (w *request) think(req llm.Request, scope string) {
	if quirks.Off(scope, "thinking") {
		return
	}
	effort := req.ReasoningEffort
	if !adaptive(req.Model) {
		if b := budgets[effort]; b > 0 && w.MaxTokens > 2048 && Efforts(req.Model) != nil {
			w.Thinking = &thinking{Type: "enabled", Budget: min(b, w.MaxTokens-1024)}
		}
		return
	}
	if effort == "none" && canDisable(req.Model) {
		w.Thinking = &thinking{Type: "disabled"}
		return
	}
	w.Thinking = &thinking{Type: "adaptive", Display: "summarized"}
	if !quirks.Off(scope, "binding") {
		w.Thinking.Binding = &binding{"drop_block"}
	}
	switch effort {
	case "none", "minimal":
		effort = "low"
	case "xhigh":
		if _, major, minor, ok := family(req.Model); ok && major == 4 && minor < 7 {
			effort = "high"
		}
	}
	if effort != "" && !quirks.Off(scope, "effort") {
		w.Output = &outputConfig{effort}
	}
}

// markCache puts the four breakpoints the API allows: the end of the tools, of the system text,
// of the last message, and of the user message before it, which the previous request ended with.
func (w *request) markCache() {
	if n := len(w.Tools); n > 0 {
		w.Tools[n-1].Cache = ephemeral
	}
	if n := len(w.System); n > 0 {
		w.System[n-1].Cache = ephemeral
	}
	left := 2
	for i := len(w.Messages) - 1; i >= 0 && left > 0; i-- {
		m := w.Messages[i]
		if m.Role == "user" {
			m.Content[len(m.Content)-1].Cache = ephemeral
			left--
		}
	}
}

// replayBlocks rebuilds an answer's own blocks, or returns nil when its text or calls are no
// longer what they were made with.
func replayBlocks(m llm.Message, scope string) []block {
	var st []stateItem
	if !llm.OpenState(m, scope, &st) {
		return nil
	}
	var out []block
	text, calls := 0, 0
	for _, s := range st {
		switch {
		case len(s.Raw) > 0:
			out = append(out, block{raw: s.Raw})
		case s.Call > 0:
			if s.Call > len(m.ToolCalls) {
				return nil
			}
			calls++
			tc := m.ToolCalls[s.Call-1]
			out = append(out, block{Type: "tool_use", ID: tc.ID, Name: tc.Name, Input: json.RawMessage(tc.Arguments)})
		default:
			if s.From > s.To || s.To > len(m.Content) {
				return nil
			}
			text = s.To
			out = append(out, block{Type: "text", Text: m.Content[s.From:s.To]})
		}
	}
	if text != len(m.Content) || calls != len(m.ToolCalls) {
		return nil
	}
	return out
}

type usage struct {
	Input      *int `json:"input_tokens"`
	Output     *int `json:"output_tokens"`
	CacheRead  *int `json:"cache_read_input_tokens"`
	CacheWrite *int `json:"cache_creation_input_tokens"`
}

// merge keeps the last count reported for each field: some servers leave fields out of the
// final event.
func (u *usage) merge(n usage) {
	for _, p := range [][2]**int{{&u.Input, &n.Input}, {&u.Output, &n.Output}, {&u.CacheRead, &n.CacheRead}, {&u.CacheWrite, &n.CacheWrite}} {
		if *p[1] != nil {
			*p[0] = *p[1]
		}
	}
}

func (u usage) total() *llm.Usage {
	if u.Input == nil && u.Output == nil {
		return nil
	}
	n := func(p *int) int {
		if p == nil {
			return 0
		}
		return *p
	}
	// input_tokens leaves out what the cache took part in; llm.Usage counts all of it.
	return &llm.Usage{Input: n(u.Input) + n(u.CacheRead) + n(u.CacheWrite), Output: n(u.Output), Cached: u.CacheRead}
}

type event struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		Usage usage `json:"usage"`
	} `json:"message"`
	Block *struct {
		Type      string          `json:"type"`
		Text      string          `json:"text"`
		Thinking  string          `json:"thinking"`
		Signature string          `json:"signature"`
		Data      string          `json:"data"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Input     json.RawMessage `json:"input"`
	} `json:"content_block"`
	Delta *struct {
		Type       string `json:"type"`
		Text       string `json:"text"`
		Thinking   string `json:"thinking"`
		Signature  string `json:"signature"`
		JSON       string `json:"partial_json"`
		StopReason string `json:"stop_reason"`
	} `json:"delta"`
	Usage *usage `json:"usage"`
}

type open struct {
	kind      string
	from, to  int
	thinking  strings.Builder
	signature string
	data      string
	call      llm.ToolCall
	start     string // input sent whole with the block's start
}

func decode(r io.Reader, emit func(llm.Event)) (*llm.Response, error) {
	var (
		text    strings.Builder
		blocks  = map[int]*open{}
		order   []*open
		calls   int
		use     usage
		stop    string
		stopped bool
	)
	say := func(b *open, s string) {
		if s == "" {
			return
		}
		if b.from < 0 {
			// Text after a tool call or thinking is a new paragraph.
			if text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
				text.WriteString("\n\n")
				emit(llm.Event{Kind: llm.EventText, Text: "\n\n"})
			}
			b.from = text.Len()
		}
		text.WriteString(s)
		b.to = text.Len()
		emit(llm.Event{Kind: llm.EventText, Text: s})
	}
	think := func(b *open, s string) {
		if s != "" {
			b.thinking.WriteString(s)
			emit(llm.Event{Kind: llm.EventReasoning, Text: s})
		}
	}
	err := llm.ReadSSE(r, func(name, data string) error {
		var e event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return &llm.Error{Kind: llm.ErrRetry, Err: fmt.Errorf("the model's stream held a broken event: %w", err)}
		}
		if e.Type == "" {
			e.Type = name
		}
		switch e.Type {
		case "error":
			return llm.Classify(0, nil, []byte(data))
		case "message_start":
			if e.Message != nil {
				use.merge(e.Message.Usage)
			}
		case "content_block_start":
			if e.Block == nil {
				return nil
			}
			b := &open{kind: e.Block.Type, from: -1, signature: e.Block.Signature, data: e.Block.Data}
			blocks[e.Index], order = b, append(order, b)
			switch b.kind {
			case "text":
				say(b, e.Block.Text)
			case "thinking":
				think(b, e.Block.Thinking)
			case "tool_use":
				b.call = llm.ToolCall{ID: e.Block.ID, Name: e.Block.Name}
				if in := string(e.Block.Input); in != "" && in != "null" && in != "{}" {
					b.start = in
				}
				emit(llm.Event{Kind: llm.EventToolCallStart, Index: calls, Name: b.call.Name})
				calls++
			}
		case "content_block_delta":
			b := blocks[e.Index]
			if b == nil || e.Delta == nil {
				return nil
			}
			switch e.Delta.Type {
			case "text_delta":
				say(b, e.Delta.Text)
			case "thinking_delta":
				think(b, e.Delta.Thinking)
			case "signature_delta":
				b.signature += e.Delta.Signature
			case "input_json_delta":
				b.call.Arguments += e.Delta.JSON
			}
		case "message_delta":
			if e.Usage != nil {
				use.merge(*e.Usage)
			}
			if e.Delta != nil && e.Delta.StopReason != "" {
				stop = e.Delta.StopReason
			}
		case "message_stop":
			stopped = true
			return llm.ErrStreamDone
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if !stopped || stop == "" {
		return nil, llm.ErrTruncated
	}

	out := &llm.Response{Usage: use.total(), Message: llm.Message{Role: llm.RoleAssistant, Content: text.String()}}
	switch stop {
	case "end_turn", "stop_sequence":
		out.FinishReason = llm.FinishStop
	case "tool_use":
		out.FinishReason = llm.FinishTools
	case "max_tokens":
		out.FinishReason = llm.FinishLength
	case "pause_turn":
		out.FinishReason = llm.FinishContinue
	case "refusal":
		out.FinishReason = llm.FinishRefusal
	case "model_context_window_exceeded":
		if len(order) == 0 || text.Len() == 0 && calls == 0 {
			return nil, &llm.Error{Kind: llm.ErrOverflow, Err: errors.New("the conversation fills the model's context window")}
		}
		out.FinishReason = llm.FinishLength
	case "schema_enforcement_failed":
		return nil, &llm.Error{Kind: llm.ErrRetry, Err: errors.New("the model's tool call did not match its schema")}
	default:
		out.FinishReason = stop
	}

	var (
		list []llm.ToolCall
		st   []stateItem
		keep bool
	)
	for _, b := range order {
		switch b.kind {
		case "text":
			if b.from >= 0 {
				st = append(st, stateItem{From: b.from, To: b.to})
			}
		case "tool_use":
			if b.call.Arguments == "" {
				b.call.Arguments = b.start
			}
			list = append(list, b.call)
			st = append(st, stateItem{Call: len(list)})
		case "thinking":
			if b.signature != "" {
				raw, _ := json.Marshal(struct {
					Type      string `json:"type"`
					Thinking  string `json:"thinking"`
					Signature string `json:"signature"`
				}{"thinking", b.thinking.String(), b.signature})
				st, keep = append(st, stateItem{Raw: raw}), true
			}
		case "redacted_thinking":
			raw, _ := json.Marshal(struct {
				Type string `json:"type"`
				Data string `json:"data"`
			}{"redacted_thinking", b.data})
			st, keep = append(st, stateItem{Raw: raw}), true
		}
	}
	if out.FinishReason == llm.FinishRefusal {
		return out, nil // a declined answer may be cut anywhere: none of its calls count
	}
	out.Message.ToolCalls = llm.FinishCalls(list, out.FinishReason)
	if keep && len(out.Message.ToolCalls) == len(list) {
		out.Message.State, _ = json.Marshal(st)
	}
	return out, nil
}
