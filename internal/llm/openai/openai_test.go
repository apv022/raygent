package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

func sse(chunks ...string) string {
	var b strings.Builder
	for _, c := range chunks {
		fmt.Fprintf(&b, "data: %s\n\n", c)
	}
	return b.String()
}

func TestTextAndUsage(t *testing.T) {
	body := ": keep-alive\n\n" + sse(
		`{"choices":[{"delta":{"content":"Hel"}}]}`,
		`{"choices":[{"delta":{"content":"lo"},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":8}}}`,
		`[DONE]`,
	)
	var streamed strings.Builder
	resp, err := decodeStream(strings.NewReader(body), func(e llm.Event) {
		if e.Kind == llm.EventText {
			streamed.WriteString(e.Text)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "Hello" || streamed.String() != "Hello" || resp.FinishReason != "stop" {
		t.Fatalf("got %+v, streamed %q", resp, streamed.String())
	}
	if resp.Usage == nil || resp.Usage.Input != 10 || resp.Usage.Cached == nil || *resp.Usage.Cached != 8 {
		t.Fatalf("usage = %+v", resp.Usage)
	}
}

func TestCachedTokensUnknownNotZero(t *testing.T) {
	body := sse(
		`{"choices":[{"delta":{"content":"x"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`,
		`[DONE]`,
	)
	resp, err := decodeStream(strings.NewReader(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Usage.Cached != nil {
		t.Fatalf("cached tokens should be unknown, got %d", *resp.Usage.Cached)
	}
}

func TestToolCallFragmentsByIndex(t *testing.T) {
	body := sse(
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"sol","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"cmd\":"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"[\"drive\",\"ls\"]}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"th\":\"a\"}"}}]},"finish_reason":"tool_calls"}]}`,
		`[DONE]`,
	)
	var started []string
	resp, err := decodeStream(strings.NewReader(body), func(e llm.Event) {
		if e.Kind == llm.EventToolCallStart {
			started = append(started, e.Name)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls
	if len(calls) != 2 || calls[0].Name != "sol" || calls[1].Name != "read" {
		t.Fatalf("calls = %+v", calls)
	}
	if calls[0].Arguments != `{"cmd":["drive","ls"]}` || calls[1].Arguments != `{"path":"a"}` {
		t.Fatalf("arguments = %q, %q", calls[0].Arguments, calls[1].Arguments)
	}
	if strings.Join(started, ",") != "sol,read" {
		t.Fatalf("start events = %v", started)
	}
}

func TestToolCallsWithoutIndex(t *testing.T) {
	body := sse(
		`{"choices":[{"delta":{"tool_calls":[{"id":"a","function":{"name":"read","arguments":"{\"path\":\"x\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"id":"b","function":{"name":"read","arguments":"{\"pa"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"th\":\"y\"}"}}]},"finish_reason":"tool_calls"}]}`,
	)
	resp, err := decodeStream(strings.NewReader(body), nil)
	if err != nil {
		t.Fatal(err)
	}
	calls := resp.Message.ToolCalls
	if len(calls) != 2 || calls[1].ID != "b" || calls[1].Arguments != `{"path":"y"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestTruncatedStream(t *testing.T) {
	body := sse(`{"choices":[{"delta":{"content":"partial"}}]}`)
	if _, err := decodeStream(strings.NewReader(body), nil); !errors.Is(err, ErrTruncated) {
		t.Fatalf("got %v", err)
	}
}

func TestErrorChunk(t *testing.T) {
	body := sse(`{"error":{"message":"overloaded"}}`)
	if _, err := decodeStream(strings.NewReader(body), nil); err == nil || !strings.Contains(err.Error(), "overloaded") {
		t.Fatalf("got %v", err)
	}
}

func TestClientRequestAndRetry(t *testing.T) {
	var attempts int
	var got wireRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer k-123" {
			t.Errorf("auth header = %q", r.Header.Get("Authorization"))
		}
		if attempts == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "busy", http.StatusTooManyRequests)
			return
		}
		b, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(b, &got); err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, sse(`{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, `[DONE]`))
	}))
	defer srv.Close()

	c := &Client{BaseURL: srv.URL + "/v1/", APIKey: "k-123", StreamUsage: true,
		Sleep: func(context.Context, time.Duration) error { return nil }}
	resp, err := c.Stream(context.Background(), llm.Request{
		Model: "m",
		Messages: []llm.Message{
			{Role: llm.RoleUser, Content: "hi"},
			{Role: llm.RoleAssistant, ToolCalls: []llm.ToolCall{{ID: "c1", Name: "sol", Arguments: "{}"}}},
			{Role: llm.RoleTool, ToolCallID: "c1", Content: "result"},
		},
		Tools: []llm.Tool{{Name: "sol", Description: "run sol"}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "ok" || attempts != 2 {
		t.Fatalf("content %q after %d attempts", resp.Message.Content, attempts)
	}
	if !got.Stream || got.StreamOptions == nil || !got.StreamOptions.IncludeUsage {
		t.Fatalf("stream options not sent: %+v", got)
	}
	if got.Messages[1].Content != nil {
		t.Fatal("assistant message with only tool calls should send null content")
	}
	if got.Messages[2].ToolCallID != "c1" || len(got.Tools) != 1 || string(got.Tools[0].Function.Parameters) == "" {
		t.Fatalf("encoded request = %+v", got)
	}
}

func TestClientNoRetryOn400(t *testing.T) {
	var attempts int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		http.Error(w, `{"error":"bad model"}`, http.StatusBadRequest)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	_, err := c.Stream(context.Background(), llm.Request{Model: "m"}, nil)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != 400 || attempts != 1 {
		t.Fatalf("err = %v after %d attempts", err, attempts)
	}
}

// endpoint runs handlers in turn (the last one repeats) and records the request bodies.
func endpoint(t *testing.T, steps ...http.HandlerFunc) (*Client, *[]map[string]any) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		bodies = append(bodies, m)
		steps[min(len(bodies), len(steps))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL + "/v1", APIKey: "k-synthetic", StreamUsage: true,
		Sleep: func(context.Context, time.Duration) error { return nil }}, &bodies
}

func answer(chunks ...string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, sse(chunks...)) }
}

func refuse(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, body, status) }
}

const okChunk = `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`

func user(s string) []llm.Message { return []llm.Message{{Role: llm.RoleUser, Content: s}} }

func TestParallelCallsOfOddServers(t *testing.T) {
	for name, chunks := range map[string][]string{
		"index 0 for all": {
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"p\":1}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"b","function":{"name":"list","arguments":"{\"p\":2}"}}]},"finish_reason":"stop"}]}`},
		"no index, no id": {
			`{"choices":[{"delta":{"tool_calls":[{"function":{"name":"read","arguments":"{\"p\":1}"}},{"function":{"name":"list","arguments":"{\"p\":2}"}}]},"finish_reason":"tool_calls"}]}`},
		"object arguments, odd indexes": {
			`{"choices":[{"delta":{"tool_calls":[{"index":-1,"id":"a","function":{"name":"read","arguments":{"p":1}}},{"index":99999999,"id":"b","function":{"name":"list","arguments":{"p":2}}}]},"finish_reason":"tool_calls"}]}`},
		"finished calls repeated": {
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"p\""}},{"index":1,"id":"b","function":{"name":"list","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":":1}"}},{"index":1,"function":{"arguments":"{\"p\":2}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"read","arguments":"{\"p\":1}"}},{"index":1,"id":"b","function":{"name":"list","arguments":"{\"p\":2}"}}]},"finish_reason":"tool_calls"}]}`},
		"not streamed": {
			`{"choices":[{"message":{"content":null,"tool_calls":[{"id":"a","function":{"name":"read","arguments":"{\"p\":1}"}},{"id":"b","function":{"name":"list","arguments":"{\"p\":2}"}}]},"finish_reason":"tool_calls"}]}`},
	} {
		resp, err := decodeStream(strings.NewReader(sse(chunks...)), nil)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		c := resp.Message.ToolCalls
		if len(c) != 2 || c[0].Name != "read" || c[0].Arguments != `{"p":1}` || c[1].Name != "list" || c[1].Arguments != `{"p":2}` ||
			c[0].ID == "" || c[1].ID == "" || c[0].ID == c[1].ID || resp.FinishReason != llm.FinishTools {
			t.Errorf("%s: %+v %s", name, c, resp.FinishReason)
		}
	}
}

func TestFinishReasons(t *testing.T) {
	for in, want := range map[string]string{"stop": "stop", "eos": "stop", "length": "length", "content_filter": "refusal", "function_call": "stop"} {
		resp, err := decodeStream(strings.NewReader(sse(`{"choices":[{"delta":{"content":"x"},"finish_reason":"`+in+`"}]}`)), nil)
		if err != nil || resp.FinishReason != want {
			t.Errorf("%s: %+v %v", in, resp, err)
		}
	}
	// Cut at the limit: the half-written call is handed over as it is, never repaired.
	resp, err := decodeStream(strings.NewReader(sse(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","function":{"name":"write","arguments":"{\"text\":\"half"}}]},"finish_reason":"length"}]}`, `[DONE]`)), nil)
	if err != nil || resp.FinishReason != llm.FinishLength || resp.Message.ToolCalls[0].Arguments != `{"text":"half` {
		t.Fatalf("%+v %v", resp, err)
	}
	if _, err = decodeStream(strings.NewReader(sse(`{"choices":[{"delta":{},"finish_reason":"error"}]}`)), nil); llm.KindOf(err) != llm.ErrRetry {
		t.Fatal(err)
	}
}

func TestFailuresAreClassified(t *testing.T) {
	c, bodies := endpoint(t, refuse(500, "boom"), refuse(503, "loading"), answer(okChunk))
	if _, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: user("hi")}, nil); err != nil || len(*bodies) != 3 {
		t.Fatal(err, len(*bodies))
	}
	for want, h := range map[llm.ErrorKind]http.HandlerFunc{
		llm.ErrQuota:    refuse(429, `{"error":{"code":"insufficient_quota","message":"check your billing"}}`),
		llm.ErrAuth:     refuse(401, `{"error":{"message":"Incorrect API key k-synthetic"}}`),
		llm.ErrOverflow: refuse(400, `{"error":{"code":"context_length_exceeded","message":"maximum context length is 8192 tokens"}}`),
	} {
		c, bodies = endpoint(t, h)
		_, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: user("hi")}, nil)
		if llm.KindOf(err) != want || len(*bodies) != 1 || strings.Contains(err.Error(), "k-synthetic") {
			t.Errorf("%s: %v after %d", want, err, len(*bodies))
		}
	}
	// Output, then the connection drops: one request, and the loop gets the text so far.
	c, bodies = endpoint(t, answer(`{"choices":[{"delta":{"content":"half"}}]}`))
	_, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: user("hi")}, nil)
	var e *llm.Error
	if !errors.As(err, &e) || e.Kind != llm.ErrRetry || e.Partial != "half" || len(*bodies) != 1 {
		t.Fatal(err, len(*bodies))
	}
}

func TestRefusedFieldsAreLeftOutOnce(t *testing.T) {
	c, bodies := endpoint(t,
		refuse(400, `{"error":{"message":"Unsupported parameter: 'max_tokens'. Use 'max_completion_tokens' instead."}}`),
		refuse(400, `{"error":{"message":"unknown field stream_options"}}`),
		answer(okChunk))
	for range 2 {
		if _, err := c.Stream(t.Context(), llm.Request{Model: "m", MaxTokens: 100, Messages: user("hi")}, nil); err != nil {
			t.Fatal(err)
		}
	}
	last := (*bodies)[3]
	if len(*bodies) != 4 || last["max_tokens"] != nil || last["max_completion_tokens"] != 100.0 || last["stream_options"] != nil || last["prompt_cache_key"] != nil {
		t.Fatal(len(*bodies), last)
	}
}

func TestReasoningGoesBackToItsOwnModelOnly(t *testing.T) {
	c, bodies := endpoint(t, answer(
		`{"choices":[{"delta":{"reasoning_content":"think "}}]}`,
		`{"choices":[{"delta":{"reasoning_content":"hard"}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","extra_content":{"google":{"thought_signature":"c2ln"}},"function":{"name":"read","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`),
		answer(okChunk), answer(okChunk), refuse(400, `{"error":"property 'reasoning_content' is unsupported"}`), answer(okChunk))
	resp, err := c.Stream(t.Context(), llm.Request{Model: "m", Messages: user("hi")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	hist := append(user("hi"), resp.Message, llm.Message{Role: llm.RoleTool, ToolCallID: "a", Content: "x"})
	sent := func(model string) map[string]any {
		if _, err := c.Stream(t.Context(), llm.Request{Model: model, Messages: hist}, nil); err != nil {
			t.Fatal(err)
		}
		return (*bodies)[len(*bodies)-1]["messages"].([]any)[1].(map[string]any)
	}
	m := sent("m")
	if m["reasoning_content"] != "think hard" || m["tool_calls"].([]any)[0].(map[string]any)["extra_content"] == nil {
		t.Fatal(m)
	}
	if m := sent("other"); m["reasoning_content"] != nil || m["tool_calls"].([]any)[0].(map[string]any)["extra_content"] != nil {
		t.Fatal(m)
	}
	if m := sent("m"); m["reasoning_content"] != nil || len(*bodies) != 5 {
		t.Fatal(m, len(*bodies))
	}
}

func TestOpenRouterReasoningDetailsMerge(t *testing.T) {
	resp, err := decodeStream(strings.NewReader(sse(
		`{"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","index":0,"text":"a"}]}}]}`,
		`{"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","index":0,"text":"b","signature":"s"}]}}]}`,
		`{"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.encrypted","index":1,"data":"d"}]},"finish_reason":"stop"}]}`)), nil)
	if err != nil {
		t.Fatal(err)
	}
	var st state
	if json.Unmarshal(resp.Message.State, &st) != nil || len(st.Details) != 2 || !strings.Contains(string(st.Details[0]), `"text":"ab"`) || !strings.Contains(string(st.Details[0]), `"signature":"s"`) {
		t.Fatal(string(resp.Message.State))
	}
}
