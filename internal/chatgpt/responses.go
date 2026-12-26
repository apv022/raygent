package chatgpt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/llm"
)

// Client calls the Responses API with the signed-in plan's access token. It never retries
// with another model, another account or an API key.
type Client struct {
	Auth *Auth
	// Key, instead of Auth, is an API key for the Responses API of an API-key endpoint
	// (config api = "responses"): no sign-in, no refresh, and errors don't speak of a plan.
	Key  string
	API  string // default DefaultAPI
	HTTP *http.Client
	// ReasoningEffort is sent as reasoning.effort when set.
	ReasoningEffort string
}

func (c *Client) token(ctx context.Context) (string, error) {
	if c.Auth == nil {
		return c.Key, nil
	}
	return c.Auth.Token(ctx)
}

var _ llm.Client = (*Client)(nil)

// PlanError is a refusal from the plan: the limit, an unavailable model, an ineligible account.
// Code is the service's error code (subscription_sharing_*); Message is for the owner.
type PlanError struct {
	Status  int
	Code    string
	Message string
}

func (e *PlanError) Error() string { return e.Message }

func (c *Client) api() string {
	if c.API != "" {
		return strings.TrimRight(c.API, "/")
	}
	return DefaultAPI
}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Transport: &http.Transport{Proxy: nil}} // a stream may run for minutes
}

// Stream sends one model call. A refused access token is refreshed once; nothing else is retried.
// A plan refusal or a lost sign-in is kept for Settings until a call succeeds.
func (c *Client) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	resp, err := c.stream(ctx, req, onEvent)
	if c.Auth == nil {
		return resp, err
	}
	var pe *PlanError
	switch {
	case err == nil:
		c.Auth.note("")
	case errors.As(err, &pe), errors.Is(err, ErrSignInAgain):
		c.Auth.note(err.Error())
	}
	return resp, err
}

func (c *Client) stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	w := encode(req)
	if c.Auth != nil {
		// The subscription endpoint can reject max_output_tokens. Keep the
		// API-key Responses path and local task limits independent.
		w.MaxTokens = 0
	}
	effort := req.ReasoningEffort
	if effort == "" {
		effort = c.ReasoningEffort
	}
	if effort != "" {
		w.Reasoning = &reasoning{Effort: effort}
	}
	body, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	tok, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	resp, err := c.post(ctx, tok, body)
	if err == nil && resp.StatusCode == http.StatusUnauthorized && c.Auth != nil {
		resp.Body.Close()
		if tok, err = c.Auth.Refresh(ctx); err != nil {
			return nil, err
		}
		resp, err = c.post(ctx, tok, body)
	}
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		if c.Auth == nil {
			return nil, keyError(resp)
		}
		return nil, apiError(resp, req.Model)
	}
	return decode(resp.Body, req.Model, onEvent)
}

func (c *Client) post(ctx context.Context, tok string, body []byte) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.api()+"/responses", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "text/event-stream")
	if tok != "" {
		r.Header.Set("Authorization", "Bearer "+tok)
	}
	var resp *http.Response
	if c.Auth == nil {
		resp, err = llm.DoAPIRequest(c.http(), r)
	} else {
		resp, err = c.http().Do(r)
	}
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %v", r.URL.Host, errors.Unwrap(err))
	}
	return resp, nil
}

// Models lists the models the plan offers (visibility "list").
func (c *Client) Models(ctx context.Context) ([]string, error) {
	catalog, err := c.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range catalog {
		ids = append(ids, m.Slug)
	}
	return ids, nil
}

type Choice struct {
	Slug        string             `json:"slug"`
	DisplayName string             `json:"display_name"`
	Efforts     []llm.EffortPreset `json:"supported_reasoning_levels"`
}

// Catalog preserves the account's display order. Older endpoints used data/id.
func (c *Client) Catalog(ctx context.Context) ([]Choice, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.api()+"/models", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := c.http().Do(r)
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %v", r.URL.Host, errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, apiError(resp, "")
	}
	type item struct {
		Choice
		ID         string `json:"id"`
		Visibility string `json:"visibility"`
	}
	var list struct {
		Models []item `json:"models"`
		Data   []item `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&list); err != nil {
		return nil, fmt.Errorf("the models list: %w", err)
	}
	entries := list.Models
	if entries == nil {
		entries = list.Data
	}
	var out []Choice
	for _, m := range entries {
		if m.Visibility != "list" {
			continue
		}
		if m.Slug == "" {
			m.Slug = m.ID
		}
		if m.Slug == "" {
			continue
		}
		if m.DisplayName == "" {
			m.DisplayName = m.Slug
		}
		out = append(out, m.Choice)
	}
	return out, nil
}

// planMessages say what a plan refusal means and what to do; none suggests another model.
var planMessages = map[string]string{
	"subscription_sharing_usage_limit_exceeded":   "your ChatGPT plan's usage limit is reached; Raygent waits for it to reset and uses no paid API or other model meanwhile",
	"subscription_sharing_usage_unavailable":      "ChatGPT plan usage is unavailable right now; try again later (no other model was used)",
	"subscription_sharing_user_not_eligible":      "this ChatGPT account's plan can't be used by Raygent",
	"subscription_sharing_unsupported_capability": "the ChatGPT plan doesn't support what this request asked for",
	"subscription_sharing_route_not_supported":    "the ChatGPT plan doesn't offer this endpoint",
	"subscription_sharing_invalid_user":           "ChatGPT no longer accepts this sign-in: sign in again",
}

// keyError is a refusal from an API-key endpoint's Responses API.
func keyError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	return fmt.Errorf("model endpoint returned %d: %s", resp.StatusCode, oneLine(string(b)))
}

func apiError(resp *http.Response, model string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	var e struct {
		Detail any `json:"detail"`
		Error  *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	_ = json.Unmarshal(b, &e)
	pe := &PlanError{Status: resp.StatusCode}
	if e.Error != nil {
		pe.Code = e.Error.Code
	}
	switch {
	case planMessages[pe.Code] != "":
		pe.Message = planMessages[pe.Code]
	case pe.Code == "model_not_found" || (resp.StatusCode == http.StatusNotFound && model != ""):
		pe.Message = fmt.Sprintf("your ChatGPT plan doesn't offer the model %q; pick one it lists (no other model was used)", model)
	case resp.StatusCode == http.StatusUnauthorized:
		return ErrSignInAgain
	case resp.StatusCode == http.StatusTooManyRequests:
		pe.Message = "ChatGPT says too many requests; no other model or paid API was used"
	default:
		msg := ""
		if e.Error != nil {
			msg = e.Error.Message
		} else if s, ok := e.Detail.(string); ok {
			msg = s
		}
		pe.Message = fmt.Sprintf("ChatGPT answered %d: %s", resp.StatusCode, oneLine(msg))
	}
	return pe
}

// ---- wire ----

type item struct {
	Type      string `json:"type"`
	Role      string `json:"role,omitempty"`
	Content   string `json:"content,omitempty"`
	CallID    string `json:"call_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
}

type tool struct {
	Strict      *bool           `json:"strict,omitempty"`
	Type        string          `json:"type"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
}

type request struct {
	Model        string     `json:"model"`
	Instructions string     `json:"instructions,omitempty"`
	Input        []item     `json:"input"`
	Tools        []tool     `json:"tools,omitempty"`
	MaxTokens    int        `json:"max_output_tokens,omitempty"`
	Store        bool       `json:"store"`
	Stream       bool       `json:"stream"`
	Reasoning    *reasoning `json:"reasoning,omitempty"`
}

type reasoning struct {
	Effort string `json:"effort"`
}

func encode(req llm.Request) request {
	w := request{Model: req.Model, MaxTokens: req.MaxTokens, Store: false, Stream: true, Input: []item{}}
	var sys []string
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleSystem:
			sys = append(sys, m.Content)
		case llm.RoleTool:
			w.Input = append(w.Input, item{Type: "function_call_output", CallID: m.ToolCallID, Output: m.Content})
		case llm.RoleAssistant:
			if m.Content != "" {
				w.Input = append(w.Input, item{Type: "message", Role: "assistant", Content: m.Content})
			}
			for _, tc := range m.ToolCalls {
				w.Input = append(w.Input, item{Type: "function_call", CallID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
			}
		default:
			w.Input = append(w.Input, item{Type: "message", Role: string(m.Role), Content: m.Content})
		}
	}
	w.Instructions = strings.Join(sys, "\n\n")
	for _, t := range req.Tools {
		p := t.Parameters
		if len(p) == 0 {
			p = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		def := tool{Type: "function", Name: t.Name, Description: t.Description, Parameters: p}
		// Responses can otherwise make every property required, including
		// both mutually exclusive project shell operations.
		if t.Name == "shell" {
			def.Strict = new(bool)
		}
		w.Tools = append(w.Tools, def)
	}
	return w
}

type event struct {
	Type        string `json:"type"`
	Delta       string `json:"delta"`
	OutputIndex int    `json:"output_index"`
	Item        *struct {
		Type      string `json:"type"`
		CallID    string `json:"call_id"`
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"item"`
	Response *struct {
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Detail *struct {
				Cached int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// decode reads the event stream. The answer counts only once response.completed arrives.
func decode(r io.Reader, model string, onEvent func(llm.Event)) (*llm.Response, error) {
	out := &llm.Response{Message: llm.Message{Role: llm.RoleAssistant}}
	var text strings.Builder
	calls := map[int]*llm.ToolCall{}
	var order []int
	emit := func(e llm.Event) {
		if onEvent != nil {
			onEvent(e)
		}
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 8<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var e event
		if json.Unmarshal([]byte(data), &e) != nil {
			continue
		}
		switch e.Type {
		case "response.output_text.delta":
			text.WriteString(e.Delta)
			emit(llm.Event{Kind: llm.EventText, Text: e.Delta})
		case "response.reasoning_summary_text.delta":
			emit(llm.Event{Kind: llm.EventReasoning, Text: e.Delta})
		case "response.output_item.added", "response.output_item.done":
			if e.Item == nil || e.Item.Type != "function_call" {
				continue
			}
			tc, ok := calls[e.OutputIndex]
			if !ok {
				tc = &llm.ToolCall{}
				calls[e.OutputIndex] = tc
				order = append(order, e.OutputIndex)
				emit(llm.Event{Kind: llm.EventToolCallStart, Index: len(order) - 1, Name: e.Item.Name})
			}
			tc.ID, tc.Name = e.Item.CallID, e.Item.Name
			if e.Type == "response.output_item.done" {
				tc.Arguments = e.Item.Arguments
			}
		case "response.function_call_arguments.delta":
			if tc, ok := calls[e.OutputIndex]; ok {
				tc.Arguments += e.Delta
			}
		case "response.failed", "error":
			code, msg := e.Code, e.Message
			if e.Response != nil && e.Response.Error != nil {
				code, msg = e.Response.Error.Code, e.Response.Error.Message
			}
			if m := planMessages[code]; m != "" {
				return nil, &PlanError{Code: code, Message: m}
			}
			return nil, &PlanError{Code: code, Message: "ChatGPT stopped the answer: " + oneLine(code+" "+msg)}
		case "response.incomplete", "response.completed":
			out.Message.Content = text.String()
			for _, i := range order {
				out.Message.ToolCalls = append(out.Message.ToolCalls, *calls[i])
			}
			out.FinishReason = "stop"
			if len(order) > 0 {
				out.FinishReason = "tool_calls"
			}
			if e.Type == "response.incomplete" {
				out.FinishReason = "length"
			}
			if e.Response != nil && e.Response.Usage != nil {
				u := e.Response.Usage
				out.Usage = &llm.Usage{Input: u.Input, Output: u.Output}
				if u.Detail != nil {
					out.Usage.Cached = &u.Detail.Cached
				}
			}
			return out, nil
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("the ChatGPT stream broke: %w", err)
	}
	return nil, errors.New("the ChatGPT stream ended before the answer was complete; nothing was used from it")
}

// HasDirect reports whether scopes include plan usage.
func HasDirect(scopes []string) bool { return slices.Contains(scopes, ScopeDirect) }
