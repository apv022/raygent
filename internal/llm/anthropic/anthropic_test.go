package anthropic

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

func events(ev ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range ev {
			var t struct{ Type string }
			_ = json.Unmarshal([]byte(e), &t)
			io.WriteString(w, "event: "+t.Type+"\ndata: "+e+"\n\n")
		}
	}
}

func fails(status int, kind, msg string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		if status == 429 {
			w.Header().Set("Retry-After", "1")
		}
		b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": kind, "message": msg}})
		http.Error(w, string(b), status)
	}
}

type seen struct {
	bodies  []map[string]any
	headers []http.Header
	waits   []time.Duration
}

func client(t *testing.T, steps ...http.HandlerFunc) (*Client, *seen) {
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		if r.URL.Path != "/v1/messages" {
			t.Errorf("path %s", r.URL.Path)
		}
		s.bodies, s.headers = append(s.bodies, m), append(s.headers, r.Header)
		steps[min(len(s.bodies), len(steps))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/v1", APIKey: "synthetic-key", Sleep: func(_ context.Context, d time.Duration) error {
		s.waits = append(s.waits, d)
		return nil
	}}, s
}

const (
	start = `{"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":100,"cache_creation_input_tokens":5,"output_tokens":1}}}`
	stop  = `{"type":"message_stop"}`
)

func delta(reason string) string {
	return `{"type":"message_delta","delta":{"stop_reason":"` + reason + `"},"usage":{"output_tokens":42}}`
}

func textAnswer(s, reason string) http.HandlerFunc {
	return events(start, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`, `{"type":"ping"}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"`+s+`"}}`, `{"type":"content_block_stop","index":0}`, delta(reason), stop)
}

var toolAnswer = events(start,
	`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Plan."}}`,
	`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG"}}`,
	`{"type":"content_block_stop","index":0}`,
	`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
	`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"Reading."}}`,
	`{"type":"content_block_start","index":2,"content_block":{"type":"redacted_thinking","data":"RED"}}`,
	`{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_1","name":"read","input":{}}}`,
	`{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":""}}`,
	`{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"path\":"}}`,
	`{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"\"a\"}"}}`,
	`{"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"toolu_2","name":"list","input":{}}}`,
	delta("tool_use"), stop)

var tools = []llm.Tool{{Name: "read", Description: "r", Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}, {Name: "list"}}

func TestToolRoundWithThinking(t *testing.T) {
	c, s := client(t, toolAnswer, textAnswer("done", "end_turn"))
	c.Effort = "high"
	req := llm.Request{Model: "claude-opus-5-6", Tools: tools, Messages: []llm.Message{{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleUser, Content: "go"}}}
	var thought, text strings.Builder
	var started []string
	resp, err := c.Stream(t.Context(), req, func(e llm.Event) {
		switch e.Kind {
		case llm.EventReasoning:
			thought.WriteString(e.Text)
		case llm.EventText:
			text.WriteString(e.Text)
		case llm.EventToolCallStart:
			started = append(started, e.Name)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	m := resp.Message
	if resp.FinishReason != llm.FinishTools || thought.String() != "Plan." || text.String() != "Reading." || strings.Join(started, ",") != "read,list" ||
		len(m.ToolCalls) != 2 || m.ToolCalls[0] != (llm.ToolCall{ID: "toolu_1", Name: "read", Arguments: `{"path":"a"}`}) || m.ToolCalls[1].Arguments != "{}" {
		t.Fatalf("%+v", resp)
	}
	if u := resp.Usage; u.Input != 115 || u.Output != 42 || *u.Cached != 100 {
		t.Fatalf("%+v", u)
	}
	b, h := s.bodies[0], s.headers[0]
	if h.Get("x-api-key") != "synthetic-key" || h.Get("anthropic-version") != version || h.Get("anthropic-beta") != bindingBeta || h.Get("Authorization") != "" {
		t.Fatal(h)
	}
	if b["max_tokens"] != 64000.0 || b["output_config"].(map[string]any)["effort"] != "high" || b["thinking"].(map[string]any)["type"] != "adaptive" || b["temperature"] != nil {
		t.Fatal(b)
	}
	if ts := b["tools"].([]any); ts[0].(map[string]any)["cache_control"] != nil || ts[1].(map[string]any)["cache_control"] == nil || b["system"].([]any)[0].(map[string]any)["cache_control"] == nil {
		t.Fatal(b)
	}

	req.Messages = append(req.Messages, m,
		llm.Message{Role: llm.RoleTool, ToolCallID: "toolu_1", Content: "no such file", Error: true},
		llm.Message{Role: llm.RoleTool, ToolCallID: "toolu_2", Content: "a b"},
		llm.Message{Role: llm.RoleUser, Content: "also this"})
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	ms := s.bodies[1]["messages"].([]any)
	if len(ms) != 3 {
		t.Fatalf("results and the prompt must share one user message: %v", ms)
	}
	raw, _ := json.Marshal(ms[1])
	want := `{"content":[{"signature":"SIG","thinking":"Plan.","type":"thinking"},{"text":"Reading.","type":"text"},{"data":"RED","type":"redacted_thinking"},` +
		`{"id":"toolu_1","input":{"path":"a"},"name":"read","type":"tool_use"},{"id":"toolu_2","input":{},"name":"list","type":"tool_use"}],"role":"assistant"}`
	if string(raw) != want {
		t.Fatalf("replayed\n%s\nwant\n%s", raw, want)
	}
	last := ms[2].(map[string]any)["content"].([]any)
	if r := last[0].(map[string]any); r["type"] != "tool_result" || r["is_error"] != true || r["tool_use_id"] != "toolu_1" ||
		last[1].(map[string]any)["is_error"] != nil || last[2].(map[string]any)["text"] != "also this" || last[2].(map[string]any)["cache_control"] == nil {
		t.Fatal(last)
	}

	// Another model gets the text and calls, not the thinking.
	req.Model = "claude-sonnet-5-6"
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	if raw, _ := json.Marshal(s.bodies[2]["messages"]); strings.Contains(string(raw), "SIG") || !strings.Contains(string(raw), "toolu_2") {
		t.Fatal(string(raw))
	}
}

func TestHowAnswersEnd(t *testing.T) {
	for reason, want := range map[string]string{"end_turn": llm.FinishStop, "max_tokens": llm.FinishLength, "refusal": llm.FinishRefusal,
		"pause_turn": llm.FinishContinue, "model_context_window_exceeded": llm.FinishLength, "something_new": "something_new"} {
		c, _ := client(t, textAnswer("x", reason))
		if resp, err := c.Stream(t.Context(), llm.Request{Model: "claude-opus-5-6"}, nil); err != nil || resp.FinishReason != want {
			t.Errorf("%s: %+v %v", reason, resp, err)
		}
	}
	c, _ := client(t, events(start, delta("model_context_window_exceeded"), stop))
	if _, err := c.Stream(t.Context(), llm.Request{Model: "claude-opus-5-6"}, nil); llm.KindOf(err) != llm.ErrOverflow {
		t.Fatal(err)
	}
	// Cut at the limit inside a call: what arrived is handed over, not repaired.
	c, _ = client(t, events(start, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"write","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"text\":\"ha"}}`, delta("max_tokens"), stop))
	resp, err := c.Stream(t.Context(), llm.Request{Model: "claude-opus-5-6"}, nil)
	if err != nil || resp.FinishReason != llm.FinishLength || resp.Message.ToolCalls[0].Arguments != `{"text":"ha` {
		t.Fatalf("%+v %v", resp, err)
	}
	// A refusal in the middle of a call leaves no call to run.
	c, _ = client(t, events(start, `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"a","name":"write","input":{}}}`, delta("refusal"), stop))
	if resp, err := c.Stream(t.Context(), llm.Request{Model: "claude-opus-5-6"}, nil); err != nil || len(resp.Message.ToolCalls) != 0 || resp.FinishReason != llm.FinishRefusal {
		t.Fatalf("%+v %v", resp, err)
	}
}

func TestFailures(t *testing.T) {
	ok := textAnswer("ok", "end_turn")
	send := func(c *Client) error {
		_, err := c.Stream(t.Context(), llm.Request{Model: "claude-opus-5-6", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}}, nil)
		return err
	}
	c, s := client(t, fails(429, "rate_limit_error", "slow down"), fails(529, "overloaded_error", "Overloaded"), fails(500, "api_error", "oops"),
		events(start, `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`), events(start), ok)
	c.MaxRetries = 6
	if err := send(c); err != nil || len(s.bodies) != 6 || s.waits[0] < time.Second {
		t.Fatal(err, len(s.bodies), s.waits)
	}
	for want, h := range map[llm.ErrorKind]http.HandlerFunc{
		llm.ErrAuth:     fails(401, "authentication_error", "invalid x-api-key synthetic-key"),
		llm.ErrQuota:    fails(400, "invalid_request_error", "Your credit balance is too low to access the Anthropic API."),
		llm.ErrOverflow: fails(400, "invalid_request_error", "prompt is too long: 1000001 tokens > 1000000 maximum"),
		llm.ErrInvalid:  fails(404, "not_found_error", "model: claude-nope"),
	} {
		c, s := client(t, h)
		if err := send(c); llm.KindOf(err) != want || len(s.bodies) != 1 || strings.Contains(err.Error(), "synthetic-key") {
			t.Errorf("%s: %v after %d", want, err, len(s.bodies))
		}
	}
	// Dropped after output.
	c, s = client(t, events(start, `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"half"}}`))
	err := send(c)
	var e *llm.Error
	if !errors.As(err, &e) || e.Kind != llm.ErrRetry || e.Partial != "half" || len(s.bodies) != 1 {
		t.Fatal(err, len(s.bodies))
	}
	// Silent, then cancelled.
	hang := func(w http.ResponseWriter, r *http.Request) {
		events(start)(w, r)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}
	c, _ = client(t, hang)
	c.Idle, c.MaxRetries = 50*time.Millisecond, -1
	if err := send(c); !errors.Is(err, llm.ErrIdle) || llm.KindOf(err) != llm.ErrRetry {
		t.Fatal(err)
	}
	c, _ = client(t, hang)
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := c.Stream(ctx, llm.Request{Model: "claude-opus-5-6"}, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestServersThatKnowLess(t *testing.T) {
	c, s := client(t,
		fails(400, "invalid_request_error", "Unexpected value(s) `thinking-binding-controls-2026-08-01` for the `anthropic-beta` header."),
		textAnswer("ok", "end_turn"),
		fails(400, "invalid_request_error", "messages.1.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation."),
		textAnswer("ok", "end_turn"))
	req := llm.Request{Model: "claude-opus-5-6", Messages: []llm.Message{{Role: llm.RoleUser, Content: "hi"}}}
	if _, err := c.Stream(t.Context(), req, nil); err != nil || s.headers[1].Get("anthropic-beta") != "" || s.bodies[1]["thinking"].(map[string]any)["block_binding"] != nil {
		t.Fatal(err, s.bodies)
	}
	past := llm.Message{Role: llm.RoleAssistant, Content: "ok"}
	llm.SealState(&past, c.scope(req.Model), req.Model, []stateItem{{Raw: json.RawMessage(`{"type":"thinking","thinking":"","signature":"SIG"}`)}, {To: 2}})
	if past.StateModel != req.Model {
		t.Fatal("StateModel is the model's name")
	}
	req.Messages = append(req.Messages, past, llm.Message{Role: llm.RoleUser, Content: "more"})
	if _, err := c.Stream(t.Context(), req, nil); err != nil || len(s.bodies) != 4 {
		t.Fatal(err, len(s.bodies))
	}
	with, _ := json.Marshal(s.bodies[2])
	without, _ := json.Marshal(s.bodies[3])
	if !strings.Contains(string(with), "SIG") || strings.Contains(string(without), "SIG") {
		t.Fatal(string(with), string(without))
	}
}

func TestThinkingPerModel(t *testing.T) {
	for _, tc := range []struct{ model, effort, thinking, sent string }{
		{"claude-opus-5-6", "", "adaptive", ""},
		{"claude-opus-5-6", "none", "adaptive", "low"},
		{"claude-opus-5-6", "max", "adaptive", "max"},
		{"claude-haiku-5-5", "none", "disabled", ""},
		{"claude-opus-4-6", "xhigh", "adaptive", "high"},
		{"claude-haiku-4-5-20251001", "", "", ""},
		{"claude-haiku-4-5", "medium", "enabled", ""},
		{"claude-3-5-haiku-latest", "high", "", ""},
	} {
		w := encode(llm.Request{Model: tc.model, ReasoningEffort: tc.effort}, "test", true)
		th, eff := "", ""
		if w.Thinking != nil {
			th = w.Thinking.Type
			if (th == "enabled") != (w.Thinking.Budget > 0) || w.Thinking.Budget >= w.MaxTokens {
				t.Errorf("%+v: %+v of %d", tc, w.Thinking, w.MaxTokens)
			}
		}
		if w.Output != nil {
			eff = w.Output.Effort
		}
		if th != tc.thinking || eff != tc.sent {
			t.Errorf("%+v: thinking %q effort %q", tc, th, eff)
		}
	}
}

func TestHistoryAfterCompaction(t *testing.T) {
	w := encode(llm.Request{Model: "claude-opus-5-6", Messages: []llm.Message{
		{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleAssistant, Content: "Summary."},
		{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "a", Name: "read", Arguments: "{}"}}}, {Role: llm.RoleTool, ToolCallID: "a"}}}, "test", true)
	if len(w.Messages) != 3 || w.Messages[0].Role != "user" || w.Messages[1].Content[0].Type != "tool_use" || w.Messages[2].Content[0].Type != "tool_result" {
		t.Fatalf("%+v", w.Messages)
	}
}

func TestModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "k" {
			w.WriteHeader(401)
			return
		}
		io.WriteString(w, `{"data":[{"id":"claude-opus-5-6","max_input_tokens":1000000}],"has_more":false}`)
	}))
	defer srv.Close()
	ms, err := (&Client{BaseURL: srv.URL, APIKey: "k"}).Models(t.Context())
	if err != nil || len(ms) != 1 || ms[0].Window != 1_000_000 || strings.Join(ms[0].ReasoningLevels(), " ") != "low medium high xhigh max" {
		t.Fatal(ms, err)
	}
	if _, err := (&Client{BaseURL: srv.URL}).Models(t.Context()); !errors.Is(err, llm.ErrListAuth) {
		t.Fatal(err)
	}
}
