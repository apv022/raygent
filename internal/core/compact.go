package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/llm"
)

// Output cap (spec section 4): the model sees at most this much of one result.
const (
	maxOutputLines = 2000
	maxOutputBytes = 50 << 10
	// stubMin is the shortest tool output compaction bothers to stub.
	stubMin = 300
)

// capOutput returns what the model sees of out. A longer output is cut to its
// head and tail with a marker, and the full (redacted) text is saved to
// workspace/.outputs/<call-id>, where shell and read can search it.
func (a *Agent) capOutput(callID, out string) (text string, truncated bool, saved string) {
	lines := strings.Count(out, "\n")
	if len(out) <= maxOutputBytes && lines <= maxOutputLines {
		return out, false, ""
	}
	saved = filepath.Join(a.state, "workspace", ".outputs", safeName(callID))
	body := []byte(a.red.String(out))
	err := a.toolCfg.AsShellUser(saved, func() error {
		f, err := os.OpenFile(saved, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, 0o644)
		if err != nil {
			return err
		}
		if _, err := f.Write(body); err != nil {
			f.Close()
			return err
		}
		return f.Close()
	})
	if err != nil {
		a.log.Error("could not save full tool output", "err", err)
		saved = ""
	}
	head, tail := headTail(out, maxOutputBytes/2, maxOutputLines/2)
	where := "the rest was not saved"
	if saved != "" {
		where = "full output saved at " + saved
	}
	marker := fmt.Sprintf("\n[... output cut: %d bytes, %d lines in all; %s ...]\n", len(out), lines+1, where)
	return head + marker + tail, true, saved
}

// headTail returns about n bytes and at most l lines from each end of s.
func headTail(s string, n, l int) (string, string) {
	head := s[:min(n, len(s))]
	if i := nthIndex(head, '\n', l); i >= 0 {
		head = head[:i]
	}
	tail := s[max(len(s)-n, 0):]
	if i := nthLastIndex(tail, '\n', l); i >= 0 {
		tail = tail[i+1:]
	}
	return head, tail
}

func nthIndex(s string, c byte, n int) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			n--
			if n == 0 {
				return i
			}
		}
	}
	return -1
}

func nthLastIndex(s string, c byte, n int) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == c {
			n--
			if n == 0 {
				return i
			}
		}
	}
	return -1
}

func safeName(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			return r
		}
		return '_'
	}, s)
}

// summaryTemplate is the structured summary of spec section 4.
const summaryTemplate = `Summarise the conversation above for another agent who will continue the work. Use exactly these sections, terse single-line bullets, "(none)" when empty:

## Objective
## Requirements
## Decisions
## Work state
### Done
### Active
### Blocked
## Next move
## Relevant files
## Important context

Keep exact paths, commands, error strings, URLs and identifiers word for word. Leave out what can be re-read from files. Do not mention that this is a summary.`

// summaryPrefix introduces a summary in the history.
const summaryPrefix = "Summary of the earlier conversation (older messages were compacted):\n\n"

func summaryMessage(text string) llm.Message {
	return llm.Message{Role: llm.RoleUser, Content: summaryPrefix + text}
}

// compactedText is what clients are shown for a compaction entry.
func compactedText(e entry) string {
	if e.Text == "" {
		return "Old tool outputs were shortened to save context."
	}
	return fmt.Sprintf("Older messages were summarised; the last %d were kept.", e.Kept)
}

// maybeCompact keeps the context under the compaction threshold: first by
// stubbing old tool outputs (no model call), then if needed by summarising
// everything but the last few messages with the compaction model.
func (a *Agent) maybeCompact(ctx context.Context, s *session, t *task, m Model) error {
	window := m.ContextWindow
	if window == 0 {
		window = a.limits.ContextWindow
	}
	threshold := int(float64(window) * a.limits.CompactAt)
	s.mu.Lock()
	size := s.lastInput
	if size == 0 {
		size = estimateTokens(s.system, s.history)
	}
	s.mu.Unlock()
	if size < threshold {
		return nil
	}

	// Step 1: stub old tool outputs.
	s.mu.Lock()
	keep := a.limits.KeepMessages
	stubbed := 0
	for i := 0; i < len(s.history)-keep; i++ {
		msg := &s.history[i]
		if msg.Role == llm.RoleTool && len(msg.Content) > stubMin && !strings.HasPrefix(msg.Content, "[output of") {
			msg.Content = fmt.Sprintf("[output of call %s removed to save context; if it was long, the full text may be in workspace/.outputs/%s]", msg.ToolCallID, safeName(msg.ToolCallID))
			stubbed++
		}
	}
	size = estimateTokens(s.system, s.history)
	s.lastInput = 0
	if stubbed > 0 {
		e := entry{Type: entCompacted}
		a.logEntry(s, e)
		s.emitLocked(Event{Type: EvCompacted, Text: compactedText(e)})
	}
	s.mu.Unlock()
	if size < threshold {
		return nil
	}

	// Step 2: summarise.
	s.mu.Lock()
	cut := len(s.history) - keep
	// The kept part must not start with tool results whose call was cut off.
	for cut > 0 && s.history[cut].Role == llm.RoleTool {
		cut--
	}
	if cut <= 0 {
		s.mu.Unlock()
		return nil
	}
	old := append([]llm.Message(nil), s.history[:cut]...)
	system := s.system
	s.mu.Unlock()

	cm, err := a.models(config.RoleCompaction)
	if err != nil {
		return err
	}
	msgs := append([]llm.Message{{Role: llm.RoleSystem, Content: system}}, flatten(old)...)
	msgs = append(msgs, llm.Message{Role: llm.RoleUser, Content: summaryTemplate})
	start := time.Now()
	resp, err := cm.Client.Stream(ctx, llm.Request{Model: cm.Name, Messages: msgs, MaxTokens: cm.MaxTokens}, nil)
	if err != nil {
		if c := context.Cause(ctx); c != nil {
			return c
		}
		// A failed summary must not end the task: carry on uncompacted and let
		// the next turn try again.
		a.log.Warn("compaction summary failed", "err", a.red.String(err.Error()))
		return nil
	}
	a.recordUsage(s, t, config.RoleCompaction, cm.Name, resp.Usage, time.Since(start), 0)
	summary := strings.TrimSpace(resp.Message.Content)
	if summary == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	// History may only have grown at the end since the snapshot (the loop is
	// the only writer during a task), so the cut index still holds.
	kept := append([]llm.Message(nil), s.history[cut:]...)
	s.history = append([]llm.Message{summaryMessage(summary)}, kept...)
	s.lastInput = 0
	e := entry{Type: entCompacted, Text: summary, Kept: len(kept)}
	a.logEntry(s, e)
	s.emitLocked(Event{Type: EvCompacted, Text: compactedText(e)})
	return nil
}

// flatten turns tool traffic into plain text, so a compaction model that does
// not take tool messages can still read it.
func flatten(h []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(h))
	for _, m := range h {
		switch {
		case m.Role == llm.RoleTool:
			out = append(out, llm.Message{Role: llm.RoleUser, Content: "[tool result " + m.ToolCallID + "]\n" + m.Content})
		case len(m.ToolCalls) > 0:
			var b strings.Builder
			b.WriteString(m.Content)
			for _, c := range m.ToolCalls {
				fmt.Fprintf(&b, "\n[tool call %s: %s %s]", c.ID, c.Name, c.Arguments)
			}
			out = append(out, llm.Message{Role: llm.RoleAssistant, Content: b.String()})
		default:
			out = append(out, llm.Message{Role: m.Role, Content: m.Content})
		}
	}
	return out
}

// estimateTokens is a rough size: about four bytes per token.
func estimateTokens(system string, h []llm.Message) int {
	n := len(system)
	for _, m := range h {
		n += len(m.Content)
		for _, c := range m.ToolCalls {
			n += len(c.Name) + len(c.Arguments)
		}
	}
	return n / 4
}
