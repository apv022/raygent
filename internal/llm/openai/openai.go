// Package openai is a chat-completions client for OpenAI-compatible endpoints,
// written with the standard library only.
//
// Servers differ in how they stream tool calls: some send each call's arguments
// across many chunks keyed by index, some send a whole call in one chunk, some
// omit the index. The assembler below accepts all of these.
package openai

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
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
	// MaxRetries is how often a request is retried on 429 and 5xx before any
	// output arrives. Zero means 3.
	MaxRetries int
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
	u, err := url.Parse(c.BaseURL)
	if err != nil || !strings.EqualFold(u.Hostname(), "api.openai.com") {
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

// APIError is a non-2xx answer from the server.
type APIError struct {
	Status int
	Body   string
}

func (e *APIError) Error() string {
	msg := fmt.Sprintf("model endpoint returned %d: %s", e.Status, e.Body)
	if e.Status == http.StatusBadRequest && strings.Contains(e.Body, "reasoning") {
		msg += ` (In Settings, choose Responses for this API model on the selected runner (api = "responses"). Use reasoning_effort = "none" only if the model supports it)`
	}
	return msg
}

// Retryable reports whether the request may succeed if sent again.
func (e *APIError) Retryable() bool {
	return e.Status == http.StatusTooManyRequests || e.Status >= 500
}

const maxErrorBody = 4 << 10

// Stream sends req and streams the answer.
func (c *Client) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	effort, err := c.effort(req)
	if err != nil {
		return nil, err
	}
	w := c.encode(req)
	w.ReasoningEffort = effort
	body, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	resp, err := c.send(ctx, body)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return decodeStream(resp.Body, onEvent)
}

func (c *Client) send(ctx context.Context, body []byte) (*http.Response, error) {
	retries := c.MaxRetries
	if retries == 0 {
		retries = 3
	}
	sleep := c.Sleep
	if sleep == nil {
		sleep = sleepCtx
	}
	hc := c.HTTP
	if hc == nil {
		hc = http.DefaultClient
	}
	url := strings.TrimRight(c.BaseURL, "/") + "/chat/completions"
	for attempt := 0; ; attempt++ {
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("Accept", "text/event-stream")
		if c.APIKey != "" {
			httpReq.Header.Set("Authorization", "Bearer "+c.APIKey)
		}
		resp, err := llm.DoAPIRequest(hc, httpReq)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode/100 == 2 {
			return resp, nil
		}
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		resp.Body.Close()
		apiErr := &APIError{Status: resp.StatusCode, Body: strings.TrimSpace(string(msg))}
		if !apiErr.Retryable() || attempt >= retries {
			return nil, apiErr
		}
		if err := sleep(ctx, backoff(attempt, resp.Header.Get("Retry-After"))); err != nil {
			return nil, err
		}
	}
}

// backoff honours Retry-After in seconds, capped at a minute, else 1s, 2s, 4s...
func backoff(attempt int, retryAfter string) time.Duration {
	if s, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && s >= 0 {
		return min(time.Duration(s)*time.Second, time.Minute)
	}
	return min(time.Second<<attempt, 30*time.Second)
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Wire types.

type wireRequest struct {
	Model         string         `json:"model"`
	Messages      []wireMessage  `json:"messages"`
	Tools         []wireTool     `json:"tools,omitempty"`
	MaxTokens     int            `json:"max_tokens,omitempty"`
	Stream        bool           `json:"stream"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
	// ReasoningEffort is OpenAI's reasoning_effort; omitted unless set.
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireMessage struct {
	Role       string         `json:"role"`
	Content    *string        `json:"content"`
	ToolCalls  []wireToolCall `json:"tool_calls,omitempty"`
	ToolCallID string         `json:"tool_call_id,omitempty"`
}

type wireToolCall struct {
	Index    *int         `json:"index,omitempty"`
	ID       string       `json:"id,omitempty"`
	Type     string       `json:"type,omitempty"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments"`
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
	if c.StreamUsage {
		w.StreamOptions = &streamOptions{IncludeUsage: true}
	}
	for _, m := range req.Messages {
		wm := wireMessage{Role: string(m.Role), ToolCallID: m.ToolCallID}
		// An assistant message with only tool calls sends null content; every other
		// message sends a string, even an empty one.
		if m.Content != "" || len(m.ToolCalls) == 0 {
			content := m.Content
			wm.Content = &content
		}
		for _, tc := range m.ToolCalls {
			wm.ToolCalls = append(wm.ToolCalls, wireToolCall{
				ID: tc.ID, Type: "function",
				Function: wireFunction{Name: tc.Name, Arguments: tc.Arguments},
			})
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

type chunk struct {
	Choices []struct {
		Delta struct {
			Content          string         `json:"content"`
			ReasoningContent string         `json:"reasoning_content"`
			Reasoning        string         `json:"reasoning"`
			ToolCalls        []wireToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails *struct {
			CachedTokens *int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// ErrTruncated means the stream ended before the server said it was done.
var ErrTruncated = errors.New("model stream ended early")

// decodeStream reads server-sent events until [DONE] or EOF.
func decodeStream(r io.Reader, onEvent func(llm.Event)) (*llm.Response, error) {
	emit := func(e llm.Event) {
		if onEvent != nil {
			onEvent(e)
		}
	}
	var (
		text      strings.Builder
		calls     toolCalls
		out       llm.Response
		finished  bool
		sawDone   bool
		dataLines []string
	)
	handle := func(data string) error {
		if data == "[DONE]" {
			sawDone = true
			return nil
		}
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return fmt.Errorf("model stream: bad chunk: %w", err)
		}
		if ch.Error != nil {
			return fmt.Errorf("model stream error: %s", ch.Error.Message)
		}
		if ch.Usage != nil {
			u := &llm.Usage{Input: ch.Usage.PromptTokens, Output: ch.Usage.CompletionTokens}
			if d := ch.Usage.PromptTokensDetails; d != nil && d.CachedTokens != nil {
				v := *d.CachedTokens
				u.Cached = &v
			}
			out.Usage = u
		}
		for _, choice := range ch.Choices {
			d := choice.Delta
			if d.Content != "" {
				text.WriteString(d.Content)
				emit(llm.Event{Kind: llm.EventText, Text: d.Content})
			}
			if r := d.ReasoningContent + d.Reasoning; r != "" {
				emit(llm.Event{Kind: llm.EventReasoning, Text: r})
			}
			for _, tc := range d.ToolCalls {
				if idx, isNew := calls.add(tc); isNew {
					emit(llm.Event{Kind: llm.EventToolCallStart, Index: idx, Name: calls[idx].Name})
				}
			}
			if choice.FinishReason != nil && *choice.FinishReason != "" {
				out.FinishReason = *choice.FinishReason
				finished = true
			}
		}
		return nil
	}

	br := bufio.NewReaderSize(r, 64<<10)
	for !sawDone {
		line, err := br.ReadString('\n')
		if err != nil && !(errors.Is(err, io.EOF) && line != "") {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			// A blank line ends an event; its data lines join with newlines.
			if len(dataLines) > 0 {
				if err := handle(strings.Join(dataLines, "\n")); err != nil {
					return nil, err
				}
				dataLines = dataLines[:0]
			}
		case strings.HasPrefix(line, ":"):
			// Comment, used by some servers as a keep-alive.
		case strings.HasPrefix(line, "data:"):
			dataLines = append(dataLines, strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if len(dataLines) > 0 && !sawDone {
		if err := handle(strings.Join(dataLines, "\n")); err != nil {
			return nil, err
		}
	}
	if !finished && !sawDone {
		return nil, ErrTruncated
	}
	out.Message = llm.Message{Role: llm.RoleAssistant, Content: text.String()}
	for _, tc := range calls {
		out.Message.ToolCalls = append(out.Message.ToolCalls, llm.ToolCall{
			ID: tc.ID, Name: tc.Name, Arguments: tc.Arguments,
		})
	}
	return &out, nil
}

// toolCalls assembles streamed tool-call fragments into whole calls.
type toolCalls []llm.ToolCall

// add merges one fragment and returns the call's index and whether it is new.
func (c *toolCalls) add(f wireToolCall) (int, bool) {
	idx := -1
	switch {
	case f.Index != nil:
		idx = *f.Index
	case f.ID != "":
		// No index: match by id, else it starts a new call.
		for i, tc := range *c {
			if tc.ID == f.ID {
				idx = i
			}
		}
		if idx < 0 {
			idx = len(*c)
		}
	default:
		// Neither index nor id: a continuation of the last call.
		idx = max(len(*c)-1, 0)
	}
	isNew := idx >= len(*c)
	for len(*c) <= idx {
		*c = append(*c, llm.ToolCall{})
	}
	tc := &(*c)[idx]
	if f.ID != "" {
		tc.ID = f.ID
	}
	if f.Function.Name != "" && tc.Name == "" {
		tc.Name = f.Function.Name
	}
	tc.Arguments += f.Function.Arguments
	return idx, isNew
}
