package tui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
)

type workRecorder struct {
	core.Core
	resumed atomic.Int32
	stopped int
	answers []core.Answer
}

func (c *workRecorder) Resume(context.Context, core.SessionID) error { c.resumed.Add(1); return nil }
func (c *workRecorder) Confirm(_ context.Context, _ core.SessionID, _ string, a core.Answer) error {
	c.answers = append(c.answers, a)
	return nil
}
func (c *workRecorder) Processes(context.Context, core.SessionID) ([]core.ProcessInfo, error) {
	return []core.ProcessInfo{{ID: "p1", Command: "npm run dev", State: "running", Started: time.Now().Add(-time.Minute)}}, nil
}
func (c *workRecorder) ProcessLog(_ context.Context, _ core.SessionID, q core.ProcessQuery) (core.ProcessLog, error) {
	return core.ProcessLog{Process: core.ProcessInfo{ID: q.ID, Command: "npm run dev", State: "exited"}, Text: "ready on :3000\n", Next: q.After}, nil
}
func (c *workRecorder) StopProcess(_ context.Context, _ core.SessionID, id string) (core.ProcessInfo, error) {
	c.stopped++
	return core.ProcessInfo{ID: id, Command: "npm run dev", State: "killed"}, nil
}

func workUI(t *testing.T, c core.Core) *ui {
	u := &ui{c: c, ctx: t.Context(), cur: "chat", w: 80, h: 30, do: make(chan func(), 8), out: &strings.Builder{}}
	u.clearTranscript()
	return u
}

func (t *ui) screen() string {
	b := &strings.Builder{}
	t.out = b
	t.draw()
	return plain(strings.ReplaceAll(b.String(), "\r\n", " ⏎ "))
}

func has(t *testing.T, screen string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(screen, w) {
			t.Fatalf("no %q in\n%s", w, strings.ReplaceAll(screen, " ⏎ ", "\n"))
		}
	}
}

func TestWorkLineShowsPlanProgressAndProcesses(t *testing.T) {
	u := workUI(t, &workRecorder{})
	for _, e := range []core.Event{
		{Type: core.EvUser, Text: "Translate"}, {Type: core.EvState, State: core.StateRunning},
		{Type: core.EvPlan, Plan: &core.PlanInfo{Objective: "Translate", Items: []core.PlanItem{{Text: "Collect", Status: "done"}, {Text: "Translate each page", Status: "active"}}, Batch: &core.BatchInfo{Total: 48, Done: 31, Failed: 2}}},
		{Type: core.EvProcess, Process: &core.ProcessInfo{ID: "p1", State: "running"}},
		{Type: core.EvToolStart, Time: time.Now().Add(-5 * time.Second), Call: &core.ToolCallInfo{ID: "a", Tool: "shell", Arguments: `{"command":"make"}`}},
		{Type: core.EvToolOutput, Call: &core.ToolCallInfo{ID: "a"}, Text: "\x1b[32mpage 30\x1b[0m\rpage 31\x1b]0;title\x07\n"},
		{Type: core.EvRetry, Text: "Trying again, 1 of 4."}, {Type: core.EvRetry, Text: "Trying again, 2 of 4."},
	} {
		u.apply(e)
	}
	s := u.screen()
	has(t, s, "31 of 48 done, 2 failed", "Translate each page", "1 running  /ps", "page 31", "5s", "2 of 4")
	if strings.Contains(s, "page 30") || strings.Contains(s, "again, 1 of 4") || strings.Contains(s, "title") {
		t.Fatal(s)
	}
	for _, w := range []int{12, 24, 36, 50, 200} {
		if n := visLen(u.workLine(w)); n > w {
			t.Fatalf("the line is %d wide in %d", n, w)
		}
	}
	u.command("/plan")
	has(t, u.screen(), "✓ Collect", "▸ Translate each page")
}

func TestPausedWorkGoesOnWithEnter(t *testing.T) {
	c := &workRecorder{}
	u := workUI(t, c)
	u.apply(core.Event{Type: core.EvUser, Text: "Go"})
	u.apply(core.Event{Type: core.EvDone, Outcome: core.OutcomePaused, Text: "The endpoint is overloaded."})
	u.apply(core.Event{Type: core.EvState, State: core.StatePaused})
	has(t, u.screen(), "The endpoint is overloaded.", "Paused. Enter goes on")
	u.key(key{kind: kEnter})
	for end := time.Now().Add(time.Second); c.resumed.Load() == 0 && time.Now().Before(end); time.Sleep(time.Millisecond) {
	}
	if c.resumed.Load() != 1 {
		t.Fatal("not resumed")
	}
	u.state = core.StateIdle
	u.command("/continue")
	if c.resumed.Load() != 1 {
		t.Fatal("resumed work that was not paused")
	}
}

func TestApprovalSaysWhatItCovers(t *testing.T) {
	c := &workRecorder{}
	u := workUI(t, c)
	ask := func(id string, once, later bool) {
		u.apply(core.Event{Type: core.EvConfirm, Confirm: &core.ConfirmInfo{ID: id, OnceOnly: once, Later: later, Match: `shell: "go test"`, Call: core.ToolCallInfo{Tool: "shell", Arguments: `{"command":"go test ./..."}`}}})
	}
	u.apply(core.Event{Type: core.EvState, State: core.StateConfirming})
	ask("a", false, false)
	has(t, u.screen(), "go test ./...", "This task and always cover shell: \"go test\"", "a always")
	u.key(key{kind: kRune, r: 't'})
	u.apply(core.Event{Type: core.EvConfirmed, Confirm: &core.ConfirmInfo{ID: "a"}, Answer: core.AnswerTask})
	ask("b", true, false)
	if s := u.screen(); strings.Contains(s, "a always") || strings.Contains(s, "always cover") {
		t.Fatal("offered more than once for a step that is always asked")
	}
	u.key(key{kind: kRune, r: 'a'})
	u.apply(core.Event{Type: core.EvState, State: core.StateIdle})
	has(t, u.screen(), "not answered")
	if u.pending() != nil {
		t.Fatal("an ended task still asks")
	}
	ask("c", false, true)
	has(t, u.screen(), "Skipped while you were away")
	u.key(key{kind: kRune, r: 'o'})
	if len(c.answers) != 2 || c.answers[0] != core.AnswerTask || c.answers[1] != core.AnswerOnce {
		t.Fatalf("%v", c.answers)
	}
}

func TestProcessListShowsOutputAndStops(t *testing.T) {
	c := &workRecorder{}
	u := workUI(t, c)
	u.apply(core.Event{Type: core.EvUser, Text: "Go"})
	step := func() {
		t.Helper()
		select {
		case f := <-u.do:
			f()
		case <-time.After(2 * time.Second):
			t.Fatal("no answer")
		}
	}
	u.command("/ps")
	step()
	has(t, u.screen(), "npm run dev", "running 1m0s")
	u.key(key{kind: kRune, r: 'x'})
	step()
	has(t, u.screen(), "stopped")
	if c.stopped != 1 {
		t.Fatal("not stopped")
	}
	u.key(key{kind: kEnter})
	step()
	has(t, u.screen(), "ready on :3000")
	u.key(key{kind: kEsc})
	u.key(key{kind: kEsc})
	if u.view != nil {
		t.Fatal("still open")
	}
}

func TestQueuedMessageIsShownUntilItIsRead(t *testing.T) {
	u := workUI(t, &workRecorder{})
	u.apply(core.Event{Type: core.EvUser, Text: "Go"})
	u.apply(core.Event{Type: core.EvQueued, RequestID: "r1", Text: "Skip drafts"})
	has(t, u.screen(), "It reads this at its next step: Skip drafts")
	u.apply(core.Event{Type: core.EvPickup, RequestID: "r1", Text: "Skip drafts"})
	if strings.Contains(u.screen(), "next step") {
		t.Fatal("still queued")
	}
	u.apply(core.Event{Type: core.EvWaiting, RequestID: "r2", Text: "Another"})
	has(t, u.screen(), "ended before it read this")
}
