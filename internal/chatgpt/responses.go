package chatgpt

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

// Client calls the Responses API with the signed-in plan's access token. It never goes on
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
	// MaxRetries, Idle and Sleep are llm.Call's; the zero values are its defaults.
	MaxRetries int
	Idle       time.Duration
	Sleep      func(context.Context, time.Duration) error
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
	if c.Auth != nil {
		return &http.Client{Transport: llm.DirectTransport}
	}
	return &http.Client{Transport: llm.Transport}
}

// Stream sends one model call. A refused access token is refreshed once. Passing trouble before
// any output is retried with the same model and account.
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

// quirks are optional fields an endpoint turned out to refuse. "known" marks an endpoint that
// took a request as it was, so a later refusal is about the request itself.
var quirks llm.Quirks

// optional are the request parts a Responses endpoint may not know, with the words its refusal
// would use.
var optional = map[string][]string{
	"include":   {"include", "encrypted content", "encrypted_content"},
	"cache_key": {"prompt_cache_key"},
}

func (c *Client) scope(model string) string {
	kind := "responses|"
	if c.Auth != nil {
		kind = "plan|"
	}
	return kind + c.api() + "|" + model
}

func (c *Client) stream(ctx context.Context, req llm.Request, onEvent func(llm.Event)) (*llm.Response, error) {
	effort := req.ReasoningEffort
	if effort == "" {
		effort = c.ReasoningEffort
	}
	req.Messages = llm.Pair(req.Messages, true)
	scope := c.scope(req.Model)
	var (
		tok                 string
		refreshed, probing  bool
		replay              = true
		final               error
		optionalWereRefused []string
	)
	tokenError := func(err error) error {
		kind := llm.ErrRetry
		if errors.Is(err, ErrSignInAgain) || errors.Is(err, ErrNotSignedIn) || errors.Is(err, ErrScopeDenied) || strings.Contains(err.Error(), "invalid_client") {
			kind = llm.ErrAuth
		}
		return &llm.Error{Kind: kind, Err: err}
	}
	call := llm.Call{HTTP: c.http(), Retries: c.MaxRetries, Idle: c.Idle, Sleep: c.Sleep, Secrets: []string{c.Key},
		Request: func(ctx context.Context) (*http.Request, error) {
			w := encode(req, scope, replay && !quirks.Off(scope, "include"))
			if c.Auth != nil {
				// The subscription endpoint can reject max_output_tokens. Keep the
				// API-key Responses path and local task limits independent.
				w.MaxTokens = 0
			}
			if effort != "" {
				w.Reasoning = &reasoning{Effort: effort}
			}
			if !quirks.Off(scope, "include") {
				w.Include = []string{"reasoning.encrypted_content"}
			}
			if !quirks.Off(scope, "cache_key") {
				w.CacheKey = llm.CacheKey(req.CacheKey)
			}
			body, err := json.Marshal(w)
			if err != nil {
				return nil, err
			}
			if tok == "" {
				if tok, err = c.token(ctx); err != nil {
					return nil, tokenError(err)
				}
			}
			r, err := http.NewRequestWithContext(ctx, http.MethodPost, c.api()+"/responses", bytes.NewReader(body))
			if err != nil {
				return nil, err
			}
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "text/event-stream")
			if tok != "" {
				r.Header.Set("Authorization", "Bearer "+tok)
			}
			return r, nil
		},
		Read: func(body io.Reader, emit func(llm.Event)) (*llm.Response, error) {
			return decode(body, c.Auth != nil, emit)
		},
		Refine: func(e *llm.Error, body []byte) {
			if c.Auth != nil {
				planError(e, body, req.Model)
			}
		},
		Fix: func(e *llm.Error, body []byte) bool {
			if e.Status == http.StatusUnauthorized && c.Auth != nil && !refreshed {
				refreshed = true
				var err error
				if tok, err = c.Auth.Refresh(ctx); err != nil {
					final = tokenError(err)
					return false
				}
				return true
			}
			if probing {
				// Leaving the optional parts out changed nothing: they were not the cause.
				for _, f := range optionalWereRefused {
					quirks.Allow(scope, f)
				}
				return false
			}
			if e.Kind != llm.ErrInvalid || (e.Status != http.StatusBadRequest && e.Status != http.StatusUnprocessableEntity) {
				return false
			}
			if replay && e.Mentions(body, "invalid_encrypted_content", "could not be verified", "could not be decrypted", "without its required", "not found. Items are not persisted") {
				replay = false // reasoning this account can no longer read; the text and calls remain
				return true
			}
			for f, words := range optional {
				if !quirks.Off(scope, f) && e.Mentions(body, words...) {
					quirks.Refuse(scope, f)
					return true
				}
			}
			if quirks.Off(scope, "known") {
				return false
			}
			// An endpoint seen for the first time refused without naming a field.
			for f := range optional {
				if !quirks.Off(scope, f) {
					quirks.Refuse(scope, f)
					optionalWereRefused = append(optionalWereRefused, f)
				}
			}
			probing = len(optionalWereRefused) > 0
			return probing
		},
	}
	resp, err := call.Do(ctx, onEvent)
	if final != nil {
		return nil, final
	}
	if err != nil {
		return nil, err
	}
	quirks.Refuse(scope, "known")
	if raw := resp.Message.State; raw != nil {
		llm.SealState(&resp.Message, scope, req.Model, raw)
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
	InputModalities []string           `json:"input_modalities,omitempty"`
	Slug            string             `json:"slug"`
	DisplayName     string             `json:"display_name"`
	Efforts         []llm.EffortPreset `json:"supported_reasoning_levels"`
	Window          int                `json:"context_window,omitempty"`
}

// Catalog preserves the account's display order. Older endpoints used data/id.
func (c *Client) Catalog(ctx context.Context) ([]Choice, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	r, _ := http.NewRequestWithContext(ctx, http.MethodGet, c.api()+"/models", nil)
	r.Header.Set("Authorization", "Bearer "+tok)
	resp, err := llm.DoAPIRequest(c.http(), r)
	if err != nil {
		return nil, fmt.Errorf("reaching %s: %v", r.URL.Host, errors.Unwrap(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		e := llm.Classify(resp.StatusCode, resp.Header, b, tok)
		planError(e, b, "")
		return nil, e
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

// planError puts a refusal in the plan's terms: what it means and that nothing else was used.
func planError(e *llm.Error, body []byte, model string) {
	var api *llm.APIError
	if !errors.As(e, &api) {
		return
	}
	pe := &PlanError{Status: e.Status, Code: api.Code}
	switch {
	case planMessages[pe.Code] != "":
		pe.Message = planMessages[pe.Code]
		switch pe.Code {
		case "subscription_sharing_usage_limit_exceeded":
			e.Kind = llm.ErrQuota
		case "subscription_sharing_usage_unavailable":
			e.Kind = llm.ErrRetry
		case "subscription_sharing_invalid_user":
			e.Kind = llm.ErrAuth
		default:
			e.Kind = llm.ErrInvalid
		}
	case pe.Code == "model_not_found" || (e.Status == http.StatusNotFound && model != ""):
		pe.Message = fmt.Sprintf("your ChatGPT plan doesn't offer the model %q; pick one it lists (no other model was used)", model)
	case e.Status == http.StatusUnauthorized:
		e.Err = ErrSignInAgain
		return
	case e.Kind == llm.ErrQuota:
		pe.Message = "your ChatGPT plan's usage is used up: " + api.Body + " (no other model or paid API was used)"
	case e.Status == http.StatusTooManyRequests:
		pe.Message = "ChatGPT says too many requests; no other model or paid API was used"
	case e.Status == 0:
		pe.Message = "ChatGPT stopped the answer: " + strings.TrimSpace(pe.Code+" "+api.Body)
	default:
		pe.Message = fmt.Sprintf("ChatGPT answered %d: %s", e.Status, api.Body)
	}
	e.Err = pe
}

// ---- wire ----

type item struct {
	Type      string  `json:"type"`
	ID        string  `json:"id,omitempty"`
	Status    string  `json:"status,omitempty"`
	Role      string  `json:"role,omitempty"`
	Phase     string  `json:"phase,omitempty"`
	Content   any     `json:"content,omitempty"`
	CallID    string  `json:"call_id,omitempty"`
	Name      string  `json:"name,omitempty"`
	Arguments string  `json:"arguments,omitempty"`
	Output    *string `json:"output,omitempty"`
}

type outputText struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Annotations []any  `json:"annotations"`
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
	Input        []any      `json:"input"`
	Tools        []tool     `json:"tools,omitempty"`
	MaxTokens    int        `json:"max_output_tokens,omitempty"`
	Store        bool       `json:"store"`
	Stream       bool       `json:"stream"`
	Reasoning    *reasoning `json:"reasoning,omitempty"`
	Include      []string   `json:"include,omitempty"`
	CacheKey     string     `json:"prompt_cache_key,omitempty"`
}

type reasoning struct {
	Effort string `json:"effort"`
}

// stateItem is one item of an answer, in order (llm.Message.State). Text and calls are only
// pointed at: they live in the message itself.
type stateItem struct {
	Raw   json.RawMessage `json:"raw,omitempty"` // a reasoning item, sent back unchanged
	ID    string          `json:"id,omitempty"`
	Phase string          `json:"phase,omitempty"`
	From  int             `json:"from,omitempty"` // bytes of the message's text
	To    int             `json:"to,omitempty"`
	Call  int             `json:"call,omitempty"` // 1 is the first tool call
}

func encode(req llm.Request, scope string, replay bool) request {
	w := request{Model: req.Model, MaxTokens: req.MaxTokens, Store: false, Stream: true, Input: []any{}}
	var sys []string
	for _, m := range req.Messages {
		switch m.Role {
		case llm.RoleSystem:
			if len(w.Input) == 0 {
				sys = append(sys, m.Content)
			} else { // said later in the conversation: it stays there, so the start stays cached
				w.Input = append(w.Input, item{Type: "message", Role: "developer", Content: m.Content})
			}
		case llm.RoleTool:
			out := m.Content
			w.Input = append(w.Input, item{Type: "function_call_output", CallID: m.ToolCallID, Output: &out})
		case llm.RoleAssistant:
			if replay {
				if items := replayItems(m, scope); items != nil {
					w.Input = append(w.Input, items...)
					continue
				}
			}
			if m.Content != "" {
				w.Input = append(w.Input, item{Type: "message", Role: "assistant", Content: m.Content})
			}
			for _, tc := range m.ToolCalls {
				w.Input = append(w.Input, item{Type: "function_call", CallID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
			}
		default:
			var content any = m.Content
			if m.Role == llm.RoleUser && m.ImageURL != "" {
				content = []map[string]string{{"type": "input_text", "text": m.Content}, {"type": "input_image", "image_url": m.ImageURL}}
			}
			w.Input = append(w.Input, item{Type: "message", Role: string(m.Role), Content: content})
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

// replayItems rebuilds an answer's own items, or returns nil when its text or calls are no
// longer what they were made with.
func replayItems(m llm.Message, scope string) []any {
	var st []stateItem
	if !llm.OpenState(m, scope, &st) {
		return nil
	}
	var out []any
	text, calls := 0, 0
	for _, s := range st {
		switch {
		case len(s.Raw) > 0:
			out = append(out, s.Raw)
		case s.Call > 0:
			if s.Call > len(m.ToolCalls) {
				return nil
			}
			calls++
			tc := m.ToolCalls[s.Call-1]
			out = append(out, item{Type: "function_call", ID: s.ID, Status: "completed", CallID: tc.ID, Name: tc.Name, Arguments: tc.Arguments})
		default:
			if s.From > s.To || s.To > len(m.Content) {
				return nil
			}
			text = s.To
			out = append(out, item{Type: "message", ID: s.ID, Status: "completed", Role: "assistant", Phase: s.Phase,
				Content: []outputText{{Type: "output_text", Text: m.Content[s.From:s.To], Annotations: []any{}}}})
		}
	}
	if text != len(m.Content) || calls != len(m.ToolCalls) {
		return nil
	}
	return out
}

type outItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Phase     string `json:"phase"`
	Encrypted string `json:"encrypted_content"`
	Content   []struct {
		Text    string `json:"text"`
		Refusal string `json:"refusal"`
	} `json:"content"`
}

type event struct {
	Type        string          `json:"type"`
	Delta       string          `json:"delta"`
	OutputIndex *int            `json:"output_index"`
	ItemID      string          `json:"item_id"`
	Item        json.RawMessage `json:"item"`
	Response    *struct {
		EndTurn           *bool             `json:"end_turn"`
		Output            []json.RawMessage `json:"output"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Error json.RawMessage `json:"error"`
		Usage *struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
			Detail *struct {
				Cached *int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	} `json:"response"`
}

// slot is one output item while it streams.
type slot struct {
	outItem
	raw      json.RawMessage
	from, to int
}

// decode reads the event stream. The answer counts only once response.completed arrives.
func decode(r io.Reader, plan bool, onEvent func(llm.Event)) (*llm.Response, error) {
	var (
		out     *llm.Response
		text    strings.Builder
		slots   = map[string]*slot{}
		order   []*slot
		calls   int
		refused bool
	)
	emit := func(e llm.Event) {
		if onEvent != nil {
			onEvent(e)
		}
	}
	// at finds or makes the item an event is about: by output index, by item id, or, from a
	// server that sends neither, the last item of its type.
	at := func(e event, typ string) *slot {
		var it outItem
		_ = json.Unmarshal(e.Item, &it)
		key := cmp.Or(e.ItemID, it.ID, it.CallID)
		if e.OutputIndex != nil {
			key = "#" + strconv.Itoa(*e.OutputIndex)
		}
		if key == "" {
			if n := len(order); n > 0 && order[n-1].Type == cmp.Or(typ, it.Type) && it.Type == "" {
				return order[n-1]
			}
			key = "@" + strconv.Itoa(len(order))
		}
		s, ok := slots[key]
		if !ok {
			s = &slot{outItem: outItem{Type: typ}, from: -1}
			slots[key], order = s, append(order, s)
		}
		return s
	}
	say := func(s *slot, t string) {
		if t == "" {
			return
		}
		if s.from < 0 {
			// A second message in one answer (a note, then the answer) is a new paragraph.
			if text.Len() > 0 && !strings.HasSuffix(text.String(), "\n") {
				text.WriteString("\n\n")
				emit(llm.Event{Kind: llm.EventText, Text: "\n\n"})
			}
			s.from = text.Len()
		}
		text.WriteString(t)
		s.to = text.Len()
		emit(llm.Event{Kind: llm.EventText, Text: t})
	}
	// take merges a whole item into its slot.
	take := func(s *slot, raw json.RawMessage, final bool) {
		var it outItem
		if json.Unmarshal(raw, &it) != nil || it.Type == "" {
			return
		}
		args := s.Arguments
		announced := s.Name != ""
		s.outItem = it
		if it.Arguments == "" || !final && args != "" {
			s.Arguments = args
		}
		switch it.Type {
		case "function_call":
			if !announced {
				emit(llm.Event{Kind: llm.EventToolCallStart, Index: calls, Name: it.Name})
				calls++
			}
		case "reasoning":
			if final {
				s.raw = append(json.RawMessage(nil), raw...)
			}
		case "message":
			if final && s.from < 0 { // no deltas came
				for _, c := range it.Content {
					say(s, c.Text+c.Refusal)
					refused = refused || c.Refusal != ""
				}
			}
		}
	}
	err := llm.ReadSSE(r, func(_, data string) error {
		if strings.TrimSpace(data) == "[DONE]" {
			return nil
		}
		var e event
		if err := json.Unmarshal([]byte(data), &e); err != nil {
			return &llm.Error{Kind: llm.ErrRetry, Err: fmt.Errorf("the model's stream held a broken event: %w", err)}
		}
		switch e.Type {
		case "response.output_text.delta":
			say(at(e, "message"), e.Delta)
		case "response.refusal.delta":
			refused = true
			say(at(e, "message"), e.Delta)
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			emit(llm.Event{Kind: llm.EventReasoning, Text: e.Delta})
		case "response.output_item.added", "response.output_item.done":
			take(at(e, ""), e.Item, e.Type == "response.output_item.done")
		case "response.function_call_arguments.delta":
			s := at(e, "function_call")
			s.Arguments += e.Delta
		case "response.failed", "error":
			body := []byte(data)
			if e.Response != nil && len(e.Response.Error) > 0 {
				body = append(append([]byte(`{"error":`), e.Response.Error...), '}')
			}
			failed := llm.Classify(0, nil, body)
			if plan {
				planError(failed, body, "")
			}
			return failed
		case "response.incomplete", "response.completed":
			out = &llm.Response{}
			resp := e.Response
			if resp != nil {
				streamed := len(order) > 0
				for i, raw := range resp.Output {
					e := event{OutputIndex: &i, Item: raw}
					if !streamed { // some servers send whole items only here
						take(at(e, ""), raw, true)
						continue
					}
					var it outItem
					_ = json.Unmarshal(raw, &it)
					s := slots["#"+strconv.Itoa(i)]
					if s == nil {
						s = slots[it.ID]
					}
					if s != nil && s.Type == "reasoning" && it.Type == "reasoning" && s.Encrypted == "" {
						take(s, raw, true) // or the encrypted reasoning only here
					}
				}
				if u := resp.Usage; u != nil {
					out.Usage = &llm.Usage{Input: u.Input, Output: u.Output}
					if u.Detail != nil {
						out.Usage.Cached = u.Detail.Cached
					}
				}
			}
			out.FinishReason = llm.FinishStop
			switch {
			case e.Type == "response.incomplete":
				out.FinishReason = llm.FinishLength
				if resp != nil && resp.IncompleteDetails != nil && resp.IncompleteDetails.Reason == "content_filter" {
					out.FinishReason = llm.FinishRefusal
				}
			case calls > 0:
				out.FinishReason = llm.FinishTools
			case refused:
				out.FinishReason = llm.FinishRefusal
			case resp != nil && resp.EndTurn != nil && !*resp.EndTurn:
				out.FinishReason = llm.FinishContinue
			}
			return llm.ErrStreamDone
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out == nil {
		return nil, llm.ErrTruncated
	}
	out.Message = llm.Message{Role: llm.RoleAssistant, Content: text.String()}
	var (
		list []llm.ToolCall
		st   []stateItem
		keep bool
	)
	ids := true
	for _, s := range order {
		ids = ids && (s.Type != "reasoning" || s.Encrypted != "")
	}
	id := func(s string, prefix string) string {
		if !ids || !strings.HasPrefix(s, prefix) || len(s) > 64 {
			return "" // an id without its reasoning beside it is refused
		}
		return s
	}
	for _, s := range order {
		switch s.Type {
		case "function_call":
			list = append(list, llm.ToolCall{ID: s.CallID, Name: s.Name, Arguments: s.Arguments})
			st = append(st, stateItem{ID: id(s.ID, "fc_"), Call: len(list)})
		case "message":
			if s.from >= 0 {
				st = append(st, stateItem{ID: id(s.ID, "msg_"), Phase: s.Phase, From: s.from, To: s.to})
			}
			keep = keep || s.Phase != ""
		case "reasoning":
			if s.Encrypted != "" && len(s.raw) > 0 {
				st = append(st, stateItem{Raw: s.raw})
				keep = true
			}
		}
	}
	out.Message.ToolCalls = llm.FinishCalls(list, out.FinishReason)
	if keep && len(out.Message.ToolCalls) == len(list) {
		out.Message.State, _ = json.Marshal(st)
	}
	return out, nil
}

// HasDirect reports whether scopes include plan usage.
func HasDirect(scopes []string) bool { return slices.Contains(scopes, ScopeDirect) }

func (c *Client) PictureScope(model string) string {
	return c.scope(model)
}
