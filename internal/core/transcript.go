package core

import (
	"context"
	"fmt"
	"strings"

	"github.com/apv022/raygent/internal/llm"
)

// transcriptLimit caps the transcript handed to the learner: the newest part is kept.
const transcriptLimit = 24_000

// TaskDone describes a finished task, for learning from it off the main path.
type TaskDone struct {
	Session SessionID
	Origin  Origin
	// Tainted sessions read untrusted content; nothing should be learned from them.
	Tainted bool
	Failed  bool
	// Transcript is the session as plain text (redacted, newest part when long).
	Transcript string
}

// Transcript returns a session as plain text, newest part first kept when long.
func (a *Agent) Transcript(_ context.Context, id SessionID) (string, error) {
	s, err := a.get(id)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return a.transcriptLocked(s, transcriptLimit), nil
}

func (a *Agent) transcriptLocked(s *session, limit int) string {
	var b strings.Builder
	for _, m := range s.history {
		switch {
		case m.Role == llm.RoleUser:
			fmt.Fprintf(&b, "\n## Owner\n%s\n", m.Content)
		case m.Role == llm.RoleTool:
			out := m.Content
			if len(out) > 600 {
				out = out[:300] + "\n…\n" + out[len(out)-300:]
			}
			fmt.Fprintf(&b, "[result]\n%s\n", out)
		case m.Role == llm.RoleAssistant:
			if strings.HasPrefix(m.Content, summaryPrefix) {
				continue
			}
			if strings.TrimSpace(m.Content) != "" {
				fmt.Fprintf(&b, "\n## Agent\n%s\n", m.Content)
			}
			for _, c := range m.ToolCalls {
				args := c.Arguments
				if len(args) > 400 {
					args = args[:400] + "…"
				}
				fmt.Fprintf(&b, "[%s %s]\n", c.Name, args)
			}
		}
	}
	t := a.red.String(b.String())
	if len(t) > limit {
		t = "[earlier part cut]\n" + t[len(t)-limit:]
	}
	return strings.TrimSpace(t)
}

// A transcript containing private recall or proposed corrections must not
// silently feed a second copy (or rejected/forgotten fact) to the learner.
func (s *session) hasPrivateContextLocked() bool {
	for _, m := range s.history {
		for _, call := range m.ToolCalls {
			if call.Name == "memory" {
				return true
			}
		}
	}
	return false
}
