package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/llm"
)

// Context trimming. The session history and its log are never changed by this: only the copy
// sent to the model is shortened, and result_read gives any shortened result back in full.
//
// Nothing is touched while the conversation fits comfortably, however many messages or tasks
// it has: a model that loses the file it just read has to read it again. Past trimAt of the
// model's window, results and arguments older than the newest trimProtect tokens become short
// stubs that keep their start, end and exit status. The boundary then stays where it is until
// the limit is reached again, so the provider's prompt cache keeps matching in between.
const (
	trimAt          = 0.6    // share of the window at which old output is shortened
	trimProtect     = 40_000 // newest tokens that always stay whole (less on a small window)
	trimMinFree     = 0.1    // share of the window a pass must free to be worth losing the cache
	trimMinResult   = 1500   // shorter results stay
	trimMinArgs     = 1500   // shorter arguments stay
	trimMinReply    = 12_000 // shorter replies stay
	trimSkillResult = 12_000 // a procedure being followed stays unless it is huge
)

// callIndex finds the call a result answers.
func callIndex(h []llm.Message) map[string]llm.ToolCall {
	m := map[string]llm.ToolCall{}
	for _, x := range h {
		for _, c := range x.ToolCalls {
			m[c.ID] = c
		}
	}
	return m
}

// recentFrom is the index of the first of the newest messages that together hold about keep
// tokens. It never separates a tool call from its results.
func recentFrom(h []llm.Message, keep int) int {
	i, n := len(h), 0
	for i > 0 {
		n += estimateTokens("", h[i-1:i])
		if n > keep && i < len(h) {
			break
		}
		i--
	}
	for i > 0 && i < len(h) && h[i].Role == llm.RoleTool {
		i--
	}
	return i
}

// trimView returns the history with everything before upTo shortened. It never modifies h.
func trimView(h []llm.Message, upTo int) []llm.Message {
	if upTo <= 0 {
		return h
	}
	upTo = min(upTo, len(h))
	// The newest long reply is the page or document the owner is likely to ask to change.
	keepReply := -1
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == llm.RoleAssistant && len(h[i].Content) > trimMinReply {
			keepReply = i
			break
		}
	}
	calls := callIndex(h[:upTo])
	out := append(make([]llm.Message, 0, len(h)), h...)
	for i := range out[:upTo] {
		out[i] = trimMessage(out[i], calls[out[i].ToolCallID], i == keepReply)
	}
	return out
}

func trimMessage(m llm.Message, call llm.ToolCall, keepReply bool) llm.Message {
	switch m.Role {
	case llm.RoleTool:
		limit := trimMinResult
		if call.Name == "skill_read" {
			limit = trimSkillResult
		}
		if len(m.Content) > limit {
			m.Content = stub(m.ToolCallID, call.Name, m.Content)
		}
	case llm.RoleAssistant:
		m.State, m.StateModel = nil, "" // provider state of old steps is large and no longer needed
		if len(m.Content) > trimMinReply && !keepReply && !isNotes(m) {
			m.Content = cutText(m.Content, 2000) + fmt.Sprintf("\n[... %d bytes of this earlier reply left out to save context ...]\n", len(m.Content)-3000) + tailText(m.Content, 1000)
		}
		var calls []llm.ToolCall
		for i, c := range m.ToolCalls {
			if len(c.Arguments) > trimMinArgs {
				if calls == nil {
					calls = append([]llm.ToolCall(nil), m.ToolCalls...)
				}
				b, _ := json.Marshal(map[string]string{"shortened": fmt.Sprintf("%d bytes of arguments left out to save context", len(c.Arguments)), "start": cutText(c.Arguments, 400)})
				calls[i].Arguments = string(b)
			}
		}
		if calls != nil {
			m.ToolCalls = calls
		}
	}
	return m
}

// stub stands in for a long result: what it was, how it ended, its first and last lines, and
// how to get the rest.
func stub(id, tool, out string) string {
	if tool == "" {
		tool = "tool"
	}
	return fmt.Sprintf("%s\n[... result of %s shortened to save context: %d lines, %d bytes in all. Read any part again with result_read {\"call_id\":%q} ...]\n%s",
		cutText(out, 300), tool, strings.Count(out, "\n")+1, len(out), id, tailText(out, 300))
}

func cutText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func tailText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	i := len(s) - n
	for i < len(s) && !utf8.RuneStart(s[i]) {
		i++
	}
	return s[i:]
}

// estimateTokens is a rough size: about four bytes per token.
func estimateTokens(system string, h []llm.Message) int {
	n := len(system)
	for _, m := range h {
		n += len(m.Content) + len(m.State)*3/4
		for _, c := range m.ToolCalls {
			n += len(c.Name) + len(c.Arguments)
		}
	}
	return n / 4
}

// knownWindows are context sizes by the start of a model's name, for endpoints whose
// configuration does not say. The longest match wins.
var knownWindows = map[string]int{
	"gpt-6": 272_000, "gpt-5": 272_000, "gpt-4.1": 1_000_000, "gpt-4o": 128_000, "o3": 200_000, "o4": 200_000,
	"claude-": 200_000, "gemini-": 1_000_000, "deepseek": 128_000, "kimi-k2": 256_000, "glm-4": 128_000,
}

// contextWindow is the size the engine plans for.
func (a *Agent) contextWindow(m Model) int {
	if m.ContextWindow > 0 {
		return m.ContextWindow
	}
	if a.limits.windowSet {
		return a.limits.ContextWindow
	}
	name := strings.ToLower(m.Name)
	if i := strings.LastIndexByte(name, '/'); i >= 0 { // "openai/gpt-6-sol" behind a gateway
		name = name[i+1:]
	}
	best, size := 0, a.limits.ContextWindow
	for prefix, n := range knownWindows {
		if strings.HasPrefix(name, prefix) && len(prefix) > best {
			best, size = len(prefix), n
		}
	}
	return size
}

// fitContext keeps the next request inside the window: first by shortening old output, then,
// when that is not enough, by compacting. It runs in the task's goroutine, between calls.
func (a *Agent) fitContext(ctx context.Context, s *session, t *task, m Model) error {
	window := a.contextWindow(m)
	s.mu.Lock()
	size := func() int {
		n := estimateTokens(s.system, trimView(s.history, s.trimTo)) + s.defsSizeLocked()
		if s.lastInput > 0 && s.lastEstimate > 0 { // correct the estimate by the provider's own count
			f := float64(s.lastInput) / float64(s.lastEstimate)
			n = int(float64(n) * min(max(f, 0.7), 1.8))
		}
		return n
	}
	now := size()
	if now > int(trimAt*float64(window)) {
		before := s.trimTo
		if to := recentFrom(s.history, min(trimProtect, window*3/10)); to > before {
			s.trimTo = to
			if after := size(); now-after < int(trimMinFree*float64(window)) {
				s.trimTo = before
			} else {
				now = after
			}
		}
	}
	s.mu.Unlock()
	if now <= int(a.limits.CompactAt*float64(window)) {
		return nil
	}
	_, err := a.compact(ctx, s, t, m)
	return err
}

func (s *session) defsSizeLocked() int {
	s.tmu.RLock()
	defer s.tmu.RUnlock()
	n := 0
	for _, d := range s.defs {
		n += len(d.Name) + len(d.Description) + len(d.Parameters)
	}
	return n / 4
}
