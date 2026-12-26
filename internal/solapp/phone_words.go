package solapp

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/voice"
)

// What the phone's own call says about work, approvals and pauses. ui/call-words.js says the
// same in the browser.

func spokenShort(s string, n int) string {
	s = strings.Join(strings.Fields(voice.Speakable(s)), " ")
	if r := []rune(s); len(r) > n {
		s = string(r[:n])
		if i := strings.LastIndexByte(s, ' '); i > 0 {
			s = s[:i]
		}
		s += " and so on"
	}
	return s
}

func spokenSentence(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, "!") || strings.HasSuffix(s, "?") {
		return s
	}
	return s + "."
}

func capital(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[:1])) + string(r[1:])
}

func countOf(n int, one, more string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, more)
}

func spanWords(d time.Duration) string {
	if d < 45*time.Second {
		return "a few seconds"
	}
	if m := max(1, int(d.Round(time.Minute)/time.Minute)); m < 60 {
		return "about " + countOf(m, "minute", "minutes")
	}
	return "about " + countOf(int(d.Round(time.Hour)/time.Hour), "hour", "hours")
}

// callWords says what a tool call does, after "I want to" or "I am about to".
func callWords(c core.ToolCallInfo) string {
	var a map[string]any
	_ = json.Unmarshal([]byte(c.Arguments), &a)
	if f, ok := a["file"].(map[string]any); ok {
		for k, v := range f {
			a[k] = v
		}
	}
	arg := func(names ...string) string {
		for _, n := range names {
			if s, _ := a[n].(string); strings.TrimSpace(s) != "" {
				return spokenShort(s, 90)
			}
		}
		return ""
	}
	target := arg("path", "file_path")
	switch c.Tool {
	case "shell", "exec", "run":
		if cmd := arg("command", "cmd", "script", "code"); cmd != "" {
			return "run the command " + cmd
		}
		if target == "" {
			return "run a command"
		}
		return "change " + target
	case "write", "edit", "patch", "apply_patch":
		if target == "" {
			target = "a file"
		}
		return "change " + target
	case "read", "list":
		return strings.TrimSpace(c.Tool + " " + target)
	case "fetch", "web_read":
		return "open " + arg("url")
	}
	tool := strings.ReplaceAll(c.Tool, "_", " ")
	if about := arg("query", "action", "name", "title", "objective", "text"); about != "" {
		return "use " + tool + " for " + about
	}
	return "use " + tool
}

func approvalWords(c core.ConfirmInfo) string {
	s := "I need your approval first. I want to " + callWords(c.Call) + ". "
	if c.Reason != "" {
		s += capital(spokenSentence(spokenShort(c.Reason, 140))) + " "
	}
	return s + "Allow it in the chat, or say no."
}

func planCounts(p *core.PlanInfo) string {
	if p == nil {
		return ""
	}
	if b := p.Batch; b != nil && b.Total > 0 {
		s := fmt.Sprintf("%d of %d are done", b.Done, b.Total)
		if b.Failed > 0 {
			s += fmt.Sprintf(", %d failed", b.Failed)
		}
		if b.Skipped > 0 {
			s += fmt.Sprintf(", %d skipped", b.Skipped)
		}
		return s + "."
	}
	done, all := 0, 0
	for _, i := range p.Items {
		if i.Status != "dropped" {
			all++
		}
		if i.Status == "done" {
			done++
		}
	}
	if all == 0 {
		return ""
	}
	return fmt.Sprintf("%d of %s are done.", done, countOf(all, "step", "steps"))
}

// endWords says how a task ended where that is more than its answer.
func endWords(ev core.Event, plan *core.PlanInfo, read bool) string {
	note, blocker := "", ""
	if !read {
		note = voice.Speakable(ev.Text)
	}
	if plan != nil {
		blocker = spokenSentence(spokenShort(plan.Blocker, 200))
	}
	if ev.Type == core.EvError {
		if ev.Outcome == core.OutcomeCanceled {
			return "That was stopped."
		}
		return spokenSentence("That stopped with an error. " + spokenShort(ev.Text, 240))
	}
	switch ev.Outcome {
	case core.OutcomePaused:
		if note == "" {
			note = blocker
		}
		if note == "" {
			note = "Everything so far is saved."
		}
		if s := "I had to pause. " + spokenSentence(note); strings.Contains(strings.ToLower(s), "say continue") {
			return s
		} else {
			return s + " Say continue and I will go on."
		}
	case core.OutcomeBlocked:
		if blocker == "" {
			blocker = "I need something from you."
		}
		return strings.TrimSpace(note + " I am blocked. " + blocker)
	case core.OutcomePartial:
		left := planCounts(plan)
		if left == "" {
			left = "Some of it is still open."
		}
		return strings.TrimSpace(note + " " + left)
	}
	return note
}
