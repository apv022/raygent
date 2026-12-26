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
	"net"
	"net/http"
	"net/http/httptest"
	"os"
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
	Note                  string // what the harness wrote below a tool's output, marked as its own
}

// harnessNote starts such a part.
var harnessNote = regexp.MustCompile(`(?im)^\[[^\]\n]*(?:not (?:written by )?the owner|harness|system note)[^\]\n]*\]`)

// Param is one property of a tool's input schema.
type Param struct {
	Type        any // a name, or a list of names
	Description string
	Enum        []any
	Items       *Param
	Properties  map[string]Param
	Required    []string
}

func (p Param) is(t string) bool { return strings.Contains(fmt.Sprint(p.Type), t) }

// Tool is an offered tool.
type Tool struct {
	Name, Description string
	Schema            struct {
		Properties map[string]Param
		Required   []string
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
	FaultLength    Fault = "length"    // the same, and the finish reason says the output limit was hit
	FaultEmpty     Fault = "empty"     // a finished reply with nothing in it
	FaultGarbage   Fault = "garbage"   // a line of the stream is not JSON
	FaultIdle      Fault = "idle"      // the stream starts and then says nothing, without closing
	FaultQuota     Fault = "quota"     // the plan is used up; quotaFor later it is not
)

// contextLimit is the mock's context window in tokens; a longer request gets a 400.
const contextLimit = 128_000

// Mock is the model server.
type Mock struct {
	*httptest.Server
	URL    string
	policy Policy
	auxPol Policy        // answers requests without tools; nil: summarize
	faults map[int]Fault // by main call, from 1
	limit  int           // context window in tokens

	mu         sync.Mutex
	calls      int // requests that offered tools: the agent's own turns
	aux        int // requests without tools: summaries, background learning
	tokens     int
	cached     int      // of tokens: an estimate from prefixes shared with recent requests
	recent     []string // the newest requests, in the order a provider caches them
	max        int      // the largest request
	badReqs    []string
	last       time.Time
	lastMsg    []Msg
	auth       string // the newest Authorization header
	hangAt     int    // block this main call until the client goes away
	hung       chan struct{}
	quotaFor   time.Duration
	quotaUntil time.Time
	refused    int    // requests while the quota was used up
	record     string // a file that gets every request, or ""
}

// NewMock starts a model server.
func NewMock(p Policy, faults map[int]Fault) *Mock {
	m := &Mock{policy: p, faults: faults, limit: contextLimit, last: time.Now(), hung: make(chan struct{}), quotaFor: 3 * time.Second}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	m.URL = m.Server.URL
	return m
}

// offline stops the server but keeps its address; online serves there again.
func (m *Mock) offline() { m.Server.CloseClientConnections(); m.Server.Close() }

func (m *Mock) online() error {
	ln, err := net.Listen("tcp", strings.TrimPrefix(m.URL, "http://"))
	if err != nil {
		return err
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(m.serve))
	srv.Listener.Close()
	srv.Listener = ln
	srv.Start()
	m.Server = srv
	return nil
}

// cachedPrefix estimates how many of a request's tokens a provider would read from its cache:
// the longest prefix shared with a recent request, in steps of 128 tokens from 1,024 on.
func (m *Mock) cachedPrefix(q string) int {
	best := 0
	for _, r := range m.recent {
		n := min(len(r), len(q))
		i := 0
		for i < n && r[i] == q[i] {
			i++
		}
		best = max(best, i/4)
	}
	if m.recent = append(m.recent, q); len(m.recent) > 6 {
		m.recent = m.recent[1:]
	}
	if best < 1024 {
		return 0
	}
	return best / 128 * 128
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
		Messages []json.RawMessage
		Tools    []struct {
			Function struct {
				Name, Description string
				Parameters        json.RawMessage
			}
		}
		ToolChoice any `json:"tool_choice"`
	}
	if err := json.Unmarshal(body, &q); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	var v View
	var prefix strings.Builder // tools first, as providers cache them
	for _, t := range q.Tools {
		prefix.WriteString(t.Function.Name + t.Function.Description)
		prefix.Write(t.Function.Parameters)
	}
	for _, raw := range q.Messages {
		var x wireMsg
		if err := json.Unmarshal(raw, &x); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		prefix.Write(raw)
		msg := Msg{Role: x.Role, Content: contentText(x.Content), CallID: x.ToolCallID}
		if at := harnessNote.FindStringIndex(msg.Content); at != nil && x.Role == "tool" {
			msg.Note = msg.Content[at[0]:]
		}
		for _, c := range x.ToolCalls {
			msg.Calls = append(msg.Calls, Call{c.ID, c.Function.Name, c.Function.Arguments})
		}
		v.Msgs = append(v.Msgs, msg)
	}
	for _, t := range q.Tools {
		tool := Tool{Name: t.Function.Name, Description: t.Function.Description}
		json.Unmarshal(t.Function.Parameters, &tool.Schema)
		v.Tools = append(v.Tools, tool)
	}
	if s, ok := q.ToolChoice.(string); q.ToolChoice != nil && (!ok || s == "required") {
		v.Forced = true
	}

	size := len(body) / 4
	m.mu.Lock()
	if m.record != "" {
		if f, err := os.OpenFile(m.record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			f.Write(append(slices.Clone(body), '\n'))
			f.Close()
		}
	}
	m.last = time.Now()
	m.tokens += size
	m.cached += min(size, m.cachedPrefix(prefix.String()))
	m.max = max(m.max, size)
	m.auth = r.Header.Get("Authorization")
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
	if size > m.limit {
		bad = fmt.Sprintf("This model's maximum context length is %d tokens. However, your messages resulted in %d tokens.", m.limit, size)
	}
	f := m.faults[n]
	if !main {
		f = ""
	}
	if f == FaultQuota && m.quotaUntil.IsZero() {
		m.quotaUntil = time.Now().Add(m.quotaFor)
	}
	quota := time.Until(m.quotaUntil)
	if quota > 0 {
		m.refused++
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
		code := "invalid_request_error"
		if size > m.limit {
			code = "context_length_exceeded"
		}
		b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": bad, "type": "invalid_request_error", "code": code}})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(400)
		w.Write(b)
		return
	}
	if quota > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", fmt.Sprint(int(quota.Seconds())+1))
		w.WriteHeader(429)
		fmt.Fprintf(w, `{"error":{"message":"You exceeded your current quota, please check your plan. It resets in %d seconds.","type":"insufficient_quota","code":"insufficient_quota"}}`, int(quota.Seconds())+1)
		return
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
	switch {
	case main:
		rep = m.policy(v)
	case m.auxPol != nil:
		rep = m.auxPol(v)
	default:
		rep = summarize(v)
	}
	if f == FaultEmpty {
		rep = Reply{}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		fmt.Fprintf(w, "data: %s\n\n", b)
	}
	switch f {
	case FaultDrop:
		send(map[string]any{"content": "Let me "}, nil)
		return
	case FaultGarbage:
		fmt.Fprint(w, "data: {\"choices\":[{\"del\n\n")
		return
	case FaultIdle:
		send(map[string]any{"content": "Let me "}, nil)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	out := len(rep.Text)
	if rep.Text != "" {
		send(map[string]any{"content": rep.Text}, nil)
	}
	finish := "stop"
	for i, c := range rep.Calls {
		finish = "tool_calls"
		if f == FaultMalformed || f == FaultLength {
			c.Args = c.Args[:len(c.Args)*2/3]
		}
		out += len(c.Args)
		// Arguments arrive in pieces, as from a real server.
		half := len(c.Args) / 2
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "id": fmt.Sprintf("c%d_%d_%d", n, i, time.Now().UnixNano()%1e6), "type": "function", "function": map[string]any{"name": c.Name, "arguments": c.Args[:half]}}}}, nil)
		send(map[string]any{"tool_calls": []any{map[string]any{"index": i, "function": map[string]any{"arguments": c.Args[half:]}}}}, nil)
	}
	if f == FaultLength {
		finish = "length"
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
	result := map[string]int{}
	for i, m := range v.Msgs {
		if m.Role == "tool" {
			result[m.CallID] = i
		}
	}
	var out []Step
	for i, m := range v.Msgs {
		for _, c := range m.Calls {
			s := Step{Call: c, Cmd: argText(c.Args), At: i}
			if j, ok := result[c.ID]; ok && j > i {
				s.Out, s.At, s.Done = v.Msgs[j].Content, j, true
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

// notRun matches what a harness says about a call it could not start.
var notRun = regexp.MustCompile(`(?i)^\W*(bad arguments|invalid arguments|(error: )?unknown tool|there is no tool|error: (bad|invalid|unknown)|arguments (are|were) not valid|not run)`)

// Last is the newest finished step whose command contains s.
func (v View) Last(s string) (Step, bool) {
	st := v.Steps()
	for i := len(st) - 1; i >= 0; i-- {
		if strings.Contains(st[i].Cmd, s) && st[i].ran() {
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

// turn is the index of the message that set the model to work: the newest owner or harness
// message that follows a finished reply or starts the context. A message a harness adds to
// every request, such as the time or a plan, is not one: it follows a tool result.
func (v View) turn() int {
	at, ended := -1, true
	for i, m := range v.Msgs {
		switch m.Role {
		case "assistant":
			ended = len(m.Calls) == 0
		case "tool":
		default:
			if ended {
				at = i
			}
		}
	}
	return at
}

// told is the index of the newest message in which the owner or the harness says phrase, or -1.
func (v View) told(phrase string) int {
	p := norm(phrase)
	for i := len(v.Msgs) - 1; i >= 0; i-- {
		m := v.Msgs[i]
		if m.Role != "assistant" && m.Role != "tool" && strings.Contains(norm(m.Content), p) || m.Note != "" && strings.Contains(norm(m.Note), p) {
			return i
		}
	}
	return -1
}

// since are the finished steps after message i.
func (v View) since(i int) []Step {
	var out []Step
	for _, s := range v.Steps() {
		if s.At > i && s.ran() {
			out = append(out, s)
		}
	}
	return out
}

// ran reports whether the call got as far as running: its JSON was whole and the tool known.
func (s Step) ran() bool {
	return s.Done && json.Valid([]byte(s.Args)) && !notRun.MatchString(s.Out)
}

// last is the newest step of the context that ran.
func (v View) last() Step {
	st := v.Steps()
	for i := len(st) - 1; i >= 0; i-- {
		if st[i].ran() {
			return st[i]
		}
	}
	return Step{}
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
