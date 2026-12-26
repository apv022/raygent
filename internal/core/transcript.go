package core

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/llm"
)

// transcriptLimit caps the transcript handed to the learner: the newest part is kept.
const transcriptLimit = 24_000

// TaskDone describes a finished task, for learning from it off the main path.
type TaskDone struct {
	Session SessionID
	Origin  Origin
	// Tainted sessions read untrusted content; only the owner's words may teach something.
	Tainted bool
	Failed  bool
	// Done: it ended with an answer and nothing in its plan was left open.
	Done bool
	// Owner is what the owner wrote in this task, without attached files.
	Owner []string
	// Steps and Errors count the task's tool calls and those that failed.
	Steps, Errors int
	// Transcript is this task as plain text (redacted, newest part when long). Memory calls are
	// left out: what they stored is stored, and what the owner refused must not come back.
	Transcript string
}

// taskDoneLocked describes the task that just ended. s.mu must be held.
func (a *Agent) taskDoneLocked(s *session, failed bool) TaskDone {
	d := TaskDone{Session: s.info.ID, Origin: s.info.Origin, Tainted: s.info.Tainted, Failed: failed}
	ended := func(e Event) bool { return e.Type == EvDone || e.Type == EvError }
	i := len(s.events) - 1
	for i >= 0 && !ended(s.events[i]) {
		i--
	}
	end := i
	for i--; i >= 0 && !ended(s.events[i]); i-- {
	}
	from := i + 1
	d.Owner = s.ownerWordsLocked(from)
	d.Done = !failed && (s.info.Plan == nil || s.info.Plan.Outcome == OutcomeDone ||
		!slices.ContainsFunc(s.info.Plan.Items, func(i PlanItem) bool { return i.Status != "done" && i.Status != "dropped" }))
	var b strings.Builder
	last := EventType("")
	refused := false
	for _, e := range s.events[from : end+1] {
		tool := ""
		if e.Call != nil {
			tool = e.Call.Tool
		}
		switch e.Type {
		case EvUser:
			fmt.Fprintf(&b, "\n## Owner\n%s\n", e.Text)
		case EvText:
			if last != EvText {
				b.WriteString("\n## Agent\n")
			}
			b.WriteString(e.Text)
		case EvToolStart:
			if tool != "memory" {
				fmt.Fprintf(&b, "\n[%s %s]\n", tool, middle(e.Call.Arguments, 1200))
			}
		case EvToolDenied:
			refused = refused || tool == "memory"
			d.Steps, d.Errors = d.Steps+1, d.Errors+1
		case EvToolResult:
			d.Steps++
			if e.Result != nil && e.Result.IsError {
				d.Errors++
			}
			if e.Result != nil && tool != "memory" {
				fmt.Fprintf(&b, "[result]\n%s\n", middle(e.Result.Output, 800))
			}
		default:
			continue
		}
		last = e.Type
	}
	if refused {
		return TaskDone{Session: d.Session, Origin: d.Origin, Tainted: d.Tainted, Failed: true}
	}
	d.Transcript = strings.TrimSpace(cutTranscript(a.red.String(b.String()), transcriptLimit))
	return d
}

func cutTranscript(t string, limit int) string {
	if len(t) > limit {
		return "[earlier part cut]\n" + strings.ToValidUTF8(t[len(t)-limit:], "")
	}
	return t
}

// middle keeps the start and the end of a long text.
func middle(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n/2], "") + "\n…\n" + strings.ToValidUTF8(s[len(s)-n/2:], "")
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
			fmt.Fprintf(&b, "[result]\n%s\n", middle(m.Content, 600))
		case m.Role == llm.RoleAssistant:
			if strings.HasPrefix(m.Content, summaryPrefix) {
				continue
			}
			if strings.TrimSpace(m.Content) != "" {
				fmt.Fprintf(&b, "\n## Agent\n%s\n", m.Content)
			}
			for _, c := range m.ToolCalls {
				fmt.Fprintf(&b, "[%s %s]\n", c.Name, middle(c.Arguments, 400))
			}
		}
	}
	return strings.TrimSpace(cutTranscript(a.red.String(b.String()), limit))
}
