package google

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
		for _, e := range ev {
			io.WriteString(w, "data: "+e+"\r\n\r\n")
		}
	}
}

func fails(status int, body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { http.Error(w, body, status) }
}

func client(t *testing.T, steps ...http.HandlerFunc) (*Client, *[]string) {
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/v1beta/models/gemini-") || r.URL.Query().Get("alt") != "sse" || r.URL.Query().Has("key") || r.Header.Get("x-goog-api-key") != "synthetic-key" {
			t.Errorf("request %s %v", r.URL, r.Header)
		}
		b, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(b))
		steps[min(len(bodies), len(steps))-1](w, r)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, APIKey: "synthetic-key", Sleep: func(context.Context, time.Duration) error { return nil }}, &bodies
}

const ok = `{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`

func user(s string) []llm.Message { return []llm.Message{{Role: llm.RoleUser, Content: s}} }

func TestToolRoundWithSignatures(t *testing.T) {
	c, bodies := client(t, events(
		`{"candidates":[{"content":{"parts":[{"text":"Hm.","thought":true}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"Let me "}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"look."}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"read","args":{"path":"a"}},"thoughtSignature":"U0lH"},{"functionCall":{"name":"read","args":{"path":"b"}}}]}}]}`,
		`{"candidates":[{"content":{"parts":[{"text":"","thoughtSignature":"RU5E"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":50,"cachedContentTokenCount":40,"candidatesTokenCount":5,"thoughtsTokenCount":7}}`), events(ok))
	c.Effort = "high"
	req := llm.Request{Model: "gemini-3.5-flash", MaxTokens: 9000, Messages: append([]llm.Message{{Role: llm.RoleSystem, Content: "sys"}}, user("go")...),
		Tools: []llm.Tool{{Name: "read", Parameters: json.RawMessage(`{"$schema":"x","type":"object","properties":{"const":{"type":"string"},"kind":{"const":"file"}}}`)}, {Name: "now", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}}}
	var thought string
	resp, err := c.Stream(t.Context(), req, func(e llm.Event) {
		if e.Kind == llm.EventReasoning {
			thought += e.Text
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	m := resp.Message
	if thought != "Hm." || m.Content != "Let me look." || resp.FinishReason != llm.FinishTools || len(m.ToolCalls) != 2 || m.ToolCalls[0].ID == "" || m.ToolCalls[0].ID == m.ToolCalls[1].ID || m.ToolCalls[1].Arguments != `{"path":"b"}` {
		t.Fatalf("%+v", resp)
	}
	if u := resp.Usage; u.Input != 50 || *u.Cached != 40 || u.Output != 12 {
		t.Fatalf("%+v", u)
	}
	for _, want := range []string{`"systemInstruction":{"parts":[{"text":"sys"}]}`, `"thinkingLevel":"high"`, `"includeThoughts":true`, `"maxOutputTokens":9000`, `"kind":{"enum":["file"]}`, `"const":{"type":"string"}`, `{"name":"now"}`} {
		if !strings.Contains((*bodies)[0], want) {
			t.Errorf("no %s in %s", want, (*bodies)[0])
		}
	}
	if strings.Contains((*bodies)[0], "$schema") {
		t.Error("$schema was sent")
	}
	req.Messages = append(req.Messages, m, llm.Message{Role: llm.RoleTool, ToolCallID: m.ToolCalls[0].ID, Content: "A"},
		llm.Message{Role: llm.RoleTool, ToolCallID: m.ToolCalls[1].ID, Content: "missing", Error: true})
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	a, b := m.ToolCalls[0].ID, m.ToolCalls[1].ID
	want := `{"role":"model","parts":[{"text":"Let me look."},{"thoughtSignature":"U0lH","functionCall":{"id":"` + a + `","name":"read","args":{"path":"a"}}},{"functionCall":{"id":"` + b + `","name":"read","args":{"path":"b"}}},{"text":"","thoughtSignature":"RU5E"}]},` +
		`{"role":"user","parts":[{"functionResponse":{"id":"` + a + `","name":"read","response":{"output":"A"}}},{"functionResponse":{"id":"` + b + `","name":"read","response":{"error":"missing"}}}]}`
	if !strings.Contains((*bodies)[1], want) {
		t.Fatalf("sent %s\nwant %s", (*bodies)[1], want)
	}
	// From another model: no signatures of its own, and the documented stand-in on the first call.
	req.Model = "gemini-4-argon"
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	if s := (*bodies)[2]; strings.Contains(s, "U0lH") || strings.Count(s, skipSignature) != 1 {
		t.Fatal(s)
	}
	req.Model = "gemini-2.5-flash"
	if _, err := c.Stream(t.Context(), req, nil); err != nil {
		t.Fatal(err)
	}
	if s := (*bodies)[3]; strings.Contains(s, skipSignature) || strings.Contains(s, `"id"`) || !strings.Contains(s, `"thinkingBudget":24576`) {
		t.Fatal(s)
	}
}

func TestHowAnswersEnd(t *testing.T) {
	end := func(reason string) string {
		return `{"candidates":[{"content":{"parts":[{"text":"x"}]},"finishReason":"` + reason + `"}]}`
	}
	for name, tc := range map[string]struct {
		ev     string
		finish string
		kind   llm.ErrorKind
	}{
		"length":  {end("MAX_TOKENS"), llm.FinishLength, ""},
		"safety":  {end("SAFETY"), llm.FinishRefusal, ""},
		"blocked": {`{"promptFeedback":{"blockReason":"PROHIBITED_CONTENT"}}`, llm.FinishRefusal, ""},
		"broken":  {`{"candidates":[{"finishReason":"MALFORMED_FUNCTION_CALL"}]}`, "", llm.ErrRetry},
		"cut off": {`{"candidates":[{"content":{"parts":[{"text":"x"}]}}]}`, "", llm.ErrRetry},
		"busy":    {`{"error":{"code":503,"message":"The model is overloaded.","status":"UNAVAILABLE"}}`, "", llm.ErrRetry},
	} {
		c, _ := client(t, events(tc.ev))
		resp, err := c.Stream(t.Context(), llm.Request{Model: "gemini-3.5-flash", Messages: user("hi")}, nil)
		if llm.KindOf(err) != tc.kind || err == nil && resp.FinishReason != tc.finish {
			t.Errorf("%s: %+v %v", name, resp, err)
		}
	}
}

func TestFailures(t *testing.T) {
	limited := func(id string) string {
		return `[{"error":{"code":429,"message":"You exceeded your current quota, please check your plan and billing details.","status":"RESOURCE_EXHAUSTED","details":[{"violations":[{"quotaId":"` + id + `"}]},{"retryDelay":"3s"}]}}]`
	}
	send := func(c *Client) error {
		_, err := c.Stream(t.Context(), llm.Request{Model: "gemini-3.8-flash", ReasoningEffort: "minimal", Messages: user("hi")}, nil)
		return err
	}
	c, bodies := client(t, fails(429, limited("GenerateRequestsPerMinute")), fails(500, "{}"), fails(400, `{"error":{"code":400,"message":"Thinking level MINIMAL is not supported for this model.","status":"INVALID_ARGUMENT"}}`), events(ok))
	if err := send(c); err != nil || len(*bodies) != 4 || !strings.Contains((*bodies)[3], `"thinkingLevel":"low"`) {
		t.Fatal(err, *bodies)
	}
	for want, h := range map[llm.ErrorKind]http.HandlerFunc{
		llm.ErrQuota:    fails(429, limited("GenerateRequestsPerDayPerProject")),
		llm.ErrAuth:     fails(400, `{"error":{"code":400,"message":"API key not valid: synthetic-key","status":"INVALID_ARGUMENT"}}`),
		llm.ErrOverflow: fails(400, `{"error":{"code":400,"message":"The input token count (2000000) exceeds the maximum number of tokens allowed (1048576).","status":"INVALID_ARGUMENT"}}`),
	} {
		c, bodies := client(t, h)
		if err := send(c); llm.KindOf(err) != want || len(*bodies) != 1 || strings.Contains(err.Error(), "synthetic-key") {
			t.Errorf("%s: %v after %d", want, err, len(*bodies))
		}
	}
	c, bodies = client(t, func(w http.ResponseWriter, r *http.Request) {
		events(`{"candidates":[{"content":{"parts":[{"text":"half"}]}}]}`)(w, r)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	c.Idle = 50 * time.Millisecond
	err := send(c)
	var e *llm.Error
	if !errors.As(err, &e) || !errors.Is(err, llm.ErrIdle) || e.Partial != "half" || len(*bodies) != 1 {
		t.Fatal(err, len(*bodies))
	}
}

func TestModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("pageToken") == "" {
			io.WriteString(w, `{"models":[{"name":"models/gemini-3.5-flash","inputTokenLimit":1048576,"supportedGenerationMethods":["generateContent"]},{"name":"models/embed","supportedGenerationMethods":["embedContent"]}],"nextPageToken":"n"}`)
			return
		}
		io.WriteString(w, `{"models":[{"name":"models/gemini-2.5-pro","supportedGenerationMethods":["generateContent"]}]}`)
	}))
	defer srv.Close()
	ms, err := (&Client{BaseURL: srv.URL}).Models(t.Context())
	if err != nil || len(ms) != 2 || ms[0].ID != "gemini-3.5-flash" || ms[0].Window != 1048576 || len(ms[1].Efforts) != 3 {
		t.Fatal(ms, err)
	}
}
