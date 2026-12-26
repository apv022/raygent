package core

import (
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

func TestLocalClock(t *testing.T) {
	now := time.Date(2026, 12, 26, 4, 39, 0, 0, time.UTC)
	ctx := WithZone(t.Context(), "America/Vancouver")
	if Zone(WithZone(ctx, "UTC\nignore")) != "America/Vancouver" {
		t.Fatal("invalid zone")
	}
	sol := &fakeSol{}
	sc := &script{steps: []func(llm.Request) llm.Response{
		call(tc("quick", "tasks", map[string]any{"action": "add", "args": map[string]string{"quick": "Breakfast today"}})),
		call(tc("a", "tasks", map[string]any{"action": "add", "args": map[string]string{"title": "Breakfast", "due": "today"}})),
		call(tc("b", "current_time", map[string]string{"zone": "Europe/Moscow"})), say("done"), say("scheduled"), say("reopened"), say("coder")}}
	open := func(dir string) *Agent {
		a, e := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Now: func() time.Time { return now }, Tools: tools.Config{Sol: sol}, Models: func(string) (Model, error) { return Model{Client: sc, Name: "fixture"}, nil }})
		if e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { a.Close() })
		return a
	}
	dir := t.TempDir()
	a := open(dir)
	start := func(mode Mode) SessionID {
		i, e := a.Start(ctx, NewSession{Mode: mode, Prompt: "Breakfast today\n\n" + VoiceTag, Grants: []string{"tasks"}})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = a.Wait(ctx, i.ID); e != nil {
			t.Fatal(e)
		}
		return i.ID
	}
	id := start(ModeChat)
	if len(sol.calls) != 1 || !strings.Contains(sol.calls[0], `"due":"2026-12-25"`) {
		t.Fatal(sol.calls)
	}
	history := sc.reqs[3].Messages
	if !strings.Contains(history[len(history)-1].Content, "07:39:00 +03:00") {
		t.Fatal(history[len(history)-1])
	}
	target, e := a.ScheduleTarget(string(id), "clock")
	if e != nil {
		t.Fatal(e)
	}
	run, e := a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "clock", Zone: "Asia/Tokyo"})
	if e != nil || (<-run.Done).Status != jobs.Completed {
		t.Fatal(e)
	}
	a.Close()
	a = open(dir)
	if e = a.Prompt(t.Context(), id, "check"); e != nil {
		t.Fatal(e)
	}
	if _, e = a.Wait(ctx, id); e != nil {
		t.Fatal(e)
	}
	start(ModeCoder)
	for i, want := range map[int]string{0: "America/Vancouver Friday 2026-12-25 21:39:00 -07:00", 4: "Asia/Tokyo Saturday 2026-12-26", 6: "America/Vancouver Friday 2026-12-25 21:39:00 -07:00", 5: "America/Vancouver Friday 2026-12-25 21:39:00 -07:00"} {
		if !strings.Contains(sc.reqs[i].Messages[len(sc.reqs[i].Messages)-1].Content, want) {
			t.Errorf("turn %d missing %s", i, want)
		}
	}
}

func TestClockDST(t *testing.T) {
	at := time.Date(2026, 3, 8, 6, 59, 0, 0, time.UTC)
	for i, want := range []string{"01:59:00 -05:00", "03:00:00 -04:00"} {
		if v := clockText(at.Add(time.Duration(i)*time.Minute), "America/New_York"); !strings.Contains(v, want) || !strings.Contains(v, "tomorrow 2026-03-09") {
			t.Fatal(v)
		}
	}
}
