package chatgpt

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
			io.WriteString(w, "data: "+e+"\n\n")
		}
	}
}

func fails(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, body, status) }
}

// keyed runs handlers in turn (the last repeats) and records what was sent.
func keyed(t *testing.T, steps ...http.HandlerFunc) (*Client, *[]map[string]any) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		bodies = append(bodies, m)
		steps[min(len(bodies), len(steps))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{Key: "k-synthetic", API: srv.URL + "/v1", Sleep: func(context.Context, time.Duration) error { return nil }}, &bodies
}

const done = `{"type":"response.completed","response":{"status":"completed"}}`

var hi = []llm.Message{{Role: llm.RoleSystem, Content: "sys"}, {Role: llm.RoleUser, Content: "hi"}}

func TestReasoningIsReplayedInOrder(t *testing.T) {
	c, bodies := keyed(t, events(
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"ENC"}}`,
		`{"type":"response.output_text.delta","output_index":1,"delta":"Looking."}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"msg_1","phase":"commentary","content":[{"type":"output_text","text":"Looking."}]}}`,
		`{"type":"response.output_item.added","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"read","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"{\"p\":"}`,
		`{"type":"response.function_call_arguments.delta","output_index":2,"delta":"1}"}`,
		`{"type":"response.output_item.done","output_index":2,"item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"read","arguments":"{\"p\":1}"}}`,
		`{"type":"response.output_item.done","output_index":3,"item":{"type":"function_call","id":"fc_2","call_id":"c2","name":"list","arguments":""}}`,
		done), events(`{"type":"response.output_text.delta","delta":"ok"}`, done))
	resp, err := c.Stream(t.Context(), llm.Request{Model: "m", CacheKey: "laptop-1", Messages: hi}, nil)
	if err != nil || resp.FinishReason != llm.FinishTools || len(resp.Message.ToolCalls) != 2 || resp.Message.ToolCalls[0].Arguments != `{"p":1}` || resp.Message.ToolCalls[1].Arguments != "{}" {
		t.Fatalf("%+v %v", resp, err)
	}
	if b := (*bodies)[0]; b["prompt_cache_key"] != "laptop-1" || b["include"].([]any)[0] != "reasoning.encrypted_content" || b["store"] != false {
		t.Fatal(b)
	}
	if strings.Contains(string(resp.Message.State), "Looking") {
		t.Fatal("the state repeats the text")
	}
	hist := append(hi[:2:2], resp.Message, llm.Message{Role: llm.RoleTool, ToolCallID: "c1", Content: "A"}, llm.Message{Role: llm.RoleTool, ToolCallID: "c2"},
		llm.Message{Role: llm.RoleSystem, Content: "later note"})
	if _, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: hist}, nil); err != nil {
		t.Fatal(err)
	}
	b := (*bodies)[1]
	in := b["input"].([]any)
	var kinds []string
	for _, x := range in {
		kinds = append(kinds, x.(map[string]any)["type"].(string))
	}
	if got := strings.Join(kinds, " "); got != "message reasoning message function_call function_call function_call_output function_call_output message" || b["instructions"] != "sys" {
		t.Fatal(got, b["instructions"])
	}
	if m := in[2].(map[string]any); in[1].(map[string]any)["encrypted_content"] != "ENC" || m["phase"] != "commentary" || m["id"] != "msg_1" || in[3].(map[string]any)["id"] != "fc_1" || in[6].(map[string]any)["output"] != "" {
		t.Fatal(in)
	}
	// Another model never gets it; neither does a message whose text has changed since.
	for i, change := range []func(*llm.Request){func(r *llm.Request) { r.Model = "other" }, func(r *llm.Request) { r.Messages[2].Content = "Redacted." }} {
		req := llm.Request{Model: "m", Messages: append([]llm.Message(nil), hist...)}
		change(&req)
		if _, err := c.Stream(t.Context(), req, nil); err != nil {
			t.Fatal(err)
		}
		if raw, _ := json.Marshal((*bodies)[2+i]["input"]); strings.Contains(string(raw), "ENC") || strings.Contains(string(raw), "fc_1") {
			t.Fatal(string(raw))
		}
	}
}

func TestOptionalFieldsAreDroppedOnce(t *testing.T) {
	ok := events(`{"type":"response.output_text.delta","delta":"ok"}`, done)
	send := func(c *Client) error {
		_, err := c.Stream(t.Context(), llm.Request{Model: "m", CacheKey: "s", Messages: hi}, nil)
		return err
	}
	c, bodies := keyed(t, fails(400, `{"error":{"message":"Unknown parameter: 'prompt_cache_key'."}}`), ok)
	if err := errors.Join(send(c), send(c)); err != nil || len(*bodies) != 3 || (*bodies)[2]["prompt_cache_key"] != nil || (*bodies)[2]["include"] == nil {
		t.Fatal(err, *bodies)
	}
	// A refusal that names nothing.
	c, bodies = keyed(t, fails(400, `{"detail":"Bad Request"}`), ok)
	if err := errors.Join(send(c), send(c)); err != nil || len(*bodies) != 3 || (*bodies)[2]["prompt_cache_key"] != nil || (*bodies)[2]["include"] != nil {
		t.Fatal(err, *bodies)
	}
	// It was something else: reported, and the fields stay.
	c, bodies = keyed(t, fails(400, `{"detail":"Bad tool"}`))
	if err := send(c); llm.KindOf(err) != llm.ErrInvalid || len(*bodies) != 2 {
		t.Fatal(err, len(*bodies))
	}
	if _ = send(c); (*bodies)[2]["include"] == nil {
		t.Fatal("the fields were dropped for nothing")
	}
}

func TestHowAnswersEnd(t *testing.T) {
	text := `{"type":"response.output_text.delta","delta":"x"}`
	for name, tc := range map[string]struct {
		ev   []string
		want string
		kind llm.ErrorKind
	}{
		"limit":        {[]string{text, `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`}, llm.FinishLength, ""},
		"filter":       {[]string{text, `{"type":"response.incomplete","response":{"incomplete_details":{"reason":"content_filter"}}}`}, llm.FinishRefusal, ""},
		"refusal":      {[]string{`{"type":"response.refusal.delta","delta":"no"}`, done}, llm.FinishRefusal, ""},
		"not over":     {[]string{text, `{"type":"response.completed","response":{"end_turn":false}}`}, llm.FinishContinue, ""},
		"only at end":  {[]string{`{"type":"response.completed","response":{"output":[{"type":"message","content":[{"type":"output_text","text":"x"}]}]}}`}, llm.FinishStop, ""},
		"cut off":      {[]string{text}, "", llm.ErrRetry},
		"overflow":     {[]string{`{"type":"response.failed","response":{"error":{"code":"context_length_exceeded","message":"too big"}}}`}, "", llm.ErrOverflow},
		"quota":        {[]string{`{"type":"response.failed","response":{"error":{"code":"insufficient_quota","message":"no"}}}`}, "", llm.ErrQuota},
		"overloaded":   {[]string{`{"type":"error","code":"server_is_overloaded","message":"busy"}`}, "", llm.ErrRetry},
		"broken event": {[]string{`{"type":`}, "", llm.ErrRetry},
	} {
		c, _ := keyed(t, events(tc.ev...))
		resp, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: hi}, nil)
		if llm.KindOf(err) != tc.kind || err == nil && (resp.FinishReason != tc.want || resp.Message.Content == "") {
			t.Errorf("%s: %+v %v", name, resp, err)
		}
	}
}

func TestCallsWithoutIndexes(t *testing.T) {
	c, _ := keyed(t, events(
		`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"a"}}`,
		`{"type":"response.output_item.added","item":{"type":"function_call","id":"fc_2","call_id":"c2","name":"b"}}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"n\":1}"}`,
		`{"type":"response.function_call_arguments.delta","item_id":"fc_2","delta":"{\"n\":2}"}`,
		`{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"c1","name":"a","arguments":"{\"n\":1}"}}`, done))
	resp, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: hi}, nil)
	if err != nil || len(resp.Message.ToolCalls) != 2 || resp.Message.ToolCalls[0].Arguments != `{"n":1}` || resp.Message.ToolCalls[1].Arguments != `{"n":2}` {
		t.Fatalf("%+v %v", resp, err)
	}
}

func TestDroppedStreamKeepsTheText(t *testing.T) {
	c, bodies := keyed(t, fails(503, ""), func(w http.ResponseWriter, r *http.Request) {
		events(`{"type":"response.output_text.delta","delta":"half"}`)(w, r)
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	})
	_, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: hi}, nil)
	var e *llm.Error
	if !errors.As(err, &e) || e.Kind != llm.ErrRetry || e.Partial != "half" || len(*bodies) != 2 {
		t.Fatal(err, len(*bodies))
	}
}

func TestPictureResponses(t *testing.T) {
	c, bodies := keyed(t, events(`{"type":"response.output_text.delta","delta":"ok"}`, done))
	url := "data:image/jpeg;base64,/9j/2Q=="
	_, err := c.Stream(t.Context(), llm.Request{Model: "gpt-4o", Messages: []llm.Message{{Role: llm.RoleUser, Content: "inspect", ImageURL: url}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	input := (*bodies)[0]["input"].([]any)[0].(map[string]any)["content"].([]any)
	if input[0].(map[string]any)["text"] != "inspect" || input[1].(map[string]any)["type"] != "input_image" || input[1].(map[string]any)["image_url"] != url {
		t.Fatal("bad picture input")
	}
}
