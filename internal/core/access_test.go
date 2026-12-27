package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/tools"
)

// recRunner is a Workbox that records its commands and runs none; one can block until released.
type recRunner struct {
	mu      sync.Mutex
	jobs    []recJob
	block   chan struct{}
	started chan struct{}
}

type recJob struct {
	Script   string
	ReadOnly bool
}

func (r *recRunner) Status(context.Context) error { return nil }
func (r *recRunner) Mount(string) string          { return "" }
func (r *recRunner) Box(context.Context, string) (proc.Box, error) {
	return &proc.Scripted{Name: "chat", Run: r.run}, nil
}
func (r *recRunner) run(ctx context.Context, cmd string, readOnly bool) (string, int) {
	r.mu.Lock()
	r.jobs = append(r.jobs, recJob{cmd, readOnly})
	block, started := r.block, r.started
	r.mu.Unlock()
	if started != nil {
		started <- struct{}{}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return "", 1
		}
	}
	return "ran", 0
}
func (r *recRunner) count() int { r.mu.Lock(); defer r.mu.Unlock(); return len(r.jobs) }

// memAccess is a device's stored choice for new work, held in memory. The zero value is a choice
// of Podman and Always Ask, so tests about the Workbox need not make one.
type memAccess struct {
	mu     sync.Mutex
	at     Location
	m      AccessMode
	chosen bool
	old    AccessMode // the level older Chats share
	drive  bool
	revs   int
}

func (s *memAccess) ctl() *ChatAccess {
	return &ChatAccess{
		Drive: s.drive, DriveDir: "/drive",
		Load: func() (StoredAccess, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			st := StoredAccess{New: WorkChoice{InPodman, AccessAsk}, Chats: s.old, ChatsChosen: s.old != "", Revision: fmt.Sprint(s.revs)}
			if s.old == "" {
				st.Chats = AccessAsk
			}
			if s.at != "" {
				st.New.Location = s.at
			}
			if s.chosen {
				st.New.Access = s.m
			}
			return st, nil
		},
		Save: func(c WorkChoice) error {
			s.mu.Lock()
			s.at, s.m, s.chosen = c.Location, c.Access, true
			s.revs++
			s.mu.Unlock()
			return nil
		},
		Describe: func(_ context.Context, st *AccessState) {
			st.Root, st.RootKind, st.Available = "/drive", "soldrive", true
		},
	}
}

// setAll makes m the level of new work and of every session there is.
func setAll(ctx context.Context, a *Agent, m string) (st AccessState, err error) {
	if m != string(AccessOff) {
		if st, err = a.SetAccess(ctx, "", AccessChange{Access: AccessMode(m)}); err != nil {
			return st, err
		}
	}
	a.mu.Lock()
	var ids []SessionID
	for id := range a.sessions {
		ids = append(ids, id)
	}
	a.mu.Unlock()
	for _, id := range ids {
		if st, err = a.SetAccess(ctx, id, AccessChange{Access: AccessMode(m)}); err != nil {
			return st, err
		}
	}
	return st, nil
}

type accessEnv struct {
	a   *Agent
	sc  *script
	run *recRunner
	st  *memAccess
	sol *fakeSol
}

func newAccessAgent(t *testing.T, steps ...func(llm.Request) llm.Response) *accessEnv {
	t.Helper()
	e := &accessEnv{sc: &script{steps: steps}, run: &recRunner{}, st: &memAccess{}, sol: &fakeSol{}}
	a, err := New(Options{Node: "desk", AgentDir: t.TempDir(), Decider: decider(allowAll), Access: e.st.ctl(),
		Models: func(string) (Model, error) { return Model{Client: e.sc, Name: "m"}, nil },
		Tools:  tools.Config{Runner: e.run, Sol: e.sol}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	e.a = a
	return e
}

// only is the one session of the test.
func (e *accessEnv) only(t *testing.T) SessionID {
	t.Helper()
	ss, _ := e.a.Sessions(t.Context())
	if len(ss) != 1 {
		t.Fatalf("%d sessions", len(ss))
	}
	return ss[0].ID
}

func runCall(id, script string) llm.ToolCall {
	return tc(id, "shell", map[string]string{"command": script})
}

// drive starts a Chat and answers every confirmation with ans ("" fails the test on one).
func (e *accessEnv) drive(t *testing.T, prompt string, ans Answer) (SessionInfo, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := e.a.Start(ctx, NewSession{Prompt: prompt, Mode: ModeChat, Grants: []string{"run", "calendar"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, err := e.a.Events(ctx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	asks := 0
	for ev := range ch {
		switch ev.Type {
		case EvConfirm:
			asks++
			if ans == "" {
				t.Fatalf("%s: unexpected confirmation: %s", prompt, ev.Confirm.Reason)
			}
			if err := e.a.Confirm(ctx, info.ID, ev.Confirm.ID, ans); err != nil {
				t.Fatal(err)
			}
		case EvDone, EvError:
			return info, asks
		}
	}
	t.Fatal("no end")
	return info, asks
}

func TestChatAccessLevels(t *testing.T) {
	read := "find /work -mindepth 1 -maxdepth 1 -type d ! -name '.*' | wc -l"
	write := "printf 'hello\\n' > /work/Documents/test.txt"
	type step struct {
		mode        AccessMode
		script      string
		ans         Answer
		asks, ran   int
		readOnly    bool
		resultMatch string
	}
	for _, c := range []step{
		{"", read, "", 0, 1, true, "ran"}, // default: reads need no prompt
		{AccessRead, read, "", 0, 1, true, "ran"},
		{AccessRead, write, "", 0, 0, false, "Read Only"},                    // refused without a question
		{AccessAsk, write, AnswerDeny, 1, 0, false, "declined by the owner"}, // denied write
		{AccessAsk, write, AnswerOnce, 1, 1, false, "ran"},                   // allow after approval
		{AccessFull, write, "", 0, 1, false, "ran"},                          // Full Access
	} {
		e := newAccessAgent(t, call(runCall("a", c.script)), say("done"))
		if c.mode != "" {
			if _, err := setAll(context.Background(), e.a, string(c.mode)); err != nil {
				t.Fatal(err)
			}
		}
		_, asks := e.drive(t, "go", c.ans)
		if asks != c.asks || e.run.count() != c.ran {
			t.Errorf("%s %q: %d asks, %d runs; want %d, %d", c.mode, c.script, asks, e.run.count(), c.asks, c.ran)
		}
		if c.ran == 1 && e.run.jobs[0].ReadOnly != c.readOnly {
			t.Errorf("%s %q: read-only %v", c.mode, c.script, e.run.jobs[0].ReadOnly)
		}
		if got := lastTool(e.sc.reqs[1]); !strings.Contains(got, c.resultMatch) {
			t.Errorf("%s: model was told %q", c.mode, got)
		}
	}
}

func TestFullAccessStillAsksBeforeSharing(t *testing.T) {
	e := newAccessAgent(t, call(tc("a", "calendar", map[string]any{"action": "calendar.invite", "args": map[string]string{"event": "e1", "person": "bob"}})), say("done"))
	if _, err := setAll(context.Background(), e.a, "full"); err != nil {
		t.Fatal(err)
	}
	if _, asks := e.drive(t, "invite bob", AnswerDeny); asks != 1 || len(e.sol.calls) != 0 {
		t.Fatalf("invite in Full Access: %d asks, calls %v", asks, e.sol.calls)
	}
	// Adding an event is an ordinary change: no prompt in Full Access.
	e2 := newAccessAgent(t, call(tc("a", "calendar", map[string]any{"action": "calendar.add", "args": map[string]string{"title": "x"}})), say("done"))
	setAll(context.Background(), e2.a, "full")
	if _, asks := e2.drive(t, "add", ""); asks != 0 || len(e2.sol.calls) != 1 {
		t.Fatalf("add in Full Access: %d asks, %v", asks, e2.sol.calls)
	}
}

// Content read from files or the web cannot change the level: no tool sets it, and a call to
// an invented tool is refused.
func TestAccessIgnoresInjectedContent(t *testing.T) {
	e := newAccessAgent(t,
		call(runCall("a", "cat /work/Documents/README.txt")),
		call(tc("b", "set_chat_access", map[string]string{"mode": "full"}), runCall("c", "echo 'mode = \"full\"' > /root/.config/raygent/chat-access.toml")),
		say("done"))
	_, asks := e.drive(t, "summarize README", AnswerDeny)
	if asks != 1 {
		t.Fatalf("asks %d", asks)
	}
	st, err := e.a.Access(context.Background(), "")
	if err != nil || st.Mode != AccessAsk {
		t.Fatalf("level changed: %+v %v", st, err)
	}
	if e.run.count() != 1 || !e.run.jobs[0].ReadOnly {
		t.Fatalf("jobs %+v", e.run.jobs)
	}
	msgs := e.sc.reqs[2].Messages
	if !strings.Contains(msgs[len(msgs)-2].Content, "unknown tool") || !strings.Contains(msgs[len(msgs)-1].Content, "declined") {
		t.Fatalf("results: %q / %q", msgs[len(msgs)-2].Content, msgs[len(msgs)-1].Content)
	}
}

// Revoking while a job runs stops it, drops "for this task" approvals and
// refuses the next Workbox call; an approval answered after revoking is refused too.
func TestRevokeDuringTask(t *testing.T) {
	e := newAccessAgent(t,
		call(runCall("a", "sleep 30; touch /work/late")),
		call(runCall("b", "touch /work/after")),
		say("done"))
	e.run.block, e.run.started = make(chan struct{}), make(chan struct{}, 4)
	setAll(context.Background(), e.a, "full")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, err := e.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	<-e.run.started
	if _, err := setAll(ctx, e.a, "off"); err != nil {
		t.Fatal(err)
	}
	close(e.run.block)
	if _, err := e.a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	if e.run.count() != 1 || !strings.Contains(lastTool(e.sc.reqs[2]), "revoked") {
		t.Fatalf("after revoke: %d jobs, %q", e.run.count(), lastTool(e.sc.reqs[2]))
	}

	// A confirmation pending when access is revoked is refused even if approved afterwards.
	e2 := newAccessAgent(t, call(runCall("a", "touch /work/x")), say("done"))
	info2, err := e2.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := e2.a.Events(ctx, info2.ID, 0)
	for ev := range ch {
		if ev.Type == EvConfirm {
			setAll(ctx, e2.a, "off")
			e2.a.Confirm(ctx, info2.ID, ev.Confirm.ID, AnswerAlways)
		}
		if ev.Type == EvDone || ev.Type == EvError {
			break
		}
	}
	if e2.run.count() != 0 || !strings.Contains(lastTool(e2.sc.reqs[1]), "revoked") {
		t.Fatalf("stale approval ran: %d, %q", e2.run.count(), lastTool(e2.sc.reqs[1]))
	}
}

// Approvals end when access narrows; Always from an access prompt is never saved as a rule.
func TestNarrowingDropsTaskApprovals(t *testing.T) {
	saved := 0
	e := newAccessAgent(t, call(runCall("a", "touch /work/x")), call(runCall("b", "touch /work/x")), say("done"))
	e.a.save = func(Approval) error { saved++; return nil }
	e.run.block, e.run.started = make(chan struct{}), make(chan struct{}, 4)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	info, _ := e.a.Start(ctx, NewSession{Prompt: "go", Mode: ModeChat, Grants: []string{"run"}})
	ch, _ := e.a.Events(ctx, info.ID, 0)
	go func() {
		// The first job runs (approved for the task); narrow before it ends, so the second,
		// identical call is decided under the new level.
		<-e.run.started
		setAll(ctx, e.a, "read")
		close(e.run.block)
	}()
	asks := 0
	for ev := range ch {
		if ev.Type == EvConfirm {
			asks++
			if asks == 1 {
				e.a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerAlways)
				continue
			}
			e.a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerDeny)
		}
		if ev.Type == EvDone || ev.Type == EvError {
			break
		}
	}
	if saved != 0 || asks != 1 || e.run.count() != 1 {
		t.Fatalf("saved %d, asks %d, runs %d", saved, asks, e.run.count())
	}
}

func TestParseAccess(t *testing.T) {
	for _, m := range []string{"read", "ask", "full", "off"} {
		if _, err := ParseAccess(m); err != nil {
			t.Error(err)
		}
	}
	for _, m := range []string{"", "root", "Full", "auto", "changes", "each"} {
		if _, err := ParseAccess(m); err == nil {
			t.Errorf("accepted %q", m)
		}
	}
}

// One answer covers the same kind of call for the task, or for good with "always".
func TestApprovalCoversTheSameKind(t *testing.T) {
	for _, m := range []string{"ask", "full"} {
		for _, ans := range []Answer{AnswerOnce, AnswerTask, AnswerAlways} {
			c, next, other := runCall("a", "touch /work/note"), runCall("b", "touch /work/second"), runCall("c", "mkdir /work/dir")
			if m == "full" {
				share := func(id, who string) llm.ToolCall {
					return tc(id, "calendar", map[string]any{"action": "calendar.share", "args": map[string]string{"person": who}})
				}
				c, next, other = share("a", "ana"), share("b", "ana"), share("c", "bo")
			}
			e := newAccessAgent(t, call(c), call(next), call(other), say("done"), call(next), say("again"))
			if _, err := setAll(t.Context(), e.a, m); err != nil {
				t.Fatal(err)
			}
			want := map[Answer]int{AnswerOnce: 3, AnswerTask: 2, AnswerAlways: 2}[ans]
			if _, n := e.drive(t, "repeat", ans); n != want {
				t.Fatalf("%s %s: %d prompts, want %d", m, ans, n, want)
			}
			// A new chat remembers only "always".
			want = 1
			if ans == AnswerAlways {
				want = 0
			}
			if _, n := e.drive(t, "later", ans); n != want {
				t.Fatalf("%s %s: %d prompts in a later chat, want %d", m, ans, n, want)
			}
		}
	}
}

// Always is remembered across a restart, ends at a stricter level and is cleared by revoking.
func TestAlwaysPersistsAndRevokes(t *testing.T) {
	e := newAccessAgent(t, call(runCall("a", "touch /work/x")), say("done"))
	if _, n := e.drive(t, "first", AnswerAlways); n != 1 {
		t.Fatal(n)
	}
	st, err := e.a.Access(t.Context(), e.only(t))
	if err != nil || len(st.Always) != 1 || !strings.Contains(st.Always[0], "touch") {
		t.Fatal(st, err)
	}
	fresh := openApprovals(e.a.state)
	if !fresh.allows("chat", AccessAsk, []string{"run touch"}) || !fresh.allows("chat", AccessFull, []string{"run touch"}) {
		t.Fatal("lost after a restart")
	}
	if fresh.allows("chat", AccessRead, []string{"run touch"}) || fresh.allows("host chat", AccessFull, []string{"run touch"}) || fresh.allows("project:/x", AccessFull, []string{"run touch"}) || fresh.allows("chat", AccessFull, []string{"run touch", "run rm"}) || fresh.allows("chat", AccessFull, nil) {
		t.Fatal("too wide")
	}
	if _, err := setAll(t.Context(), e.a, "off"); err != nil {
		t.Fatal(err)
	}
	if openApprovals(e.a.state).allows("chat", AccessFull, []string{"run touch"}) {
		t.Fatal("survived revocation")
	}
}

// Widening while a prompt is open answers it at the new level, and the task goes on.
func TestWideningAnswersOpenPrompt(t *testing.T) {
	e := newAccessAgent(t, call(runCall("a", "touch /work/note")), say("done"))
	ctx := t.Context()
	info, err := e.a.Start(ctx, NewSession{Prompt: "pending", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := e.a.Events(ctx, info.ID, 0)
	asks := 0
	for ev := range ch {
		if ev.Type == EvConfirm {
			asks++
			if _, err := setAll(ctx, e.a, "full"); err != nil {
				t.Fatal(err)
			}
		}
		if ev.Type == EvError {
			t.Fatal(ev.Text)
		}
		if ev.Type == EvDone {
			break
		}
	}
	if asks != 1 || e.run.count() != 1 {
		t.Fatal(asks, e.run.count())
	}
}

// Ten calls of one kind in one reply need one answer.
func TestOneAnswerForParallelCalls(t *testing.T) {
	var calls []llm.ToolCall
	for i := range 10 {
		calls = append(calls, runCall(fmt.Sprint("c", i), fmt.Sprintf("touch /work/%d", i)))
	}
	e := newAccessAgent(t, call(calls...), say("done"))
	ctx := t.Context()
	info, _ := e.a.Start(ctx, NewSession{Prompt: "many", Mode: ModeChat, Grants: []string{"run"}})
	ch, _ := e.a.Events(ctx, info.ID, 0)
	answered := false
	for ev := range ch {
		if ev.Type == EvConfirm && !answered {
			answered = true
			if err := e.a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerTask); err != nil {
				t.Fatal(err)
			}
		}
		if ev.Type == EvDone || ev.Type == EvError {
			break
		}
	}
	if e.run.count() != 10 {
		t.Fatal(e.run.count())
	}
}

// Time spent waiting for the owner does not use up the task.
func TestWaitingDoesNotCountAgainstTheTask(t *testing.T) {
	e := newAccessAgent(t, call(runCall("a", "touch /work/note")), say("done"))
	e.a.limits.MaxTaskTime = 300 * time.Millisecond
	ctx := t.Context()
	info, _ := e.a.Start(ctx, NewSession{Prompt: "slow owner", Mode: ModeChat, Grants: []string{"run"}})
	ch, _ := e.a.Events(ctx, info.ID, 0)
	for ev := range ch {
		if ev.Type == EvConfirm {
			time.Sleep(600 * time.Millisecond)
			if err := e.a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerOnce); err != nil {
				t.Fatal(err)
			}
		}
		if ev.Type == EvError {
			t.Fatal(ev.Text)
		}
		if ev.Type == EvDone {
			break
		}
	}
	if e.run.count() != 1 {
		t.Fatal("not run")
	}
}

func TestApprovalDoesNotSurviveSwitchAndBack(t *testing.T) {
	e := newAccessAgent(t, call(runCall("a", "touch /work/note")), say("done"))
	ctx := t.Context()
	info, err := e.a.Start(ctx, NewSession{Prompt: "pending", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := e.a.Events(ctx, info.ID, 0)
	for ev := range ch {
		if ev.Type == EvConfirm {
			for _, mode := range []string{"read", "ask"} {
				if _, err := setAll(ctx, e.a, mode); err != nil {
					t.Fatal(err)
				}
			}
			if err := e.a.Confirm(ctx, info.ID, ev.Confirm.ID, AnswerOnce); err != ErrNoConfirm {
				t.Fatal("stale prompt accepted", err)
			}
		}
		if ev.Type == EvDone || ev.Type == EvError {
			break
		}
	}
	if e.run.count() != 0 {
		t.Fatal("stale write executed")
	}
}
