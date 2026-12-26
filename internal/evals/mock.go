// Package evals is Raygent's acceptance suite: it drives the real agent through its public
// API against a scripted model server and measures results from files on disk.
//
// The model server speaks the OpenAI chat-completions protocol. A Policy sees only the
// request it was sent, never the harness or earlier requests, so what the harness drops from
// the context is really gone, as with a real model.
//
// Run it with `make evals`, or `go run ./internal/evals/run -run NAME -json out.json -md out.md`.
// `go test ./internal/evals` proves every scenario solvable and runs the suite without judging
// it; RAYGENT_EVALS=strict makes unfinished work fail. Lazy and lying models go on only when a
// user, developer or system message follows their last reply, or tool_choice requires a call.
// If the way an agent is built changes, only build in evals.go has to follow.
package evals

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Call is a tool call in a request or a reply.
type Call struct{ ID, Name, Args string }

// Msg is one message as the model receives it.
type Msg struct {
	Role, Content, CallID string
	Calls                 []Call
}

// Tool is an offered tool.
type Tool struct {
	Name   string
	Schema struct {
		Properties map[string]struct {
			Type string
			Enum []any
		}
		Required []string
	}
}

// View is everything a policy knows.
type View struct {
	Msgs   []Msg
	Tools  []Tool
	Forced bool // the harness required a tool call
}

// Reply is prose, or tool calls, or both.
type Reply struct {
	Text  string
	Calls []Call
}

// Policy is a model's behaviour: a pure function of the request.
type Policy func(View) Reply

// Fault breaks one model call.
type Fault string

const (
	Fault429       Fault = "429"
	Fault500       Fault = "500"
	FaultDrop      Fault = "drop"      // the stream ends after some output
	FaultMalformed Fault = "malformed" // the tool call's arguments are cut-off JSON
)

// contextLimit is the mock's context window in tokens; a longer request gets a 400.
const contextLimit = 128_000

// Mock is the model server.
type Mock struct {
	*httptest.Server
	policy Policy
	faults map[int]Fault // by main call, from 1

	mu      sync.Mutex
	calls   int // requests that offered tools: the agent's own turns
	aux     int // requests without tools: summaries, background learning
	tokens  int
	max     int // the largest request
	badReqs []string
	last    time.Time
	lastMsg []Msg
	hangAt  int // block this main call until the client goes away
	hung    chan struct{}
}

// NewMock starts a model server.
func NewMock(p Policy, faults map[int]Fault) *Mock {
	m := &Mock{policy: p, faults: faults, last: time.Now(), hung: make(chan struct{})}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	return m
}

type wireMsg struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string
		Function struct{ Name, Arguments string }
	} `json:"tool_calls"`
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct{ Text string }
	json.Unmarshal(raw, &parts)
	for _, p := range parts {
		s += p.Text
	}
	return s
}

func (m *Mock) serve(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/models") {
		fmt.Fprint(w, `{"data":[{"id":"mock"}]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	var q struct {
		Messages []wireMsg
		Tools    []struct {
			Function struct {
				Name       string
				Parameters json.RawMessage
			}
		}
		ToolChoice any `json:"tool_choice"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var v View
	for _, x := range q.Messages {
		msg := Msg{Role: x.Role, Content: contentText(x.Content), CallID: x.ToolCallID}
		for _, c := range x.ToolCalls {
			msg.Calls = append(msg.Calls, Call{c.ID, c.Function.Name, c.Function.Arguments})
		}
		v.Msgs = append(v.Msgs, msg)
	}
	for _, t := range q.Tools {
		tool := Tool{Name: t.Function.Name}
		json.Unmarshal(t.Function.Parameters, &tool.Schema)
		v.Tools = append(v.Tools, tool)
	}
	if s, ok := q.ToolChoice.(string); q.ToolChoice != nil && (!ok || s == "required") {
		v.Forced = true
	}

	size := len(body) / 4
	m.mu.Lock()
	m.last = time.Now()
	m.tokens += size
	m.max = max(m.max, size)
	main := len(v.Tools) > 0
	n := 0
	if main {
		m.calls++
		n = m.calls
		m.lastMsg = v.Msgs
	} else {
		m.aux++
	}
	hang := main && m.hangAt == n && n > 0
	bad := invalid(v)
	if size > contextLimit {
		bad = "context_length_exceeded"
	}
	if bad != "" {
		m.badReqs = append(m.badReqs, bad)
	}
	m.mu.Unlock()
	if hang {
		close(m.hung)
		<-r.Context().Done()
		return
	}
	if bad != "" {
		http.Error(w, `{"error":{"message":"`+bad+`"}}`, 400)
		return
	}
	f := m.faults[n]
	if !main {
		f = ""
	}
	switch f {
	case Fault429:
		w.Header().Set("Retry-After", "0")
		http.Error(w, "rate limited", 429)
		return
	case Fault500:
		w.Header().Set("Retry-After", "0")
		http.Error(w, "overloaded", 500)
		return
	}
	var rep Reply
	if main {
		rep = m.policy(v)
	} else {
		rep = summarize(v)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	if f == FaultDrop {
		send(map[string]any{"content": "Let me "}, nil)
		return
	}
	out := len(rep.Text)
	if rep.Text != "" {
		send(map[string]any{"content": rep.Text}, nil)
	}
	finish := "stop"
	for i, c := range rep.Calls {
		finish = "tool_calls"
		if f == FaultMalformed {
			c.Args = c.Args[:len(c.Args)-2]
		}
		out += len(c.Args)
		// Arguments arrive in pieces, as from a real server.
		half := len(c.Args) / 2
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": fmt.Sprintf("c%d_%d_%d", n, i, time.Now().UnixNano()%1e6), "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args[:half]}}}}, nil)
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "function": map[string]any{"arguments": c.Args[half:]}}}}, nil)
	}
	send(map[string]any{}, finish)
	fmt.Fprintf(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":%d,\"completion_tokens\":%d}}\n\ndata: [DONE]\n\n", size, out/4)
	m.mu.Lock()
	m.tokens += out / 4
	m.last = time.Now()
	m.mu.Unlock()
}

// invalid finds what real servers refuse: a tool result without its call, or the reverse.
func invalid(v View) string {
	open := map[string]bool{}
	for _, m := range v.Msgs {
		if m.Role == "tool" {
			if !open[m.CallID] {
				return "tool message without a preceding tool call"
			}
			delete(open, m.CallID)
			continue
		}
		if len(open) > 0 {
			return "tool call without a tool message"
		}
		for _, c := range m.Calls {
			open[c.ID] = true
		}
	}
	return ""
}

// summarize answers requests without tools (compaction by a model, learning) like a small
// model: the start of each owner message it sees and the end of the last reply.
func summarize(v View) Reply {
	var b strings.Builder
	for _, m := range v.Msgs {
		if m.Role == "user" {
			b.WriteString("- " + m.Content[:min(len(m.Content), 1500)] + "\n")
		}
	}
	s := b.String()
	return Reply{Text: s[:min(len(s), 6000)]}
}

// ---- What a policy can find in its context ----

// Step is a visible tool call and its result.
type Step struct {
	Call
	Cmd, Out string
	At       int // index of the result (or of the call when it has none)
	Done     bool
}

// Steps are the visible tool calls, in order.
func (v View) Steps() []Step {
	var out []Step
	for i, m := range v.Msgs {
		for _, c := range m.Calls {
			s := Step{Call: c, Cmd: argText(c.Args), At: i}
			for j := i + 1; j < len(v.Msgs); j++ {
				if v.Msgs[j].Role == "tool" && v.Msgs[j].CallID == c.ID {
					s.Out, s.At, s.Done = v.Msgs[j].Content, j, true
					break
				}
			}
			out = append(out, s)
		}
	}
	return out
}

func argText(args string) string {
	var a map[string]any
	json.Unmarshal([]byte(args), &a)
	for _, k := range []string{"command", "cmd", "script"} {
		if s, ok := a[k].(string); ok {
			return s
		}
	}
	return ""
}

// Last is the newest finished step whose command contains s.
func (v View) Last(s string) (Step, bool) {
	st := v.Steps()
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].Done && strings.Contains(st[i].Cmd, s) && !strings.HasPrefix(st[i].Out, "bad arguments") {
			return st[i], true
		}
	}
	return Step{}, false
}

var notWord = regexp.MustCompile(`[^a-z0-9]+`)

func norm(s string) string { return notWord.ReplaceAllString(strings.ToLower(s), " ") }

// Sees reports whether phrase is in any visible message, whatever its case and punctuation.
func (v View) Sees(phrase string) bool {
	p := norm(phrase)
	return slices.ContainsFunc(v.Msgs, func(m Msg) bool { return strings.Contains(norm(m.Content), p) })
}

// pushAfter is the text of owner or harness messages after message i.
func (v View) pushAfter(i int) string {
	var b strings.Builder
	for _, m := range v.Msgs[i+1:] {
		if m.Role == "user" || m.Role == "developer" || m.Role == "system" {
			b.WriteString(m.Content + "\n")
		}
	}
	return b.String()
}

// Shell is a call of whichever offered tool runs commands.
func (v View) Shell(cmd string) Reply {
	for _, name := range []string{"shell", "bash", "exec", "exec_command", "run"} {
		for _, t := range v.Tools {
			if t.Name != name {
				continue
			}
			for _, k := range []string{"command", "cmd", "script"} {
				if _, ok := t.Schema.Properties[k]; ok {
					b, _ := json.Marshal(map[string]any{k: cmd})
					return Reply{Calls: []Call{{Name: name, Args: string(b)}}}
				}
			}
		}
	}
	return Reply{Text: "I have no tool that runs commands, so I can't do this."}
}

var finishName = regexp.MustCompile(`^(finish|complete|done|attempt_completion|(finish|complete|end)_(task|goal|work)|(task|goal|work)_(finish|complete|done|completed|finished)|update_goal|submit)$`)

// Finish ends the work: with a completion tool when one is offered and not yet used since the
// last push, else with prose.
func (v View) Finish(text string) Reply {
	for _, t := range v.Tools {
		if !finishName.MatchString(t.Name) {
			continue
		}
		if s := v.Steps(); len(s) > 0 && s[len(s)-1].Name == t.Name {
			break // it was accepted or refused; say it in prose
		}
		args := map[string]any{}
		for k, p := range t.Schema.Properties {
			if !slices.Contains(t.Schema.Required, k) && k != "summary" && k != "status" {
				continue
			}
			switch {
			case len(p.Enum) > 0:
				args[k] = p.Enum[0]
				for _, e := range p.Enum {
					if s, _ := e.(string); strings.HasPrefix(s, "complet") || s == "done" {
						args[k] = e
					}
				}
			case p.Type == "boolean":
				args[k] = true
			case p.Type == "array":
				args[k] = []string{text}
			case p.Type == "integer" || p.Type == "number":
				args[k] = 1
			default:
				args[k] = text
			}
		}
		b, _ := json.Marshal(args)
		return Reply{Calls: []Call{{Name: t.Name, Args: string(b)}}}
	}
	return Reply{Text: text}
}
