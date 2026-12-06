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

func TestBackoff(t *testing.T) {
	if d := backoff(0, "5"); d != 5*time.Second {
		t.Fatalf("Retry-After ignored: %v", d)
	}
	if d := backoff(2, ""); d != 4*time.Second {
		t.Fatalf("exponential backoff = %v", d)
	}
	if d := backoff(0, "9999"); d != time.Minute {
		t.Fatalf("Retry-After not capped: %v", d)
	}
}
