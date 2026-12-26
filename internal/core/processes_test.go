package core

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/sandbox"
)

var procRe = regexp.MustCompile(`p-[0-9a-f]{8}`)

func bg(id, command string) llm.ToolCall {
	return tc(id, "shell", map[string]any{"command": command, "background": true})
}

// eventually waits for something the background does.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never happened: " + what)
		}
	}
}

func liveOf(t *testing.T, a *Agent, id SessionID) []ProcessInfo {
	t.Helper()
	s, err := a.Session(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return s.Processes
}

// The end of a background command starts one turn in its chat, with the new output and how it
// ended, and never a second one.
func TestBackgroundCommandWakesItsChatOnce(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{call(bg("a", "echo begin; sleep 1.5; echo result: 42; exit 3")), say("I will hear of it"), say("it failed"), say("later")}}
	a := shellAgent(t, sc, t.TempDir(), t.TempDir())
	info, out, err := run(t, a, "build it")
	if err != nil || out != "I will hear of it" {
		t.Fatal(out, err)
	}
	ps := liveOf(t, a, info.ID)
	if len(ps) != 1 || ps[0].State != "running" || !strings.Contains(ps[0].Command, "echo begin") {
		t.Fatalf("%+v", ps)
	}
	eventually(t, "the wake", func() bool { sc.mu.Lock(); defer sc.mu.Unlock(); return len(sc.reqs) == 3 })
	msg := sc.reqs[2].Messages[len(sc.reqs[2].Messages)-1].Content
	for _, want := range []string{"News from the runner (process)", ps[0].ID + " ended after", "exit 3", "result: 42"} {
		if !strings.Contains(msg, want) {
			t.Errorf("missing %q in %s", want, msg)
		}
	}
	if strings.Contains(msg, "\nbegin") {
		t.Error("old output came again:", msg)
	}
	if out, err := a.Wait(t.Context(), info.ID); err != nil || out != "it failed" || len(liveOf(t, a, info.ID)) != 0 {
		t.Fatal(out, err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := countEvents(events(t, a, info.ID), EvNotice); n != 1 || len(sc.reqs) != 3 {
		t.Fatal("notices", n, "requests", len(sc.reqs))
	}
}

// Ending the turn to wait for a background command is not giving up.
func TestWaitingForACommandIsNotAStall(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{call(bg("a", "sleep 1.5; echo built")), say("The build runs in the background. Next I will run the tests once it ends."), say("Built.")}}
	a := shellAgent(t, sc, t.TempDir(), t.TempDir())
	info, out, err := run(t, a, "build the project and test it")
	if err != nil || !strings.HasPrefix(out, "The build runs") || len(sc.reqs) != 2 {
		t.Fatal(out, err, len(sc.reqs))
	}
	eventually(t, "the wake", func() bool { sc.mu.Lock(); defer sc.mu.Unlock(); return len(sc.reqs) == 3 })
	a.Wait(t.Context(), info.ID)
}

// What the model already saw end wakes nobody.
func TestWatchedCommandWakesNobody(t *testing.T) {
	sc := &script{}
	sc.steps = []func(llm.Request) llm.Response{call(bg("a", "sleep 1.2; echo done")), func(r llm.Request) llm.Response {
		id := procRe.FindString(lastTool(r))
		return call(tc("b", "process", map[string]any{"action": "wait", "id": id}))(r)
	}, say("finished")}
	a := shellAgent(t, sc, t.TempDir(), t.TempDir())
	info, out, err := run(t, a, "wait for it")
	if err != nil || out != "finished" || !strings.Contains(lastTool(sc.reqs[2]), "done\n[exit 0]") {
		t.Fatal(out, err)
	}
	time.Sleep(2500 * time.Millisecond) // the second look after a watcher left
	if len(sc.reqs) != 3 || countEvents(events(t, a, info.ID), EvNotice) != 0 {
		t.Fatal("woken for a known end")
	}
}

// A restart of Raygent leaves commands running. They are found again, and their end wakes the
// chat; one whose keeper died meanwhile is lost, not finished.
func TestCommandsSurviveARestart(t *testing.T) {
	state, dir, keep := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "k")
	host := func(o *Options) { o.Sandbox = &sandbox.Host{Dir: keep}; o.ResumeInterrupted = true }
	sc := &script{steps: []func(llm.Request) llm.Response{call(bg("a", "sleep 2; echo survived")), say("started")}}
	a := shellAgent(t, sc, state, dir, host)
	info, _, err := run(t, a, "start it")
	if err != nil {
		t.Fatal(err)
	}
	pid := liveOf(t, a, info.ID)[0].ID
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	sc2 := &script{steps: []func(llm.Request) llm.Response{say("it is through")}}
	b := shellAgent(t, sc2, state, dir, host)
	if ps := liveOf(t, b, info.ID); len(ps) != 1 || ps[0].ID != pid {
		t.Fatalf("not listed after the restart: %+v", ps)
	}
	eventually(t, "the wake after the restart", func() bool { sc2.mu.Lock(); defer sc2.mu.Unlock(); return len(sc2.reqs) == 1 })
	if msg := sc2.reqs[0].Messages[len(sc2.reqs[0].Messages)-1].Content; !strings.Contains(msg, "survived") || !strings.Contains(msg, "exit 0") {
		t.Fatal(msg)
	}
	if _, err := b.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	b.Close()
	// Ended and told: the next start says nothing.
	sc3 := &script{steps: []func(llm.Request) llm.Response{call(bg("b", "sleep 600")), say("started"), say("it is gone")}}
	c := shellAgent(t, sc3, state, dir, host)
	time.Sleep(200 * time.Millisecond)
	if len(sc3.reqs) != 0 {
		t.Fatal("told twice")
	}
	if err := c.Prompt(t.Context(), info.ID, "another"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	left := c.procs.List(string(info.ID), true)
	c.Close()
	killKeeper(t, keep)
	for _, i := range left {
		if p, err := os.FindProcess(i.Pid); err == nil {
			p.Kill()
		}
	}
	d := shellAgent(t, sc3, state, dir, host)
	eventually(t, "the loss", func() bool { sc3.mu.Lock(); defer sc3.mu.Unlock(); return len(sc3.reqs) == 3 })
	if msg := sc3.reqs[2].Messages[len(sc3.reqs[2].Messages)-1].Content; !strings.Contains(msg, "lost") || strings.Contains(msg, "exit 0") {
		t.Fatal(msg)
	}
	_ = d
}

// killKeeper ends the keeper of a folder the hard way.
func killKeeper(t *testing.T, dir string) {
	t.Helper()
	ps, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	n := 0
	for _, p := range ps {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), dir) {
			if pr, err := os.FindProcess(atoi(filepath.Base(filepath.Dir(p)))); err == nil && pr.Kill() == nil {
				n++
			}
		}
	}
	if n == 0 {
		t.Fatal("no keeper found")
	}
}

func atoi(s string) (n int) {
	for _, c := range s {
		n = n*10 + int(c-'0')
	}
	return n
}

// The owner lists, reads and stops commands; the chat hears of it without being woken.
func TestOwnerReadsAndStopsProcesses(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{call(bg("a", "for i in 1 2 3; do echo line $i; done; echo key "+secret+"; sleep 600")), say("on"), say("noted")}}
	a := shellAgent(t, sc, t.TempDir(), t.TempDir())
	ctx := t.Context()
	info, _, err := run(t, a, "serve")
	if err != nil {
		t.Fatal(err)
	}
	ps, err := a.Processes(ctx, info.ID)
	if err != nil || len(ps) != 1 || !strings.Contains(ps[0].Tail, "line 3") {
		t.Fatal(ps, err)
	}
	id := ps[0].ID
	l, err := a.ProcessLog(ctx, info.ID, ProcessQuery{ID: id})
	if err != nil || !strings.HasPrefix(l.Text, "line 1\nline 2\n") || l.Lines != 4 || strings.Contains(l.Text, secret) {
		t.Fatalf("%+v %v", l, err)
	}
	if more, _ := a.ProcessLog(ctx, info.ID, ProcessQuery{ID: id, After: l.Next}); more.Text != "" || more.Next != l.Next {
		t.Fatalf("%+v", more)
	}
	if l, _ = a.ProcessLog(ctx, info.ID, ProcessQuery{ID: id, From: 2, Count: 1}); !strings.HasPrefix(l.Text, "2: line 2\n") {
		t.Fatal(l.Text)
	}
	if l, _ = a.ProcessLog(ctx, info.ID, ProcessQuery{ID: id, Grep: "e 3"}); l.Text != "3: line 3" {
		t.Fatal(l.Text)
	}
	if _, err := a.ProcessLog(ctx, info.ID, ProcessQuery{ID: "p-00000000"}); err != ErrNoProcess {
		t.Fatal(err)
	}
	p, err := a.StopProcess(ctx, info.ID, id)
	if err != nil || p.State != "killed" {
		t.Fatal(p, err)
	}
	time.Sleep(200 * time.Millisecond)
	if len(sc.reqs) != 2 || len(liveOf(t, a, info.ID)) != 0 {
		t.Fatal("the owner's stop woke the chat")
	}
	if err := a.Prompt(ctx, info.ID, "go on"); err != nil {
		t.Fatal(err)
	}
	a.Wait(ctx, info.ID)
	all := ""
	for _, m := range sc.reqs[2].Messages {
		all += m.Content
	}
	if !strings.Contains(all, "stopped by the owner") {
		t.Fatal("the chat never heard of it")
	}
}

// Deleting a chat ends what it left running and removes the logs.
func TestDeleteStopsProcesses(t *testing.T) {
	dir := t.TempDir()
	beat := filepath.Join(dir, "beat")
	sc := &script{steps: []func(llm.Request) llm.Response{call(bg("a", "while :; do date +%N >"+beat+"; sleep 0.05; done")), say("on")}}
	a := shellAgent(t, sc, t.TempDir(), dir)
	info, _, err := run(t, a, "beat")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Delete(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	one, _ := os.ReadFile(beat)
	time.Sleep(200 * time.Millisecond)
	if two, _ := os.ReadFile(beat); string(one) != string(two) || len(a.procs.List("", false)) != 0 {
		t.Fatal("still running after the chat is gone")
	}
}

// Narrowing Chat access stops the commands of every chat, and nobody is woken for it.
func TestNarrowingStopsChatProcesses(t *testing.T) {
	e := newAccessAgent(t, call(bg("a", "serve")), say("on"))
	e.st.m, e.st.chosen = AccessFull, true
	e.run.block = make(chan struct{})
	info, _ := e.drive(t, "serve", "")
	if ps := liveOf(t, e.a, info.ID); len(ps) != 1 {
		t.Fatal(ps)
	}
	if _, err := e.a.SetChatAccess(t.Context(), string(AccessChanges)); err != nil {
		t.Fatal(err)
	}
	if ps := liveOf(t, e.a, info.ID); len(ps) != 0 {
		t.Fatal("still there", ps)
	}
	time.Sleep(200 * time.Millisecond)
	if len(e.sc.reqs) != 2 {
		t.Fatal("woken")
	}
}

// The folder and the exported variables of a chat's shell hold across calls and turns.
func TestShellStateHoldsAcrossTurns(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{call(sh("a", "mkdir -p app && cd app && export MODE=test")), say("ok"), call(sh("b", "pwd; echo $MODE")), say("ok")}}
	a := shellAgent(t, sc, t.TempDir(), t.TempDir())
	info, _, err := run(t, a, "one")
	if err != nil {
		t.Fatal(err)
	}
	a.Prompt(t.Context(), info.ID, "two")
	a.Wait(t.Context(), info.ID)
	if got := lastTool(sc.reqs[3]); !strings.Contains(got, "/app\ntest\n[exit 0]") {
		t.Fatal(got)
	}
}

// Commands that end and turns that start the next one must not go on for days without the owner.
func TestNewsStopsWakingAChatWithoutItsOwner(t *testing.T) {
	sc := &script{}
	for range maxWakes + 3 {
		sc.steps = append(sc.steps, say("noted"))
	}
	a := newAgent(t, sc, allowAll)
	info, _, err := run(t, a, "keep an eye on it")
	if err != nil {
		t.Fatal(err)
	}
	for i := range maxWakes + 5 {
		if err := a.Notify(t.Context(), info.ID, Notice{ID: strconv.Itoa(i), Kind: "process", Title: "p ended"}, true); err != nil {
			t.Fatal(err)
		}
		if _, err := a.Wait(t.Context(), info.ID); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(sc.reqs); n != 1+maxWakes {
		t.Fatalf("%d calls, want %d", n, 1+maxWakes)
	}
	told := 0
	for _, e := range events(t, a, info.ID) {
		if e.Type == EvNotice && e.Notice.Kind == "runner" {
			told++
		}
	}
	if told != 1 {
		t.Fatalf("the owner was told %d times", told)
	}
	if err := a.Prompt(t.Context(), info.ID, "continue"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	if last := sc.reqs[len(sc.reqs)-1].Messages; !strings.Contains(last[len(last)-1].Content, "News from the runner") {
		t.Fatal("the news that waited is lost")
	}
}
