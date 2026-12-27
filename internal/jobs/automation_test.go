package jobs

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// bench is one manager with a clock the test moves.
type bench struct {
	t   *testing.T
	dir string
	m   *Manager
	f   *fake
	now time.Time
}

func newBench(t *testing.T, now string) *bench {
	t.Helper()
	at, err := time.Parse(time.RFC3339, now)
	if err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, dir: t.TempDir(), f: &fake{}, now: at}
	b.open()
	t.Cleanup(func() { b.m.Close() })
	return b
}

func (b *bench) open() {
	b.t.Helper()
	m, err := Open(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	b.m = m
}

func (b *bench) restart() { b.t.Helper(); b.m.Close(); b.open() }

func (b *bench) try(op, id string, s *Spec) (Automations, error) {
	return b.m.Do(Action{Op: op, ID: id, Session: "chat", Spec: s}, "a", "b", b.f, b.now)
}

func (b *bench) do(op, id string, s *Spec) Automation {
	b.t.Helper()
	out, err := b.try(op, id, s)
	if err != nil {
		b.t.Fatal(op, err)
	}
	if len(out.Automations) == 0 {
		return Automation{ID: out.ID}
	}
	return out.Automations[0]
}

func (b *bench) get(id string) Automation { b.t.Helper(); return b.do("history", id, nil) }

// pass moves the clock in steps of the real ticker's coarseness.
func (b *bench) pass(d time.Duration) {
	b.now = b.now.Add(d)
	b.m.Tick(b.now, b.f)
	b.m.Tick(b.now, b.f)
}

func (b *bench) finish(r Result) { b.t.Helper(); b.f.done <- r; b.pass(0) }

func TestReminderOnceWithoutModel(t *testing.T) {
	b := newBench(t, "2026-12-26T23:00:00Z")
	j := b.do("create", "", &Spec{Kind: "reminder", Text: "Call Sam", At: "17:00", Zone: "America/Los_Angeles"})
	if j.Next == nil || j.Next.UTC().Format(time.RFC3339) != "2026-12-27T01:00:00Z" || j.Kind != "reminder" {
		t.Fatal(j)
	}
	b.pass(time.Hour)
	b.restart()
	b.pass(59 * time.Minute)
	if len(b.f.messages) != 0 {
		t.Fatal("early")
	}
	b.pass(time.Minute)
	b.pass(time.Minute)
	b.restart()
	b.pass(24 * time.Hour)
	if len(b.f.messages) != 1 || b.f.messages[0].Text != "Call Sam" || b.f.n != 0 {
		t.Fatal("reminder", b.f.messages, b.f.n)
	}
	if j = b.get(j.ID); j.State != "done" || j.Last.Status != "done" {
		t.Fatal(j)
	}
}

func TestMissedRunsAreHandledOnce(t *testing.T) {
	b := newBench(t, "2026-01-05T10:00:00Z")
	once := b.do("create", "", &Spec{Kind: "reminder", Text: "stand up", In: "1 hour"})
	daily := b.do("create", "", &Spec{Kind: "work", Text: "report", Every: "day at 8:00"})
	b.m.Close()
	b.now = b.now.Add(74 * time.Hour) // Thursday noon
	b.open()
	b.pass(0)
	b.pass(time.Minute)
	if len(b.f.messages) != 1 || !strings.Contains(b.f.messages[0].Text, "This was due Mon 5 Jan at 11:00") {
		t.Fatal("late reminder", b.f.messages)
	}
	if b.f.n != 1 || b.f.starts[0].Missed != 2 || b.f.starts[0].Late.Format(time.DateTime) != "2026-01-08 08:00:00" {
		t.Fatal("missed work", b.f.starts)
	}
	b.finish(Result{Status: Completed})
	if j := b.get(daily.ID); j.Next.Format(time.DateTime) != "2026-01-09 08:00:00" || j.State != "active" || j.Last.Missed != 2 {
		t.Fatal(j)
	}
	if j := b.get(once.ID); j.State != "done" {
		t.Fatal(j)
	}
}

func TestDuplicateTick(t *testing.T) {
	b := newBench(t, "2026-01-05T07:59:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Text: "report", Cron: "0 8 * * *"})
	again, err := b.try("create", "", &Spec{Kind: "work", Text: "report", Cron: "0 8 * * *"})
	if err != nil || again.ID != j.ID || !strings.Contains(again.Note, "already exists") {
		t.Fatal("same schedule twice", again, err)
	}
	b.pass(time.Minute)
	b.pass(time.Second)
	b.m.Tick(b.now.Add(-time.Minute), b.f) // the machine's clock is set back
	b.finish(Result{Status: Completed})
	b.m.Tick(b.now.Add(-30*time.Second), b.f)
	b.pass(time.Second)
	if b.f.n != 1 {
		t.Fatal("slot ran", b.f.n, "times")
	}
}

func TestCrashBeforeTheRunBegan(t *testing.T) {
	b := newBench(t, "2026-01-05T07:59:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Text: "report", Cron: "0 8 * * *"})
	b.pass(time.Minute)
	// Pretend that the crash came between saving the claim and starting.
	b.m.records[0].Runs[0].Status = runClaimed
	if b.m.save() != nil {
		t.Fatal("save")
	}
	b.restart()
	b.pass(time.Minute)
	if b.f.n != 2 || b.f.starts[1].RunID != b.f.starts[0].RunID || b.f.starts[1].Again {
		t.Fatal("same run ID expected", b.f.starts)
	}
	b.m.records[0].Runs[0].Status = runClaimed
	if b.m.save() != nil {
		t.Fatal("save")
	}
	b.f.refuse = true // this time the chat has it in its log
	b.restart()
	b.pass(time.Minute)
	if b.f.n != 3 || !b.f.starts[2].Again || b.get(j.ID).Today != 1 {
		t.Fatal("a run the chat knows gets one marked second attempt", b.f.starts, b.get(j.ID))
	}
}

func TestDaylightSavingRuns(t *testing.T) {
	for _, c := range []struct {
		name, now, every string
		want             []string
	}{
		{"spring forward keeps the clock time", "2026-03-06T17:00:00Z", "day at 8:00", []string{"2026-03-07T16:00:00Z", "2026-03-08T15:00:00Z", "2026-03-09T15:00:00Z"}},
		{"a skipped time runs after the gap", "2026-03-07T12:00:00Z", "day at 2:30", []string{"2026-03-08T10:30:00Z", "2026-03-09T09:30:00Z"}},
		{"fall back keeps the clock time", "2026-10-31T16:00:00Z", "day at 8:00", []string{"2026-11-01T16:00:00Z", "2026-11-02T16:00:00Z"}},
		{"a repeated time runs once", "2026-10-31T12:00:00Z", "day at 1:30", []string{"2026-11-01T08:30:00Z", "2026-11-02T09:30:00Z"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newBench(t, c.now)
			j := b.do("create", "", &Spec{Kind: "reminder", Text: c.name, Every: c.every, Zone: "America/Los_Angeles"})
			for i, w := range c.want {
				got := b.get(j.ID).Next.UTC().Format(time.RFC3339)
				if got != w {
					t.Fatalf("run %d at %s, want %s", i, got, w)
				}
				b.pass(b.get(j.ID).Next.Sub(b.now))
			}
			if len(b.f.messages) != len(c.want) {
				t.Fatal("delivered", len(b.f.messages))
			}
		})
	}
}

func TestZoneChange(t *testing.T) {
	b := newBench(t, "2026-06-01T00:00:00Z")
	j := b.do("create", "", &Spec{Kind: "reminder", Text: "x", Every: "day at 8:00", Zone: "America/Los_Angeles"})
	if got := j.Next.UTC().Hour(); got != 15 {
		t.Fatal(got)
	}
	if j = b.do("update", j.ID, &Spec{Zone: "Europe/Berlin"}); j.Next.UTC().Hour() != 6 || j.Trigger.Zone != "Europe/Berlin" || j.Text != "x" {
		t.Fatal(j)
	}
	if _, err := b.try("update", j.ID, &Spec{Zone: "Mars/Base"}); err == nil {
		t.Fatal("bad zone")
	}
	if b.get(j.ID).Trigger.Zone != "Europe/Berlin" {
		t.Fatal("a refused change left traces")
	}
}

func TestConditionCommand(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	j := b.do("create", "", &Spec{Kind: "reminder", Text: "The export is ready", When: "test -f export.csv", CheckEvery: "10 minutes"})
	b.pass(0)
	b.pass(10 * time.Minute)
	if b.f.probes != 2 || len(b.f.messages) != 0 || b.f.n != 0 {
		t.Fatal("looked", b.f.probes, b.f.messages)
	}
	b.f.probe = Probe{Met: true, Output: "42 rows"}
	b.pass(10 * time.Minute)
	b.pass(10 * time.Minute)
	if b.f.probes != 3 || len(b.f.messages) != 1 || !strings.Contains(b.f.messages[0].Text, "42 rows") || b.get(j.ID).State != "done" {
		t.Fatal(b.f.probes, b.f.messages, b.get(j.ID))
	}
}

func TestOnlyWhenChanged(t *testing.T) {
	b := newBench(t, "2026-01-05T07:00:00Z") // Monday
	j := b.do("create", "", &Spec{Kind: "work", Text: "Tell me the new price", WhenChanged: "./price", CheckEvery: "weekday at 8", Zone: "UTC"})
	b.f.probe = Probe{Met: true, Output: "10"}
	b.pass(0)
	b.pass(time.Hour) // Monday 8, the same
	b.pass(24 * time.Hour)
	b.restart()
	if b.f.probes != 3 || b.f.n != 0 {
		t.Fatal("no change, no run", b.f.probes, b.f.n)
	}
	b.f.probe.Output = "12"
	b.pass(24 * time.Hour)
	if b.f.n != 1 || !strings.Contains(b.f.starts[0].Data, `"before":"10"`) || !strings.Contains(b.f.starts[0].Data, `"output":"12"`) || !b.f.starts[0].Repeats {
		t.Fatal("changed", b.f.starts)
	}
	b.finish(Result{Status: Completed})
	b.pass(24 * time.Hour)
	if b.f.n != 1 || b.get(j.ID).State != "active" {
		t.Fatal("ran again without a change")
	}
	b.f.probe = Probe{Output: "boom"}
	b.pass(24 * time.Hour)
	if b.f.n != 1 || b.get(j.ID).Failures != 1 {
		t.Fatal("a broken command is a failure, not a change", b.get(j.ID))
	}
}

func TestQuietRunAndNote(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	quiet := true
	j := b.do("create", "", &Spec{Kind: "work", Text: "watch the news", Every: "1 hour", Quiet: &quiet})
	b.pass(time.Hour)
	if !b.f.starts[0].Quiet {
		t.Fatal("not quiet")
	}
	b.finish(Result{Status: Nothing, Note: "last seen 7"})
	if got := b.get(j.ID); got.Last.Status != "quiet" || got.State != "active" {
		t.Fatal(got)
	}
	b.restart()
	b.pass(time.Hour)
	if b.f.starts[1].Note != "last seen 7" {
		t.Fatal("the note is lost", b.f.starts[1])
	}
	b.finish(Result{Status: Finished})
	if got := b.get(j.ID); got.State != "done" || !strings.Contains(got.Reason, "finished") {
		t.Fatal(got)
	}
	ask := b.do("create", "", &Spec{WhenAsk: "the parcel arrived", Text: "tell me", CheckEvery: "1 hour"})
	b.pass(time.Hour)
	b.finish(Result{Status: Nothing})
	b.pass(time.Hour)
	if !b.f.starts[3].Check {
		t.Fatal("not a check")
	}
	b.finish(Result{Status: Completed})
	if got := b.get(ask.ID); got.State != "done" || got.Reason != "the condition was met" {
		t.Fatal(got)
	}
}

func TestCancelPauseResume(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Text: "long", Every: "1 hour"})
	b.pass(time.Hour)
	if b.get(j.ID).State != "running" {
		t.Fatal("not running")
	}
	b.do("cancel", j.ID, nil)
	b.pass(time.Second)
	if got := b.get(j.ID); got.State != "active" || got.Last.Status != "cancelled" || got.Failures != 0 || b.f.cancelled != 1 {
		t.Fatal("cancel keeps the schedule", got)
	}
	b.do("pause", j.ID, nil)
	b.pass(5 * time.Hour)
	if got := b.get(j.ID); got.State != "paused" || b.f.n != 1 {
		t.Fatal(got)
	}
	b.restart()
	if got := b.do("resume", j.ID, nil); got.State != "active" || !got.Next.Equal(b.now.Add(time.Hour)) {
		t.Fatal(got)
	}
	b.do("run", j.ID, nil)
	b.pass(time.Second)
	b.pass(time.Second)
	if b.f.n != 2 {
		t.Fatal("run now", b.f.n)
	}
	b.do("pause", j.ID, nil)
	b.pass(time.Second)
	if got := b.get(j.ID); got.State != "paused" || got.Last.Status != "cancelled" {
		t.Fatal("pause stops the run too", got)
	}
	b.do("delete", j.ID, nil)
	if _, err := b.try("history", j.ID, nil); err == nil {
		t.Fatal("still there")
	}
}

func TestBudgets(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Text: "grind", Every: "1 minute", TokensPerDay: 1000, Zone: "UTC"})
	b.pass(time.Minute)
	if b.f.starts[0].MaxTokens != 1000 {
		t.Fatal(b.f.starts[0])
	}
	b.finish(Result{Status: Completed, Tokens: 400})
	b.pass(time.Minute)
	if b.f.starts[1].MaxTokens != 600 {
		t.Fatal(b.f.starts[1])
	}
	b.finish(Result{Status: Completed, Tokens: 700})
	for range 5 {
		b.pass(time.Minute)
	}
	if b.f.n != 2 || len(b.f.messages) != 1 || !strings.Contains(b.f.messages[0].Text, "model tokens") {
		t.Fatal("token budget", b.f.n, b.f.messages)
	}
	if got := b.get(j.ID); got.Tokens != 1100 || got.Budget != 1000 || got.Last.Status != "skipped" {
		t.Fatal(got)
	}
	b.pass(16 * time.Hour)
	if b.f.n != 3 {
		t.Fatal("a new day")
	}
	b.do("delete", j.ID, nil)

	few := b.do("create", "", &Spec{Kind: "work", Text: "twice a day", Every: "1 minute", PerDay: 2, Zone: "UTC"})
	for range 6 {
		b.pass(time.Minute)
		if b.get(few.ID).State == "running" {
			b.finish(Result{Status: Completed})
		}
	}
	if b.f.n != 5 || b.get(few.ID).Today != 2 {
		t.Fatal("starts a day", b.f.n)
	}
	total := b.do("create", "", &Spec{Kind: "reminder", Text: "three times", Every: "1 minute", Runs: 3})
	b.f.messages = nil
	for range 6 {
		b.pass(time.Minute)
	}
	if got := b.get(total.ID); len(b.f.messages) != 3 || got.State != "done" {
		t.Fatal("total runs", len(b.f.messages), got)
	}
}

func TestAutoPause(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Title: "Flaky", Text: "x", Every: "1 hour"})
	for i := range maxFailures {
		b.pass(time.Hour)
		if b.f.n != i+1 {
			t.Fatal("run", i, b.f.n)
		}
		b.finish(Result{Status: Failed + ": no network"})
	}
	b.pass(3 * time.Hour)
	got := b.get(j.ID)
	if got.State != "paused" || !strings.Contains(got.Reason, "5 times in a row: no network") || b.f.n != maxFailures || len(b.f.messages) != 1 || !b.f.messages[0].Alert {
		t.Fatal(got, b.f.messages)
	}
	if got = b.do("resume", j.ID, nil); got.State != "active" || got.Failures != 0 {
		t.Fatal(got)
	}
	// A chat that is gone pauses at once. One that is busy only waits.
	b.f.busy = true
	b.pass(time.Hour)
	if got = b.get(j.ID); got.State != "waiting" {
		t.Fatal(got)
	}
	b.f.busy, b.f.gone = false, true
	b.pass(time.Minute)
	if got = b.get(j.ID); got.State != "paused" || got.Today > 5 {
		t.Fatal(got)
	}
	b.f.gone = false
	// Starting fails for a passing reason: the slot is tried again, then it counts.
	b.do("resume", j.ID, nil)
	b.f.err = errors.New("no provider")
	b.pass(time.Hour)
	b.f.err = nil
	b.pass(2 * time.Minute)
	if got = b.get(j.ID); got.State != "running" {
		t.Fatal(got)
	}
}

func TestHooks(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	b.f.end = EndState{Found: true, State: "running"}
	poll := b.do("create", "", &Spec{Kind: "work", Text: "run the tests", On: "process:p1"})
	b.pass(time.Minute)
	if b.f.n != 0 {
		t.Fatal("early")
	}
	code := 1
	b.f.end = EndState{Found: true, Ended: true, State: "exited", ExitCode: &code, Tail: "link error"}
	b.pass(5 * time.Second)
	b.pass(5 * time.Second)
	if b.f.n != 1 || !strings.Contains(b.f.starts[0].Data, `"exit_code":1`) || !strings.Contains(b.f.starts[0].Data, "link error") {
		t.Fatal(b.f.starts)
	}
	b.finish(Result{Status: Completed})
	if b.get(poll.ID).State != "done" {
		t.Fatal(b.get(poll.ID))
	}

	b.f.end = EndState{Found: true, State: "running"}
	b.do("create", "", &Spec{Kind: "work", Text: "again", On: "process:p2"})
	if b.m.Fire("other", "process:p2", "k", "{}", b.now) != 0 || b.m.Fire("chat", "process:p2", "k", `{"state":"exited"}`, b.now) != 1 || b.m.Fire("chat", "process:p2", "k", "{}", b.now) != 0 {
		t.Fatal("told directly, once, in its own chat")
	}
	b.pass(5 * time.Second)
	b.finish(Result{Status: Completed})
	if b.f.n != 2 {
		t.Fatal(b.f.n)
	}

	answer := b.do("create", "", &Spec{Kind: "reminder", Text: "You answered", On: "sol:answer"})
	if !b.m.Waits("sol:") {
		t.Fatal("nobody listens")
	}
	for _, x := range []struct {
		what, key string
		n         int
	}{{"sol:person", "1", 0}, {"sol:answer", "2", 1}, {"sol:answer", "2", 0}} {
		if got := b.m.Fire("", x.what, x.key, "{}", b.now); got != x.n {
			t.Fatal(x, got)
		}
		b.pass(2 * time.Minute)
	}
	if len(b.f.messages) != 1 || b.get(answer.ID).State != "active" {
		t.Fatal(b.f.messages)
	}

	b.f.stamp = "v1"
	b.do("create", "", &Spec{Kind: "reminder", Text: "file changed", On: "file:/work/out.csv"})
	b.f.messages = nil
	b.pass(time.Minute)
	b.f.stamp = "v2"
	b.pass(time.Minute)
	b.pass(time.Minute)
	if len(b.f.messages) != 1 {
		t.Fatal("file", b.f.messages)
	}
	// Many events while the chat is busy become one run.
	ev := b.do("create", "", &Spec{Kind: "work", Text: "sort", On: "event:pass_complete"})
	b.f.busy = true
	for _, k := range []string{"a", "b", "c", "c"} {
		b.m.Fire("", "event:pass_complete", k, "{}", b.now)
	}
	b.pass(time.Minute)
	b.f.busy = false
	b.pass(time.Minute)
	if b.f.n != 3 || b.f.starts[2].Missed != 2 {
		t.Fatal("bundle", b.f.n, b.f.starts[len(b.f.starts)-1], b.get(ev.ID))
	}
}

func TestStoppedWithTheAgent(t *testing.T) {
	b := newBench(t, "2026-01-05T08:00:00Z")
	b.do("create", "", &Spec{Kind: "work", Text: "x", Every: "1 day"})
	b.do("run", b.m.records[0].ID, nil)
	b.pass(time.Second)
	b.finish(Result{Status: Stopped}) // settings changed, the agent was rebuilt
	if b.f.n != 2 || !b.f.starts[1].Again {
		t.Fatal("not picked up", b.f.starts)
	}
}

func TestLimitsOfASpec(t *testing.T) {
	now := time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC)
	for _, s := range []Spec{{Kind: "work", Text: "x"}, {Kind: "work", Text: "x", At: "9:00", Every: "1 day"}, {Kind: "work", Every: "1 day"}, {Kind: "work", Text: "x", Every: "10 seconds"},
		{Kind: "work", Text: "x", At: "2020-01-01 10:00"}, {Kind: "work", Text: "x", On: "moon"}, {Kind: "work", Text: "x", On: "process:../x"}, {Kind: "work", Text: "x", Cron: "0 0 31 2 *"},
		{Kind: "work", Text: strings.Repeat("x", 9000), Every: "1 day"}, {Kind: "work", Text: "x", Every: "1 day", PerDay: 5000}, {Kind: "work", Text: "x", Every: "1 day", CheckEvery: "1 hour"}, {Kind: "work", Text: "x", Every: "1 day", Zone: "Local"}} {
		if s.Check(now) == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}

// Jobs written by the follow_up tool of earlier versions.
func TestOldFileLoads(t *testing.T) {
	dir, mount := t.TempDir(), t.TempDir()
	base := func(id string, more map[string]any) map[string]any {
		m := map[string]any{"SessionTools": true, "Owner": "a", "Device": "b", "Node": "", "Session": "chat", "Project": "", "Network": "", "Mode": "", "Model": "m", "Scope": "",
			"ID": id, "Revision": "r", "Prompt": "report", "When": "", "Zone": "UTC", "Kind": "", "Enabled": true, "Limit": 3, "Used": 1, "Conditional": false, "Cap": 3, "Starts": 1,
			"Next": "0001-01-01T00:00:00Z", "History": []string{"2026-01-04T08:00:00Z · completed"}, "Day": "2026-01-04", "Seen": map[string]bool{}, "Pending": nil, "Running": false, "Last": "2026-01-04T08:00:00Z", "Watch": nil}
		for k, v := range more {
			m[k] = v
		}
		return m
	}
	raw, _ := json.Marshal([]any{
		base("daily", map[string]any{"When": "0 8 * * *", "Next": "2026-01-05T08:00:00Z"}),
		base("check", map[string]any{"When": "15m", "Conditional": true, "Next": "2026-01-05T08:00:00Z", "Prompt": "Is it done?"}),
		base("signal", map[string]any{"Kind": "completion", "Cap": 1, "Starts": 0, "Watch": map[string]any{"Root": mount, "Name": ".raygent-done-X", "Until": "2026-01-06T00:00:00Z"}}),
		base("midrun", map[string]any{"When": "0 9 * * *", "Next": "2026-01-05T09:00:00Z", "Running": true}),
	})
	if err := os.WriteFile(filepath.Join(dir, "jobs.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	b := &bench{t: t, dir: dir, f: &fake{}, now: time.Date(2026, 1, 5, 7, 59, 0, 0, time.UTC)}
	b.open()
	defer func() { b.m.Close() }()
	out, err := b.try("list", "", nil)
	if err != nil || len(out.Automations) != 4 {
		t.Fatal(out, err)
	}
	for i, want := range []string{"cron", "when_ask", "completion", "cron"} {
		if a := out.Automations[i]; a.Trigger.Type != want || a.State != "active" || a.Kind != "work" {
			t.Fatal(a)
		}
	}
	// The signal must be the runner's own empty file, never text or a link.
	signal := filepath.Join(mount, ".raygent-done-X.ok")
	if err := os.WriteFile(signal, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(signal, filepath.Join(mount, ".raygent-done-X.failed")); err != nil {
		t.Fatal(err)
	}
	b.pass(time.Second)
	if b.f.n != 0 {
		t.Fatal("accepted text or a symlink")
	}
	if err := os.WriteFile(signal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	b.pass(time.Second)
	if b.f.n != 1 || !strings.Contains(b.f.starts[0].Data, `"completed":1`) {
		t.Fatal("no wake", b.f.starts)
	}
	b.finish(Result{Status: Completed})
	b.pass(time.Minute)
	if b.f.n != 3 || b.get("signal").State != "done" {
		t.Fatal("old jobs did not run", b.f.n, b.get("signal"))
	}
}

// A full disk stops new runs. When there is room again the schedules go on, and the run that was
// about to start does so once.
func TestAFullDiskIsNotTheEnd(t *testing.T) {
	b := newBench(t, "2027-03-01T10:00:00Z")
	j := b.do("create", "", &Spec{Kind: "work", Text: "look", Every: "1 hour", Zone: "UTC"})
	path := b.m.path
	b.m.path = filepath.Join(b.dir, "gone", "jobs.json")
	b.pass(time.Hour)
	if _, err := b.try("create", "", &Spec{Kind: "work", Text: "other", Every: "1 hour", Zone: "UTC"}); err == nil {
		t.Fatal("made a schedule that is nowhere saved")
	}
	if b.f.n != 0 {
		t.Fatal("started a run without a record of it")
	}
	b.m.path = path
	b.pass(time.Minute)
	if b.f.n != 1 {
		t.Fatalf("%d runs after the disk had room again", b.f.n)
	}
	b.finish(Result{Status: Completed})
	b.pass(time.Hour)
	if got := b.get(j.ID); b.f.n != 2 || got.State == "paused" {
		t.Fatal(b.f.n, got)
	}
	if out, _ := b.try("list", "", nil); len(out.Automations) != 1 {
		t.Fatal(out)
	}
}

// "In 20 minutes" asked twice, some seconds apart, is one reminder.
func TestSameReminderAskedTwice(t *testing.T) {
	b := newBench(t, "2026-12-26T23:00:00Z")
	s := &Spec{Kind: "reminder", Text: "Check the oven", In: "20 minutes", Zone: "UTC"}
	first := b.do("create", "", s)
	b.now = b.now.Add(40 * time.Second)
	if out, err := b.try("create", "", s); err != nil || out.ID != first.ID {
		t.Fatal(out, err)
	}
	b.now = b.now.Add(5 * time.Minute)
	if later := b.do("create", "", s); later.ID == first.ID {
		t.Fatal("a later one was swallowed")
	}
}

// A schedule keeps the location and level it was made with through edits, pauses and restarts,
// whatever its chat does meanwhile. Only the owner's "place" moves it.
func TestAScheduleKeepsWhereItRuns(t *testing.T) {
	b := newBench(t, "2026-12-26T23:00:00Z")
	b.f.at, b.f.level = "host", "full"
	j := b.do("create", "", &Spec{Kind: "work", Text: "back up", Every: "day at 8:00"})
	is := func(j Automation, at, level string) {
		t.Helper()
		if j.Location != at || j.Access != level {
			t.Fatalf("%s %s, want %s %s", j.Location, j.Access, at, level)
		}
	}
	is(j, "host", "full")
	b.f.at, b.f.level = "podman", "read"
	b.do("pause", j.ID, nil)
	b.restart()
	is(b.do("resume", j.ID, nil), "host", "full")
	is(b.do("update", j.ID, &Spec{Text: "back up again"}), "host", "full")
	is(b.do("run", j.ID, nil), "host", "full")
	b.pass(6 * time.Second)
	if n := len(b.f.ran); n != 1 || b.f.ran[0].Location != "host" || b.f.ran[0].Access != "full" {
		t.Fatal("ran at", b.f.ran)
	}
	b.finish(Result{Status: Completed})
	is(b.do("place", j.ID, nil), "podman", "read")
	b.do("run", j.ID, nil)
	b.pass(6 * time.Second)
	if n := len(b.f.ran); n != 2 || b.f.ran[1].Location != "podman" || b.f.ran[1].Access != "read" {
		t.Fatal("ran at", b.f.ran)
	}
	b.finish(Result{Status: Completed})
	// One from before locations says nothing until it is moved.
	for _, r := range b.m.records {
		r.Location, r.Target.Access = "", "full"
	}
	is(b.do("update", j.ID, &Spec{Text: "older"}), "", "")
	b.f.at, b.f.level = "host", "each"
	is(b.do("place", j.ID, nil), "host", "ask")
}
