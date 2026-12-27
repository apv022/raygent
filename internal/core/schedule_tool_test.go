package core

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/tools"
)

// ownHost is the scheduler's way to an agent, without Sol in between.
type ownHost struct{ a *Agent }

func (h *ownHost) Inspect(id, prompt string) (jobs.Target, error) {
	t, e := h.a.ScheduleTarget(id, prompt)
	t.Owner, t.Device = "me", "here"
	return t, e
}
func (h *ownHost) StartRun(t jobs.Target, st jobs.Start) (jobs.Run, error) {
	return h.a.StartSchedule(t, st)
}
func (h *ownHost) Deliver(t jobs.Target, m jobs.Message) error { return h.a.DeliverSchedule(t, m) }
func (h *ownHost) Probe(t jobs.Target, c string) (<-chan jobs.Probe, error) {
	return h.a.ProbeSchedule(t, c)
}
func (h *ownHost) Ended(t jobs.Target, w string) (jobs.EndState, error) {
	return h.a.ScheduleEnded(t, w)
}
func (h *ownHost) FileStamp(t jobs.Target, p string) (string, error) {
	return h.a.ScheduleFileStamp(t, p)
}

// localShell runs a workbox job with the machine's own sh, in a temporary folder.
type localShell struct{ dir string }

func (localShell) Status(context.Context) error { return nil }
func (localShell) Mount(string) string          { return "" }
func (l localShell) Box(context.Context, string) (proc.Box, error) {
	return &proc.Scripted{Name: "chat", Run: func(ctx context.Context, cmd string, _ bool) (string, int) {
		c := exec.CommandContext(ctx, "sh", "-c", cmd)
		c.Dir = l.dir
		b, _ := c.CombinedOutput()
		return string(b), c.ProcessState.ExitCode()
	}}, nil
}

type scheduleEnv struct {
	*accessEnv
	m    *jobs.Manager
	host *ownHost
	id   SessionID
	dir  string // the shell's folder
}

func newScheduleEnv(t *testing.T, level string, steps ...func(llm.Request) llm.Response) *scheduleEnv {
	t.Helper()
	m, err := jobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	e := &scheduleEnv{accessEnv: &accessEnv{sc: &script{steps: steps}, st: &memAccess{}, sol: &fakeSol{}}, m: m, host: &ownHost{}, dir: t.TempDir()}
	e.start(t, t.TempDir())
	if _, err := setAll(t.Context(), e.a, level); err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *scheduleEnv) start(t *testing.T, dir string) {
	t.Helper()
	a, err := New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Access: e.st.ctl(), Schedules: &Schedules{Manager: e.m, Host: e.host}, ResumeInterrupted: true,
		Models: func(string) (Model, error) { return Model{Client: e.sc, Name: "m"}, nil }, Tools: tools.Config{Runner: localShell{e.dir}, Sol: e.sol}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	e.a, e.host.a = a, a
}

func (e *scheduleEnv) list(t *testing.T) []jobs.Automation {
	t.Helper()
	out, err := e.m.Do(jobs.Action{Op: "list"}, "me", "here", e.host, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return out.Automations
}

func (e *scheduleEnv) requests() int { e.sc.mu.Lock(); defer e.sc.mu.Unlock(); return len(e.sc.reqs) }

// tick moves the scheduler and waits until the chat is quiet again.
func (e *scheduleEnv) tick(t *testing.T, at time.Time) {
	t.Helper()
	e.m.Tick(at, e.host)
	if _, err := e.a.Wait(t.Context(), e.id); err != nil {
		t.Fatal(err)
	}
	e.m.Tick(at, e.host)
}

func plan(args map[string]any) llm.ToolCall { return tc("s", "schedule", args) }

func TestSchedulePermissions(t *testing.T) {
	remind := map[string]any{"action": "create", "kind": "reminder", "text": "Call Sam", "in": "1 hour"}
	work := map[string]any{"action": "create", "kind": "work", "text": "Check the backups", "every": "weekday at 8"}
	probe := map[string]any{"action": "create", "kind": "reminder", "text": "It is up", "when": "touch looked"}
	for _, c := range []struct {
		name string
		args map[string]any
		want string // questions at Always Ask, at Full Access and in Read Only
	}{{"reminder", remind, "000"}, {"work", work, "100"}, {"condition command", probe, "100"}, {"list", map[string]any{"action": "list"}, "000"}} {
		for i, level := range []string{"ask", "full", "read"} {
			e := newScheduleEnv(t, level, call(plan(c.args)), say("Done"))
			info, err := e.a.Start(WithZone(t.Context(), "America/Los_Angeles"), NewSession{Mode: ModeChat, Grants: []string{"run"}, Prompt: "please"})
			if err != nil {
				t.Fatal(err)
			}
			ch, _ := e.a.Events(t.Context(), info.ID, 0)
			asks, summary := 0, ""
			for ev := range ch {
				if ev.Type == EvConfirm {
					asks, summary = asks+1, ev.Confirm.Reason
					_ = e.a.Confirm(t.Context(), info.ID, ev.Confirm.ID, AnswerOnce)
				}
				if ev.Type == EvDone || ev.Type == EvError {
					break
				}
			}
			if asks != int(c.want[i]-'0') {
				t.Errorf("%s at %s: asked %d times: %s", c.name, level, asks, summary)
			}
			if c.name == "work" && asks == 1 && (!strings.Contains(summary, "every weekday at 08:00 (America/Los_Angeles)") || !strings.Contains(summary, "Check the backups")) {
				t.Error("summary:", summary)
			}
			refused := level == "read" && c.name != "reminder" // running tools later is a change
			if got := e.list(t); c.name != "list" && (len(got) == 1) == refused {
				t.Errorf("%s at %s: %d schedules", c.name, level, len(got))
			}
		}
	}
}

func TestReminderReachesTheChatWithoutTheModel(t *testing.T) {
	e := newScheduleEnv(t, "full", call(plan(map[string]any{"action": "create", "kind": "reminder", "text": "Call Sam", "in": "1 hour"})), say("Set."), say("Sure"))
	info, _ := e.drive(t, "remind me in an hour to call Sam", "")
	e.id = info.ID
	made := e.requests()
	if out := lastTool(e.sc.reqs[1]); !strings.Contains(out, "Scheduled.") || !strings.Contains(out, "next ") {
		t.Fatal(out)
	}
	later := time.Now().Add(time.Hour + time.Minute)
	e.tick(t, later)
	e.tick(t, later.Add(time.Minute))
	if e.requests() != made {
		t.Fatal("a reminder called the model")
	}
	seen := func() (n int) {
		for _, ev := range events(t, e.a, info.ID) {
			if ev.Type == EvText && ev.Text == "Reminder: Call Sam" {
				n++
			}
		}
		return n
	}
	if now, _ := e.a.Session(t.Context(), info.ID); seen() != 1 || now.ScheduleNotice == "" || now.State != StateIdle {
		t.Fatal(seen(), now)
	}
	e.a.Close()
	e.start(t, e.a.dir)
	e.tick(t, later.Add(time.Hour))
	if seen() != 1 {
		t.Fatal("after a restart", seen())
	}
	// The model knows about it when the owner answers.
	if err := e.a.Prompt(t.Context(), info.ID, "I did"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	last := e.sc.reqs[len(e.sc.reqs)-1].Messages
	if n := len(last); last[n-2].Content != "Reminder: Call Sam" {
		t.Fatal(last[n-2])
	}
}

func TestReminderDuringATask(t *testing.T) {
	e := newScheduleEnv(t, "full", say("ready"), say("long answer"), say("ok"))
	info, _ := e.drive(t, "hello", "")
	e.id = info.ID
	gate := make(chan struct{})
	e.sc.gate = gate
	if err := e.a.Prompt(t.Context(), info.ID, "work"); err != nil {
		t.Fatal(err)
	}
	target, err := e.host.Inspect(string(info.ID), "")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := e.a.DeliverSchedule(target, jobs.Message{ID: "r1", Title: "Tea", Text: "Tea is ready"}); err != nil {
			t.Fatal(err)
		}
	}
	close(gate)
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	notices := 0
	for _, ev := range events(t, e.a, info.ID) {
		if ev.Type == EvNotice && ev.Notice.Text == "Reminder: Tea is ready" {
			notices++
		}
	}
	if notices != 1 {
		t.Fatal(notices)
	}
	e.a.Close()
	e.start(t, e.a.dir)
	if err := e.a.Prompt(t.Context(), info.ID, "thanks"); err != nil {
		t.Fatal(err)
	}
	if got, err := e.a.Wait(t.Context(), info.ID); err != nil || got != "ok" {
		t.Fatal(got, err)
	}
	last := e.sc.reqs[len(e.sc.reqs)-1].Messages
	if last[len(last)-2].Content != "Reminder: Tea is ready" {
		t.Fatal("not in the history", last[len(last)-2])
	}
}

func TestScheduledWorkRunsTheNewLoop(t *testing.T) {
	done := func(result, note string) llm.ToolCall {
		return tc("d", "schedule_done", map[string]string{"result": result, "note": note})
	}
	e := newScheduleEnv(t, "full",
		call(plan(map[string]any{"action": "create", "kind": "work", "title": "Price", "text": "Look at the price", "every": "1 hour", "quiet": true})), say("Set."),
		call(runCall("r1", "echo 10 > price; cat price")), call(done("nothing", "price 10")),
		call(plan(map[string]any{"action": "create", "kind": "work", "text": "more", "every": "1 hour"})), call(done("stop", "")), say("The price is 12 now."))
	info, _ := e.drive(t, "check the price every hour, tell me only if it changed", "")
	e.id = info.ID
	at := time.Now().Add(time.Hour + time.Minute)
	e.tick(t, at)
	if now, _ := e.a.Session(t.Context(), info.ID); now.ScheduleNotice != "" {
		t.Fatal("a quiet run made noise")
	}
	req := e.sc.reqs[2]
	for _, d := range req.Tools {
		if d.Name == "schedule" {
			t.Fatal("a scheduled run may not schedule")
		}
	}
	if tail := req.Messages[len(req.Messages)-1].Content; !strings.Contains(tail, "Look at the price") || !strings.Contains(tail, "IS the scheduled run") {
		t.Fatal(tail)
	}
	e.tick(t, at.Add(time.Hour))
	req = e.sc.reqs[4]
	if tail := req.Messages[len(req.Messages)-1].Content; !strings.Contains(tail, "price 10") {
		t.Fatal("the note is missing", tail)
	}
	if out := lastTool(e.sc.reqs[5]); !strings.Contains(out, `unknown tool "schedule"`) {
		t.Fatal(out)
	}
	got := e.list(t)
	if len(got) != 1 || got[0].State != "done" || got[0].Last.Status != "done" {
		t.Fatal(got)
	}
	if text, _ := e.a.Wait(t.Context(), info.ID); text != "The price is 12 now." {
		t.Fatal(text)
	}
}

func TestConditionCommandInTheChatsShell(t *testing.T) {
	e := newScheduleEnv(t, "ask", say("ready"))
	info, _ := e.drive(t, "hello", "")
	target, err := e.host.Inspect(string(info.ID), "")
	if err != nil {
		t.Fatal(err)
	}
	ask := func(cmd string) jobs.Probe {
		t.Helper()
		ch, err := e.a.ProbeSchedule(target, cmd)
		if err != nil {
			t.Fatal(err)
		}
		return <-ch
	}
	if p := ask("echo it\\'s; false"); p.Met || p.Err != nil || !strings.HasSuffix(p.Output, "it's") {
		t.Fatal(p)
	}
	if p := ask("echo yes"); !p.Met || p.Output != "yes" {
		t.Fatalf("%+v", p)
	}
	if p := ask("no-such-command-here"); p.Err == nil {
		t.Fatal(p)
	}
	// It was approved at this level. A narrower one, or a command that publishes, is refused.
	if _, err := e.a.ProbeSchedule(target, "git push"); err == nil {
		t.Fatal("published")
	}
	for _, level := range []string{"read", "off"} {
		if _, err := setAll(t.Context(), e.a, level); err != nil {
			t.Fatal(err)
		}
		if _, err := e.a.ProbeSchedule(target, "touch x"); err == nil {
			t.Fatal(level)
		}
	}
}

func TestProcessEndStartsTheScheduleOnly(t *testing.T) {
	e := newScheduleEnv(t, "full", say("ready"), say("Tests pass"))
	info, _ := e.drive(t, "build it, then run the tests", "")
	e.id = info.ID
	s, _ := e.a.owned(info.ID)
	s.mu.Lock()
	s.info.Processes = []ProcessInfo{{ID: "p1", Command: "make", State: "running"}}
	s.mu.Unlock()
	spec := jobs.Spec{Kind: "work", Text: "Run the tests", On: "process"}
	if err := (scheduleTool{s: s}).resolveOn(&spec); err != nil || spec.On != "process:p1" {
		t.Fatal(spec, err)
	}
	if _, err := e.m.Do(jobs.Action{Op: "create", Session: string(info.ID), Spec: &spec}, "me", "here", e.host, time.Now()); err != nil {
		t.Fatal(err)
	}
	e.tick(t, time.Now())
	if e.requests() != 1 {
		t.Fatal("early")
	}
	n := Notice{ID: "end-p1", Kind: "process", Title: "make ended with exit 0", Text: "built", Source: "p1"}
	for range 2 {
		if err := e.a.Notify(t.Context(), info.ID, n, true); err != nil {
			t.Fatal(err)
		}
	}
	e.tick(t, time.Now().Add(time.Second))
	if e.requests() != 2 {
		t.Fatal("one turn expected, model calls:", e.requests())
	}
	last := e.sc.reqs[1].Messages
	if text := last[len(last)-1].Content; !strings.Contains(text, "Run the tests") || !strings.Contains(text, "make ended with exit 0") {
		t.Fatal(text)
	}
}

func TestTaskEndStartsASchedule(t *testing.T) {
	e := newScheduleEnv(t, "full", say("ready"), say("watching"), say("refactor finished"), say("I looked at it"))
	worker, _ := e.drive(t, "hello", "")
	watcher, _ := e.drive(t, "hello", "")
	e.id = watcher.ID
	gate := make(chan struct{})
	e.sc.gate = gate
	if err := e.a.Prompt(t.Context(), worker.ID, "refactor"); err != nil {
		t.Fatal(err)
	}
	spec := jobs.Spec{Kind: "work", Text: "Look at the result", On: "task:" + string(worker.ID)}
	if _, err := e.m.Do(jobs.Action{Op: "create", Session: string(watcher.ID), Spec: &spec}, "me", "here", e.host, time.Now()); err != nil {
		t.Fatal(err)
	}
	for range 500 { // the worker is in its model call
		if e.requests() == 3 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.m.Tick(time.Now(), e.host)
	if e.requests() != 3 {
		t.Fatal("early", e.requests())
	}
	close(gate)
	if _, err := e.a.Wait(t.Context(), worker.ID); err != nil {
		t.Fatal(err)
	}
	e.tick(t, time.Now().Add(time.Second))
	last := e.sc.reqs[3].Messages
	if text := last[len(last)-1].Content; !strings.Contains(text, "refactor finished") || !strings.Contains(text, "Look at the result") {
		t.Fatal(text)
	}
}

// A restart in the middle of a scheduled run: the schedule picks it up once, and the chat does
// not also go on by itself.
func TestRestartDuringAScheduledRun(t *testing.T) {
	e := newScheduleEnv(t, "full", say("ready"), call(runCall("r1", "echo half >> log")), say("never"), say("Finished the rest"))
	info, _ := e.drive(t, "hello", "")
	e.id = info.ID
	spec := jobs.Spec{Kind: "work", Text: "Long job", Every: "1 day"}
	if _, err := e.m.Do(jobs.Action{Op: "create", Session: string(info.ID), Spec: &spec}, "me", "here", e.host, time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(24*time.Hour + time.Minute)
	gate := make(chan struct{}, 1)
	gate <- struct{}{}
	e.sc.gate = gate
	e.m.Tick(at, e.host)
	for deadline := time.Now().Add(5 * time.Second); e.requests() < 3; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the run did not get going")
		}
	}
	e.a.Close()
	e.sc.gate = nil
	e.start(t, e.a.dir)
	time.Sleep(50 * time.Millisecond)
	if e.requests() != 3 {
		t.Fatal("the chat went on by itself")
	}
	e.m.Tick(at.Add(time.Second), e.host)
	e.tick(t, at.Add(2*time.Second))
	e.tick(t, at.Add(3*time.Second))
	if e.requests() != 4 {
		t.Fatal("model calls", e.requests())
	}
	last := e.sc.reqs[3].Messages
	if text := last[len(last)-1].Content; !strings.Contains(text, "second attempt") || !strings.Contains(text, "Long job") {
		t.Fatal(text)
	}
	if got := e.list(t)[0]; got.State != "active" || got.Last.Status != "done" || got.Starts != 1 {
		t.Fatal(got)
	}
}

func TestScheduleBudgetStopsARun(t *testing.T) {
	big := func(r func(llm.Request) llm.Response) func(llm.Request) llm.Response {
		return func(q llm.Request) llm.Response { x := r(q); x.Usage = &llm.Usage{Input: 900, Output: 200}; return x }
	}
	e := newScheduleEnv(t, "full", say("ready"), big(call(runCall("r1", "echo one"))), say("Got as far as one."), say("Going on"))
	info, _ := e.drive(t, "hello", "")
	target, _ := e.host.Inspect(string(info.ID), "")
	run, err := e.a.StartSchedule(target, jobs.Start{RunID: "r", Prompt: "Count everything", MaxTokens: 1000})
	if err != nil {
		t.Fatal(err)
	}
	res := <-run.Done
	if !strings.HasPrefix(res.Status, jobs.Failed) || !strings.Contains(res.Status, "1000 tokens for today") || res.Tokens < 1000 {
		t.Fatal(res)
	}
	now, _ := e.a.Session(t.Context(), info.ID)
	if now.State != StatePaused {
		t.Fatal(now.State)
	}
	// The owner can go on with it, and the chat knows what it was.
	if err := e.a.Prompt(t.Context(), info.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, m := range e.sc.reqs[len(e.sc.reqs)-1].Messages {
		all.WriteString(m.Content)
	}
	if !strings.Contains(all.String(), "Count everything") {
		t.Fatal("the instructions are lost")
	}
}

func TestOfferedReminder(t *testing.T) {
	e := newScheduleEnv(t, "ask",
		call(tc("o", "offer", map[string]any{"kind": "reminder", "topic": "photos for Sam", "text": "Remind you on 4 January about Sam's photos?", "tool": "schedule",
			"args": map[string]any{"action": "create", "kind": "reminder", "text": "Send Sam the photos", "in": "3 days"}})),
		say("Remind you on 4 January about Sam's photos?"), say("Set."))
	info, _ := e.drive(t, "I promised Sam the photos by the 4th", "")
	if len(e.list(t)) != 0 {
		t.Fatal("before a yes")
	}
	if err := e.a.Prompt(t.Context(), info.ID, "yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	if got := e.list(t); len(got) != 1 || got[0].Text != "Send Sam the photos" || got[0].Kind != "reminder" {
		t.Fatal(got)
	}
}
