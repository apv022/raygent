// Package google is a client for the Gemini API's generateContent, written with the standard
// library only.
package google

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// DefaultBase is the Gemini API.
const DefaultBase = "https://generativelanguage.googleapis.com"

// skipSignature is Google's documented stand-in for the thought signature of a function call
// that another model made.
const skipSignature = "skip_thought_signature_validator"

// Client calls one Gemini API endpoint.
type Client struct {
	BaseURL string // with or without a trailing /v1beta; default DefaultBase
	APIKey  string // sent as x-goog-api-key, never in the address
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
		b = DefaultBase
	}
	if strings.HasSuffix(b, "/v1beta") || strings.HasSuffix(b, "/v1") {
		return b
	}
	return b + "/v1beta"
}

func (c *Client) scope(model string) string { return "google|" + c.base() + "|" + model }

func (c *Client) auth(r *http.Request) {
	if c.APIKey != "" {
		r.Header.Set("x-goog-api-key", c.APIKey)
	}
}

// Stream sends req and streams the answer.
func (c *Client) Stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	req.Messages = llm.Pair(req.Messages, true)
	if req.ReasoningEffort == "" {
		req.ReasoningEffort = c.Effort
	}
	model := strings.TrimPrefix(req.Model, "models/")
	scope := c.scope(req.Model)
	replay := true
	var sent request
	call := llm.Call{HTTP: c.HTTP, Retries: c.MaxRetries, Idle: c.Idle, Sleep: c.Sleep, Secrets: []string{c.APIKey},
		Request: func(ctx context.Context) (*http.Request, error) {
			sent = encode(req, model, scope, replay)
			body, err := json.Marshal(sent)
			if err != nil {
				return nil, err
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodPost,
				c.base()+"/models/"+url.PathEscape(model)+":streamGenerateContent?alt=sse", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "text/event-stream")
			c.auth(r)
			return r, nil
		},
		Read:   decode,
		Refine: refine,
		Fix: func(e *llm.Error, body []byte) bool {
			if e.Kind != llm.ErrInvalid {
				return false
			}
			if replay && e.Mentions(body, "thought_signature", "thoughtSignature", "thought signature") {
				replay = false // this answer goes without the earlier signatures
				return true
			}
			t := sent.Config.Thinking
			if t != nil && t.Level == "minimal" && !quirks.Off(scope, "minimal") && e.Mentions(body, "thinking level", "thinking_level", "thinkingLevel", "minimal") {
				quirks.Refuse(scope, "minimal")
				return true
			}
			if t != nil && t.Level == "" && t.Budget == nil && !quirks.Off(scope, "thinking") && e.Mentions(body, "thinking") {
				quirks.Refuse(scope, "thinking")
				return true
			}
			return false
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

// refine reads Google's error details. A 429 always says "quota"; only a daily limit is one the
// owner has to wait out or pay for.
func refine(e *llm.Error, body []byte) {
	if e.Status != http.StatusTooManyRequests {
		return
	}
	var b struct {
		Error struct {
			Details []struct {
				RetryDelay string `json:"retryDelay"`
				Violations []struct {
					ID    string `json:"quotaId"`
					Value string `json:"quotaValue"`
				} `json:"violations"`
			} `json:"details"`
		} `json:"error"`
	}
	var list []json.RawMessage
	if json.Unmarshal(body, &list) == nil && len(list) > 0 {
		body = list[0]
	}
	if json.Unmarshal(body, &b) != nil {
		return
	}
	e.Kind = llm.ErrRetry
	for _, d := range b.Error.Details {
		if w, err := time.ParseDuration(d.RetryDelay); err == nil && w > e.RetryAfter {
			e.RetryAfter = w
		}
		for _, v := range d.Violations {
			if strings.Contains(v.ID, "PerDay") || v.Value == "0" {
				e.Kind = llm.ErrQuota
			}
		}
	}
}

// ---- models ----

var versionPattern = regexp.MustCompile(`gemini-(?:[a-z]+-)?(\d+)(?:\.(\d+))?`)

// version is the Gemini version in model's name, 0 when it has none.
func version(model string) (major, minor int) {
	m := versionPattern.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return 0, 0
	}
	major, _ = strconv.Atoi(m[1])
	minor, _ = strconv.Atoi(m[2])
	return major, minor
}

// usesLevel reports whether model takes thinkingLevel (Gemini 3 and later, the "latest" names)
// rather than a token budget.
func usesLevel(model string) bool {
	major, _ := version(model)
	return major >= 3 || major == 0 && strings.HasPrefix(model, "gemini")
}

// Efforts are the efforts to offer for model, nil when it has no such setting.
func Efforts(model string) []llm.EffortPreset {
	major, minor := version(model)
	var names []string
	switch {
	case usesLevel(model):
		names = []string{"low", "medium", "high"}
	case major == 2 && minor >= 5:
		if !strings.Contains(model, "pro") {
			names = append(names, "none")
		}
		names = append(names, "low", "medium", "high")
	default:
		return nil
	}
	var out []llm.EffortPreset
	for _, n := range names {
		out = append(out, llm.EffortPreset{Effort: n})
	}
	return out
}

// Models lists the models that can chat, with their context windows.
func (c *Client) Models(ctx context.Context) ([]llm.ModelChoice, error) {
	var out []llm.ModelChoice
	token := ""
	for range 10 {
		var page struct {
			Models []struct {
				Name    string   `json:"name"`
				Input   int      `json:"inputTokenLimit"`
				Methods []string `json:"supportedGenerationMethods"`
			} `json:"models"`
			Next string `json:"nextPageToken"`
		}
		q := "?pageSize=1000"
		if token != "" {
			q += "&pageToken=" + url.QueryEscape(token)
		}
		if err := llm.GetModels(ctx, c.HTTP, c.base()+"/models"+q, c.auth, &page); err != nil {
			return nil, err
		}
		for _, m := range page.Models {
			chat := len(m.Methods) == 0
			for _, x := range m.Methods {
				chat = chat || x == "generateContent"
			}
			if id := strings.TrimPrefix(m.Name, "models/"); chat {
				out = append(out, llm.ModelChoice{ID: id, Efforts: Efforts(id), Window: m.Input})
			}
		}
		if token = page.Next; token == "" {
			break
		}
	}
	return out, nil
}

// ---- wire ----

type part struct {
	Text      string            `json:"text,omitempty"`
	Thought   bool              `json:"thought,omitempty"`
	Signature string            `json:"thoughtSignature,omitempty"`
	Call      *functionCall     `json:"functionCall,omitempty"`
	Response  *functionResponse `json:"functionResponse,omitempty"`
}

// MarshalJSON keeps an empty text that carries a signature: it must go back as it came.
func (p part) MarshalJSON() ([]byte, error) {
	type plain part
	if p.Text == "" && p.Call == nil && p.Response == nil {
		return json.Marshal(struct {
			Text string `json:"text"`
			plain
		}{"", plain(p)})
	}
	return json.Marshal(plain(p))
}

type functionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type functionResponse struct {
	ID       string            `json:"id,omitempty"`
	Name     string            `json:"name"`
	Response map[string]string `json:"response"`
}

type content struct {
	Role  string `json:"role,omitempty"`
	Parts []part `json:"parts"`
}

type declaration struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parametersJsonSchema,omitempty"`
}

type toolSet struct {
	Functions []declaration `json:"functionDeclarations"`
}

type thinkingConfig struct {
	Include bool   `json:"includeThoughts,omitempty"`
	Level   string `json:"thinkingLevel,omitempty"`
	Budget  *int   `json:"thinkingBudget,omitempty"`
}

type generationConfig struct {
	MaxTokens int             `json:"maxOutputTokens,omitempty"`
	Thinking  *thinkingConfig `json:"thinkingConfig,omitempty"`
}

type request struct {
	System   *content         `json:"systemInstruction,omitempty"`
	Contents []content        `json:"contents"`
	Tools    []toolSet        `json:"tools,omitempty"`
	Config   generationConfig `json:"generationConfig"`
}

// stateItem is one signed or plain part of an answer, in order (llm.Message.State). Text and
// calls are only pointed at: they live in the message itself.
type stateItem struct {
	Signature string `json:"sig,omitempty"`
	IsThought bool   `json:"is_thought,omitempty"`
	Thought   string `json:"thought,omitempty"` // a signed thought's own text
	From      int    `json:"from,omitempty"`
	To        int    `json:"to,omitempty"`
	Call      int    `json:"call,omitempty"` // 1 is the first tool call
}

func encode(req llm.Request, model, scope string, replay bool) request {
	w := request{Contents: []content{}, Config: generationConfig{MaxTokens: req.MaxTokens, Thinking: thinkingFor(model, req.ReasoningEffort, scope)}}
	major, _ := version(model)
	signed := major >= 3 || major == 0 // calls need an id and a signature
	add := func(role string, ps ...part) {
		if len(ps) == 0 {
			return
		}
		if n := len(w.Contents); n > 0 && w.Contents[n-1].Role == role {
			w.Contents[n-1].Parts = append(w.Contents[n-1].Parts, ps...)
			return
		}
		w.Contents = append(w.Contents, content{Role: role, Parts: ps})
	}
	text := func(role, s string) {
		if s != "" {
			add(role, part{Text: s})
		}
	}
	names := map[string]string{}
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleSystem:
			if len(w.Contents) > 0 {
				text("user", m.Content)
			} else if m.Content != "" {
				if w.System == nil {
					w.System = &content{}
				}
				w.System.Parts = append(w.System.Parts, part{Text: m.Content})
			}
		case llm.RoleTool:
			key := "output"
			if m.Error {
				key = "error"
			}
			r := &functionResponse{Name: names[m.ToolCallID], Response: map[string]string{key: m.Content}}
			if signed {
				r.ID = m.ToolCallID
			}
			add("user", part{Response: r})
		case llm.RoleAssistant:
			if len(w.Contents) == 0 {
				if len(m.ToolCalls) == 0 {
					text("user", m.Content) // the conversation must start with the user (a summary, say)
					continue
				}
				text("user", "Continue the work below.")
			}
			var ps []part
			if replay {
				ps = replayParts(m, scope)
			}
			if ps == nil {
				if m.Content != "" {
					ps = append(ps, part{Text: m.Content})
				}
				for _, tc := range m.ToolCalls {
					ps = append(ps, part{Call: &functionCall{Name: tc.Name, Args: json.RawMessage(tc.Arguments), ID: tc.ID}})
				}
			}
			first := true
			for i := range ps {
				if ps[i].Call == nil {
					continue
				}
				if first && signed && ps[i].Signature == "" {
					ps[i].Signature = skipSignature
				}
				first = false
				names[ps[i].Call.ID] = ps[i].Call.Name
				if !signed {
					ps[i].Call.ID = ""
				}
			}
			add("model", ps...)
		default:
			text("user", m.Content)
		}
	}
	if n := len(w.Contents); n == 0 || w.Contents[n-1].Role == "model" {
		text("user", "Continue.")
	}
	var fs []declaration
	for _, t := range req.Tools {
		fs = append(fs, declaration{Name: t.Name, Description: t.Description, Parameters: cleanSchema(t.Parameters)})
	}
	if fs != nil {
		w.Tools = []toolSet{{fs}}
	}
	return w
}

func replayParts(m llm.Message, scope string) []part {
	var st []stateItem
	if !llm.OpenState(m, scope, &st) {
		return nil
	}
	var out []part
	text, calls := 0, 0
	for _, s := range st {
		switch {
		case s.Call > 0:
			if s.Call > len(m.ToolCalls) {
				return nil
			}
			calls++
			tc := m.ToolCalls[s.Call-1]
			out = append(out, part{Signature: s.Signature, Call: &functionCall{ID: tc.ID, Name: tc.Name, Args: json.RawMessage(tc.Arguments)}})
		case s.IsThought:
			out = append(out, part{Thought: true, Text: s.Thought, Signature: s.Signature})
		default:
			if s.From > s.To || s.To > len(m.Content) {
				return nil
			}
			text = max(text, s.To)
			out = append(out, part{Signature: s.Signature, Text: m.Content[s.From:s.To]})
		}
	}
	if text != len(m.Content) || calls != len(m.ToolCalls) {
		return nil
	}
	return out
}

func thinkingFor(model, effort, scope string) *thinkingConfig {
	if quirks.Off(scope, "thinking") || Efforts(model) == nil {
		return nil
	}
	t := &thinkingConfig{Include: true}
	if effort == "" {
		return t
	}
	if usesLevel(model) {
		switch effort {
		case "none", "minimal":
			if t.Level = "minimal"; quirks.Off(scope, "minimal") {
				t.Level = "low"
			}
		case "xhigh", "max":
			t.Level = "high"
		default:
			t.Level = effort
		}
		return t
	}
	pro := strings.Contains(model, "pro")
	n := map[string]int{"none": 0, "minimal": 512, "low": 2048, "medium": 8192}[effort]
	switch {
	case effort == "none" && pro:
		n = 128 // the least this model takes
	case effort == "none":
		t.Include = false
	case n == 0 && pro:
		n = 32768
	case n == 0:
		n = 24576
	}
	t.Budget = &n
	return t
}

// schemaMaps hold names, not keywords, as their keys.
var schemaMaps = map[string]bool{"properties": true, "patternProperties": true, "$defs": true, "definitions": true, "dependentSchemas": true}

// schemaLiterals hold data that must not be rewritten.
var schemaLiterals = map[string]bool{"enum": true, "const": true, "default": true, "examples": true, "example": true, "required": true}

// cleanSchema makes a JSON Schema one Gemini follows: const, which it ignores, becomes a one
// value enum, and document keywords it refuses go. A tool without parameters sends none.
func cleanSchema(raw json.RawMessage) any {
	var v map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if dec.Decode(&v) != nil {
		return nil
	}
	if p, _ := v["properties"].(map[string]any); len(p) == 0 && v["anyOf"] == nil && v["oneOf"] == nil && v["$ref"] == nil {
		return nil
	}
	return cleanNode(v, false)
}

func cleanNode(v any, names bool) any {
	switch x := v.(type) {
	case []any:
		for i := range x {
			x[i] = cleanNode(x[i], false)
		}
	case map[string]any:
		for k, sub := range x {
			if names {
				x[k] = cleanNode(sub, false)
				continue
			}
			switch {
			case k == "$schema" || k == "$id" || k == "$comment":
				delete(x, k)
			case !schemaLiterals[k]:
				x[k] = cleanNode(sub, schemaMaps[k])
			}
		}
		if c, ok := x["const"]; ok && !names && x["enum"] == nil {
			switch c.(type) {
			case string, json.Number:
				x["enum"] = []any{c}
				delete(x, "const")
			}
		}
	}
	return v
}

type chunk struct {
	Candidates []struct {
		Content struct {
			Parts []part `json:"parts"`
		} `json:"content"`
		Finish string `json:"finishReason"`
	} `json:"candidates"`
	Feedback *struct {
		Blocked string `json:"blockReason"`
	} `json:"promptFeedback"`
	Usage *struct {
		Prompt   int  `json:"promptTokenCount"`
		Cached   *int `json:"cachedContentTokenCount"`
		Answer   int  `json:"candidatesTokenCount"`
		Thoughts int  `json:"thoughtsTokenCount"`
		Tools    int  `json:"toolUsePromptTokenCount"`
	} `json:"usageMetadata"`
	Error json.RawMessage `json:"error"`
}

func decode(r io.Reader, emit func(llm.Event)) (*llm.Response, error) {
	var (
		out    llm.Response
		text   strings.Builder
		calls  []llm.ToolCall
		st     []stateItem
		keep   bool
		finish string
	)
	err := llm.ReadSSE(r, func(_, data string) error {
		var ch chunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return &llm.Error{Kind: llm.ErrRetry, Err: fmt.Errorf("the model's stream held a broken event: %w", err)}
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			e := llm.Classify(0, nil, []byte(data))
			refine(e, []byte(data))
			return e
		}
		if u := ch.Usage; u != nil {
			out.Usage = &llm.Usage{Input: u.Prompt + u.Tools, Output: u.Answer + u.Thoughts, Cached: u.Cached}
		}
		if ch.Feedback != nil && ch.Feedback.Blocked != "" {
			finish = "SAFETY"
		}
		if len(ch.Candidates) == 0 {
			return nil
		}
		for _, p := range ch.Candidates[0].Content.Parts {
			keep = keep || p.Signature != ""
			last := (*stateItem)(nil)
			if len(st) > 0 {
				last = &st[len(st)-1]
			}
			switch {
			case p.Call != nil:
				args := string(p.Call.Args)
				calls = append(calls, llm.ToolCall{ID: p.Call.ID, Name: p.Call.Name, Arguments: args})
				st = append(st, stateItem{Signature: p.Signature, Call: len(calls)})
				emit(llm.Event{Kind: llm.EventToolCallStart, Index: len(calls) - 1, Name: p.Call.Name})
			case p.Thought:
				if p.Signature != "" {
					st = append(st, stateItem{Signature: p.Signature, IsThought: true, Thought: p.Text})
				}
				if p.Text != "" {
					emit(llm.Event{Kind: llm.EventReasoning, Text: p.Text})
				}
			default:
				from := text.Len()
				if p.Text != "" {
					text.WriteString(p.Text)
					emit(llm.Event{Kind: llm.EventText, Text: p.Text})
				} else if p.Signature == "" {
					continue
				}
				// Pieces of one text join; a signature belongs to the part it came on.
				if last != nil && last.Call == 0 && !last.IsThought && last.Signature == "" && p.Signature == "" {
					last.To = text.Len()
				} else {
					st = append(st, stateItem{Signature: p.Signature, From: from, To: text.Len()})
				}
			}
		}
		if f := ch.Candidates[0].Finish; f != "" && f != "FINISH_REASON_UNSPECIFIED" {
			finish = f
		}
		return nil
	})
	var e *llm.Error
	if err != nil && (finish == "" || errors.As(err, &e)) {
		return nil, err // after the finish reason only usage can be missing
	}
	switch finish {
	case "":
		return nil, llm.ErrTruncated
	case "STOP":
		out.FinishReason = llm.FinishStop
		if len(calls) > 0 {
			out.FinishReason = llm.FinishTools
		}
	case "MAX_TOKENS", "CONTINUATION":
		out.FinishReason = llm.FinishLength
	case "MALFORMED_FUNCTION_CALL", "UNEXPECTED_TOOL_CALL", "MALFORMED_RESPONSE", "OTHER", "TOO_MANY_TOOL_CALLS":
		return nil, &llm.Error{Kind: llm.ErrRetry, Err: fmt.Errorf("Gemini broke off its answer (%s)", finish)}
	case "MISSING_THOUGHT_SIGNATURE":
		return nil, &llm.Error{Kind: llm.ErrInvalid, Err: errors.New("Gemini refused the history: a thought signature is missing")}
	default: // SAFETY, RECITATION, BLOCKLIST, PROHIBITED_CONTENT, SPII, LANGUAGE and their like
		out.FinishReason = llm.FinishRefusal
		calls, keep = nil, false
	}
	n := len(calls)
	out.Message = llm.Message{Role: llm.RoleAssistant, Content: text.String(), ToolCalls: llm.FinishCalls(calls, out.FinishReason)}
	if keep && len(out.Message.ToolCalls) == n {
		out.Message.State, _ = json.Marshal(st)
	}
	return &out, nil
}
