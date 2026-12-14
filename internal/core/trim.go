package core

import (
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/llm"
)

// Context trimming. The session history and its log are never changed by this: only the copy
// sent to the model is shortened, so nothing that matters is lost (the log, the artifact store
// and workspace/.outputs keep the full text), and replay, taint, grants, approvals and rules
// are untouched because they live in session state, not in the text.
//
// Why: a long chat re-sent the model's whole page (tool-call arguments, tool outputs, long
// replies) on every call, ~25k input tokens per call in the wave-demo session, none of it
// needed to continue. Rules:
//
//   - Everything before the current prompt is "stale": large tool results and large tool-call
//     arguments become short stubs, and a very long old reply keeps its head and tail. This
//     boundary is stable during a task, so provider prompt caching of the prefix still works.
//   - Inside the current task nothing is touched until the context passes trimTaskTokens; then
//     everything but the last trimKeepRecent messages is shortened the same way.
//   - The newest long reply stays whole (it is the page the person will ask to change).
//   - Short results (denials, errors, "not available: ...") are never stubbed, nor is the
//     current prompt, the summary of an earlier compaction, or user messages at all.
const (
	trimStaleResult = 600    // a stale tool result longer than this is stubbed
	trimStaleArgs   = 1500   // so are tool-call arguments
	trimStaleReply  = 12_000 // an old reply longer than this keeps its head and tail
	trimReplyHead   = 2_000
	trimReplyTail   = 1_000
	trimTaskTokens  = 12_000 // inside one task, trim once the context is this big (tokens, ~4 B each)
	trimKeepRecent  = 6      // ... except the last messages
)

// trimView returns the history as it should be sent. It never modifies h.
func trimView(system string, h []llm.Message) []llm.Message {
	// start of the current task = the last user message.
	cur := -1
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == llm.RoleUser {
			cur = i
			break
		}
	}
	limit := cur // trim [0, limit)
	if cur >= 0 && estimateTokens(system, h) > trimTaskTokens && len(h)-trimKeepRecent > limit {
		limit = len(h) - trimKeepRecent
		// do not split a tool call from its results: start the kept part on a non-tool message
		for limit > cur && limit < len(h) && h[limit].Role == llm.RoleTool {
			limit--
		}
	}
	if limit <= 0 {
		return h
	}
	// The newest long reply is the page or document the person is likely to ask to change (no
	// tool reads artifacts back), so it stays whole; older long replies were superseded.
	keepReply := -1
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == llm.RoleAssistant && len(h[i].Content) > trimStaleReply {
			keepReply = i
			break
		}
	}
	var out []llm.Message
	for i, m := range h {
		if i >= limit {
			if out == nil {
				return h
			}
			out = append(out, m)
			continue
		}
		n, changed := trimMessage(m, i == keepReply)
		if changed && out == nil {
			out = append(make([]llm.Message, 0, len(h)), h[:i]...)
		}
		if out != nil {
			out = append(out, n)
		}
	}
	if out == nil {
		return h
	}
	return out
}

func trimMessage(m llm.Message, keepReply bool) (llm.Message, bool) {
	changed := false
	switch m.Role {
	case llm.RoleTool:
		if len(m.Content) > trimStaleResult && !strings.HasPrefix(m.Content, "[output of") {
			m.Content = fmt.Sprintf("[output of call %s removed to save context (%d bytes); the full text may be in workspace/.outputs/%s]", m.ToolCallID, len(m.Content), safeName(m.ToolCallID))
			changed = true
		}
	case llm.RoleAssistant:
		if len(m.Content) > trimStaleReply && !keepReply {
			m.Content = m.Content[:trimReplyHead] + fmt.Sprintf("\n[... %d bytes of this earlier reply removed to save context ...]\n", len(m.Content)-trimReplyHead-trimReplyTail) + m.Content[len(m.Content)-trimReplyTail:]
			changed = true
		}
		var calls []llm.ToolCall
		for i, c := range m.ToolCalls {
			if len(c.Arguments) > trimStaleArgs {
				if calls == nil {
					calls = append([]llm.ToolCall(nil), m.ToolCalls...)
				}
				calls[i].Arguments = fmt.Sprintf(`{"trimmed":"%d bytes of arguments removed to save context"}`, len(c.Arguments))
				changed = true
			}
		}
		if calls != nil {
			m.ToolCalls = calls
		}
	}
	return m, changed
}
