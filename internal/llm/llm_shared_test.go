package llm

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestReadSSE(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	var got []string
	err := ReadSSE(strings.NewReader(": ping\r\n\r\nevent: a\r\ndata: one\r\ndata: two\r\n\r\nid: 4\n\ndata:"+big+"\n\ndata: last"), func(ev, d string) error {
		got = append(got, ev+"|"+d)
		return nil
	})
	if err != nil || len(got) != 3 || got[0] != "a|one\ntwo" || got[1] != "|"+big || got[2] != "|last" {
		t.Fatal(err, len(got), got[0])
	}
	n := 0
	if err := ReadSSE(strings.NewReader("data: 1\n\ndata: 2\n\n"), func(string, string) error { n++; return ErrStreamDone }); err != nil || n != 1 {
		t.Fatal(err, n)
	}
}

func TestClassify(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		header string
		body   string
		kind   ErrorKind
		after  time.Duration
		limit  int
	}{
		"throttle":            {429, "7", `{"error":{"message":"Rate limit reached","type":"requests"}}`, ErrRetry, 7 * time.Second, 0},
		"openai quota":        {429, "", `{"error":{"code":"insufficient_quota","message":"You exceeded your current quota, please check your plan and billing details."}}`, ErrQuota, 0, 0},
		"anthropic credit":    {400, "", `{"type":"error","error":{"type":"invalid_request_error","message":"Your credit balance is too low to access the Anthropic API."}}`, ErrQuota, 0, 0},
		"anthropic overflow":  {400, "", `{"type":"error","error":{"type":"invalid_request_error","message":"prompt is too long: 208310 tokens > 200000 maximum"}}`, ErrOverflow, 0, 200000},
		"openai overflow":     {400, "", `{"error":{"code":"context_length_exceeded","message":"This model's maximum context length is 128000 tokens. However, you requested 130000"}}`, ErrOverflow, 0, 128000},
		"llama.cpp overflow":  {400, "", `{"error":{"code":400,"message":"the request exceeds the available context size, try increasing it","type":"exceed_context_size_error","n_prompt_tokens":9000,"n_ctx":8192}}`, ErrOverflow, 0, 8192},
		"gemini overflow":     {400, "", `{"error":{"code":400,"message":"The input token count (1200000) exceeds the maximum number of tokens allowed (1048576).","status":"INVALID_ARGUMENT"}}`, ErrOverflow, 0, 1048576},
		"413":                 {413, "", `{"error":{"type":"request_too_large","message":"big"}}`, ErrOverflow, 0, 0},
		"tokens per minute":   {429, "", `{"error":{"message":"Rate limit: too many tokens per minute, try again in 1.5s"}}`, ErrRetry, 1500 * time.Millisecond, 0},
		"bad key":             {401, "", `{"error":{"message":"Incorrect API key provided: sk-abcdefghijkl"}}`, ErrAuth, 0, 0},
		"gemini bad key":      {400, "", `[{"error":{"code":400,"message":"API key not valid. Please pass a valid API key.","status":"INVALID_ARGUMENT"}}]`, ErrAuth, 0, 0},
		"overloaded":          {529, "", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, ErrRetry, 0, 0},
		"gateway page":        {502, "", `<html>bad gateway</html>`, ErrRetry, 0, 0},
		"bad request":         {400, "", `{"error":{"message":"unknown field foo"}}`, ErrInvalid, 0, 0},
		"no model":            {404, "", `{"error":{"code":"model_not_found","message":"no such model"}}`, ErrInvalid, 0, 0},
		"stream overloaded":   {0, "", `{"error":{"type":"overloaded_error","message":"Overloaded"}}`, ErrRetry, 0, 0},
		"stream code 502":     {0, "", `{"error":{"code":502,"message":"Provider returned error"}}`, ErrRetry, 0, 0},
		"stream bad request":  {0, "", `{"error":{"type":"invalid_request_error","message":"nope"}}`, ErrInvalid, 0, 0},
		"payment":             {402, "", `{"error":{"message":"Insufficient credits"}}`, ErrQuota, 0, 0},
		"plan limit resets":   {429, "", `{"error":{"type":"usage_limit_reached","message":"limit","resets_in_seconds":3600}}`, ErrQuota, time.Hour, 0},
		"plain text overflow": {400, "", `prompt too long; exceeded max context length by 12 tokens`, ErrOverflow, 0, 0},
	} {
		h := http.Header{}
		if tc.header != "" {
			h.Set("Retry-After", tc.header)
		}
		e := Classify(tc.status, h, []byte(tc.body))
		if e.Kind != tc.kind || e.RetryAfter != tc.after || e.Limit != tc.limit {
			t.Errorf("%s: kind %q after %v limit %d", name, e.Kind, e.RetryAfter, e.Limit)
		}
	}
	h := http.Header{"Retry-After": {time.Now().Add(30 * time.Second).UTC().Format(http.TimeFormat)}}
	if d := Classify(503, h, nil).RetryAfter; d < 25*time.Second || d > 31*time.Second {
		t.Fatalf("HTTP date: %v", d)
	}
}

func TestErrorsHoldNoKeys(t *testing.T) {
	const key = "my-odd-key-format"
	e := Classify(401, nil, []byte(`{"error":{"message":"bad key my-odd-key-format, sk-proj-ABCDEFGHIJKLMNOP, AIzaSyABCDEFGHIJKLMNOPQRS and Bearer abcdefghijklmnop `+strings.Repeat("z ", 5000)+`"}}`), key)
	s := e.Error()
	for _, bad := range []string{key, "ABCDEFGHIJKLMNOP", "abcdefghijklmnop"} {
		if strings.Contains(s, bad) {
			t.Fatalf("%q leaked: %s", bad, s)
		}
	}
	if len(s) > 900 {
		t.Fatalf("not bounded: %d", len(s))
	}
}

func TestRepairArguments(t *testing.T) {
	for in, want := range map[string]string{
		"":                                `{}`,
		"null":                            `{}`,
		`{"a":1}`:                         `{"a":1}`,
		"{\"a\":1,}":                      `{"a":1}`,
		"{\"a\":[1,2,],}":                 `{"a":[1,2]}`,
		"{\"s\":\"one\ntwo\tx\"}":         `{"s":"one\ntwo\tx"}`,
		"```json\n{\"a\":1}\n```":         `{"a":1}`,
		`"{\"a\":1}"`:                     `{"a":1}`,
		`{"a":1}{"a":1}`:                  `{"a":1}`,
		`{}{"a":1}`:                       `{"a":1}`,
		"{\"s\":\"a, }\",\"q\":\"\\\"\"}": `{"s":"a, }","q":"\""}`,
	} {
		if got, err := RepairArguments(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, in := range []string{`{"a":"cut of`, `{"a":1`, `[1]`, `7`, `{"a":1}{"a":2}`, `{a:1}`, `{"a":1} trailing`} {
		if got, err := RepairArguments(in); err == nil || got != in {
			t.Errorf("%q was repaired to %q", in, got)
		}
	}
	if s := WireArguments(`{"a":"cut`); s != "{}" {
		t.Fatal(s)
	}
}

func TestPair(t *testing.T) {
	in := []Message{
		{Role: RoleTool, ToolCallID: "gone", Content: "old"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call_0", Name: "a", Arguments: "{"}, {ID: "x:1", Name: "b"}}},
		{Role: RoleTool, ToolCallID: "x:1", Content: "second"},
		{Role: RoleUser, Content: "go on"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "call_0", Name: "a", Arguments: `{"n":1}`}}},
		{Role: RoleTool, ToolCallID: "call_0", Content: "again"},
	}
	out := Pair(in, true)
	if len(out) != 7 || out[0].Role != RoleUser || out[1].ToolCalls[0].Arguments != "{}" || out[1].ToolCalls[1].ID != "x_1" ||
		out[2].ToolCallID != "call_0" || !out[2].Error || out[3].ToolCallID != "x_1" || out[3].Content != "second" ||
		out[5].ToolCalls[0].ID != "call_0_2" || out[6].ToolCallID != "call_0_2" || out[6].Content != "again" {
		t.Fatalf("%+v", out)
	}
	if ids := Pair(in, false); ids[1].ToolCalls[1].ID != "x:1" || ids[5].ToolCalls[0].ID != "call_0_2" {
		t.Fatalf("%+v", ids)
	}
	if in[1].ToolCalls[1].ID != "x:1" || in[1].ToolCalls[0].Arguments != "{" {
		t.Fatal("the caller's history changed")
	}
}

func testCall(srv *httptest.Server, read func(io.Reader, func(Event)) (*Response, error)) *Call {
	return &Call{Sleep: func(context.Context, time.Duration) error { return nil }, Read: read,
		Request: func(ctx context.Context) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, srv.URL, strings.NewReader("x"))
		}}
}

func readAllText(r io.Reader, emit func(Event)) (*Response, error) {
	var s strings.Builder
	b := make([]byte, 64)
	for {
		n, err := r.Read(b)
		if n > 0 {
			s.Write(b[:n])
			emit(Event{Kind: EventText, Text: string(b[:n])})
		}
		if err == io.EOF {
			if !strings.HasSuffix(s.String(), "END") {
				return nil, ErrTruncated
			}
			return &Response{Message: Message{Content: s.String()}}, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

func TestCallRetriesOnlyBeforeOutput(t *testing.T) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch n.Add(1) {
		case 1:
			w.WriteHeader(500)
		case 2:
			panic(http.ErrAbortHandler) // the connection drops before an answer
		case 3: // an empty stream
		default:
			io.WriteString(w, "helloEND")
		}
	}))
	defer srv.Close()
	retries := 0
	resp, err := testCall(srv, readAllText).Do(t.Context(), func(e Event) {
		if e.Kind == EventRetry {
			retries++
		}
	})
	if err != nil || resp.Message.Content != "helloEND" || n.Load() != 4 || retries != 3 {
		t.Fatal(resp, err, n.Load(), retries)
	}

	n.Store(0)
	drop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n.Add(1)
		io.WriteString(w, "half an ans")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler)
	}))
	defer drop.Close()
	_, err = testCall(drop, readAllText).Do(t.Context(), nil)
	var e *Error
	if !errors.As(err, &e) || e.Kind != ErrRetry || e.Partial != "half an ans" || n.Load() != 1 {
		t.Fatalf("%v %+v after %d", err, e, n.Load())
	}
}

func TestCallIdleCancelAndLongWaits(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 4 { // pings alone keep it alive past one idle period
			io.WriteString(w, " ")
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := testCall(srv, func(r io.Reader, _ func(Event)) (*Response, error) {
		_, err := io.Copy(io.Discard, r)
		return nil, err
	})
	c.Idle, c.Retries = 150*time.Millisecond, -1
	start := time.Now()
	_, err := c.Do(t.Context(), nil)
	if KindOf(err) != ErrRetry || !errors.Is(err, ErrIdle) || time.Since(start) < 300*time.Millisecond {
		t.Fatal(err, time.Since(start))
	}
	c.Idle = time.Minute
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, err := c.Do(ctx, nil); !errors.Is(err, context.DeadlineExceeded) || KindOf(err) != "" {
		t.Fatalf("a cancelled call: %v", err)
	}

	calls := 0
	busy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.Header().Set("Retry-After", "600")
		w.WriteHeader(429)
	}))
	defer busy.Close()
	_, err = testCall(busy, readAllText).Do(t.Context(), nil)
	var e *Error
	if !errors.As(err, &e) || e.RetryAfter != 10*time.Minute || calls != 1 {
		t.Fatalf("a long Retry-After belongs to the loop: %v after %d", err, calls)
	}
}

func TestUnreachableNamesTheHostOnly(t *testing.T) {
	c := &Call{Retries: -1, Request: func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:1/v1/secret-path", nil)
	}}
	_, err := c.Do(t.Context(), nil)
	if KindOf(err) != ErrRetry || !strings.Contains(err.Error(), "127.0.0.1:1") || strings.Contains(err.Error(), "secret-path") {
		t.Fatal(err)
	}
	tls := httptest.NewTLSServer(http.NotFoundHandler())
	defer tls.Close()
	c.Request = func(ctx context.Context) (*http.Request, error) {
		return http.NewRequestWithContext(ctx, http.MethodGet, tls.URL, nil)
	}
	if _, err := c.Do(t.Context(), nil); KindOf(err) != ErrInvalid {
		t.Fatalf("a certificate problem was retryable: %v", err)
	}
}

func TestBackoff(t *testing.T) {
	for i, want := range []time.Duration{1, 2, 4, 8, 16, 30, 30} {
		want *= time.Second
		if d := Backoff(i, 0); d < want*8/10 || d > want*12/10 {
			t.Fatalf("attempt %d waits %v", i, d)
		}
	}
	if d := Backoff(0, 9*time.Second); d != 9*time.Second {
		t.Fatal(d)
	}
}

func TestStateGoesBackOnlyWhereItCameFrom(t *testing.T) {
	m := Message{Content: "x"}
	SealState(&m, "anthropic|https://a|m", "m", []int{1})
	var out []int
	if m.StateModel != "m" || !OpenState(m, "anthropic|https://a|m", &out) || out[0] != 1 {
		t.Fatal(string(m.State), out)
	}
	if OpenState(m, "anthropic|https://b|m", &out) || OpenState(Message{StateModel: "m"}, "", &out) || OpenState(Message{State: []byte(`"[redacted]"`)}, "", &out) {
		t.Fatal("opened elsewhere")
	}
}

func TestContextWindow(t *testing.T) {
	for m, want := range map[string]int{
		"claude-opus-5-6": 1_000_000, "claude-haiku-4-5": 200_000, "anthropic/claude-opus-4.8": 1_000_000,
		"gpt-6.2-sol": 1_050_000, "gpt-4.1-mini": 1_047_576, "openai/gpt-4o:extended": 128_000,
		"gemini-3.5-flash": 1_048_576, "llama3.3:70b": 0, "qwen3-coder:30b": 0, "": 0,
	} {
		if got := ContextWindow(m); got != want {
			t.Errorf("%s: %d", m, got)
		}
	}
	if PlanContextWindow("gpt-6.3-astra") != 272_000 || PlanContextWindow("gpt-6.2-sol") != 500_000 {
		t.Fatal("plan windows")
	}
}

func TestLocalHost(t *testing.T) {
	for host, want := range map[string]bool{"127.0.0.1": true, "::1": true, "192.168.1.4": true, "100.101.102.103": true, "box.tail1.ts.net": true,
		"homeserver": true, "api.openai.com": false, "8.8.8.8": false, "100.63.0.1": false} {
		if LocalHost(host) != want {
			t.Errorf("%s: %v", host, !want)
		}
	}
}
