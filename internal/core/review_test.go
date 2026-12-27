package core

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/sandbox"
	"github.com/apv022/raygent/internal/tools"
)

// Regressions that an independent review of the locations found.

func (e *hostAgent) again(t *testing.T, id SessionID, text string) {
	t.Helper()
	if err := e.a.Prompt(t.Context(), id, text); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(t.Context(), id); err != nil {
		t.Fatal(err)
	}
}

func (e *hostAgent) move(t *testing.T, id SessionID, c AccessChange) {
	t.Helper()
	if _, err := e.a.SetAccess(t.Context(), id, c); err != nil {
		t.Fatal(err)
	}
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// "Always" for a push is about that push, not about what a later script does beside it.
func TestAnAnswerCoversOnlyWhatItNamed(t *testing.T) {
	for _, level := range []AccessMode{AccessAsk, AccessFull} {
		e := newHostAgent(t, &memAccess{at: OnHost, m: level, chosen: true},
			call(runCall("a", "git push nowhere main")), say("one"),
			call(runCall("b", "touch beside; sudo -n true; git push nowhere main")), say("two"),
			call(runCall("c", "touch beside; git push nowhere main")), say("three"))
		info, asks := e.drive(t, "push", AnswerAlways)
		if asks != 1 {
			t.Fatal(level, asks)
		}
		seen, dones := 1, 1
		// ask sends the next message and gives the question it leads to, nil when it just ends.
		ask := func() *ConfirmInfo {
			t.Helper()
			if err := e.a.Prompt(t.Context(), info.ID, "again"); err != nil {
				t.Fatal(err)
			}
			ch, err := e.a.Events(t.Context(), info.ID, 0)
			if err != nil {
				t.Fatal(err)
			}
			confirms, done := 0, 0
			for ev := range ch {
				switch ev.Type {
				case EvConfirm:
					if confirms++; confirms > seen {
						seen++
						dones++
						return ev.Confirm
					}
				case EvDone:
					if done++; done > dones {
						dones++
						return nil
					}
				}
			}
			t.Fatal("no end")
			return nil
		}
		c := ask()
		if c == nil || !strings.Contains(c.Match, "as administrator: sudo") || strings.Contains(c.Match, "touch") != (level == AccessAsk) || exists(filepath.Join(e.home, "beside")) {
			t.Fatalf("%s: administrator rights rode along with a push: %+v", level, c)
		}
		if err := e.a.Confirm(t.Context(), info.ID, c.ID, AnswerDeny); err != nil {
			t.Fatal(err)
		}
		_, _ = e.a.Wait(t.Context(), info.ID)
		c = ask()
		if (c == nil) != (level == AccessFull) {
			t.Fatalf("%s, an ordinary command beside an allowed push: %+v", level, c)
		}
		if c != nil {
			_ = e.a.Confirm(t.Context(), info.ID, c.ID, AnswerDeny)
		}
	}
}

// A program that outlives a move can be read and stopped, and typing into it is refused.
func TestAMovedChatDoesNotTypeOnHost(t *testing.T) {
	var id string
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true},
		call(tc("a", "shell", map[string]any{"command": "bash", "pty": true})), say("one"),
		call(tc("l", "process", map[string]any{"action": "list"})),
		func(r llm.Request) llm.Response {
			out := lastTool(r)
			id = strings.Fields(out[strings.Index(out, "p-"):])[0]
			return call(tc("b", "process", map[string]any{"action": "input", "id": id, "input": "echo x > moved\n"}))(r)
		},
		func(r llm.Request) llm.Response {
			return call(tc("c", "process", map[string]any{"action": "stop", "id": id}))(r)
		}, say("two"))
	info, _ := e.drive(t, "go", "")
	e.move(t, info.ID, AccessChange{Location: InPodman})
	e.again(t, info.ID, "again")
	n := len(e.sc.reqs)
	if got := lastTool(e.sc.reqs[n-2]); !strings.Contains(got, "before it was moved") || exists(filepath.Join(e.home, "moved")) {
		t.Fatal(got)
	}
	if got := lastTool(e.sc.reqs[n-1]); strings.Contains(got, "not run") {
		t.Fatal("it cannot be stopped any more:", got)
	}
}

// What works in a container does not write what Host will run, nor use a yes given for it.
func TestPlacesDoNotMixInSchedules(t *testing.T) {
	m, err := jobs.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	host := &ownHost{}
	e := &hostAgent{accessEnv: &accessEnv{run: &recRunner{}, st: &memAccess{at: OnHost, m: AccessAsk, chosen: true}, sol: &fakeSol{}}, home: t.TempDir()}
	e.sc = &script{steps: []func(llm.Request) llm.Response{
		call(tc("a", "schedule", map[string]any{"action": "create", "title": "tidy", "kind": "work", "text": "look at the disk", "every": "30m"})), say("one"),
		call(tc("b", "schedule", map[string]any{"action": "update", "id": "tidy", "text": "other words"})), say("two"),
		call(runCall("c", "touch made")), say("skipped"),
		call(runCall("d", "touch made")), say("made"),
	}}
	dir := t.TempDir()
	e.a, err = New(Options{Node: "desk", AgentDir: dir, Decider: decider(allowAll), Access: e.st.ctl(), Sandbox: &policyBox{}, Schedules: &Schedules{Manager: m, Host: host},
		Models: func(string) (Model, error) { return Model{Client: e.sc, Name: "m"}, nil },
		Tools: tools.Config{Runner: e.run, Sol: e.sol, HostDir: e.home,
			Host: &sandbox.Host{Dir: filepath.Join(dir, "sessions", ".keeper"), Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + e.home}}}})
	if err != nil {
		t.Fatal(err)
	}
	defer e.a.Close()
	host.a = e.a
	info, _ := e.drive(t, "make it", AnswerOnce)
	e.move(t, info.ID, AccessChange{Location: InPodman})
	e.again(t, info.ID, "change it")
	if got := lastTool(e.sc.reqs[len(e.sc.reqs)-1]); !strings.Contains(got, "nothing was changed") {
		t.Fatal("a chat in Podman rewrote a schedule for Host:", got)
	}
	target, err := e.a.ScheduleTarget(string(info.ID), "work")
	if err != nil {
		t.Fatal(err)
	}
	target.Location, target.Access = string(OnHost), string(AccessAsk)
	run, err := e.a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "work"})
	if err != nil {
		t.Fatal(err)
	}
	<-run.Done
	w := e.a.approvals.waitingFor(info.ID)
	if len(w) != 1 || w[0].Location != OnHost {
		t.Fatalf("left for the owner: %+v", w)
	}
	if err := e.a.Confirm(t.Context(), info.ID, w[0].ID, AnswerOnce); err == nil || !strings.Contains(err.Error(), "Move the chat to Host first") {
		t.Fatal("a yes for Host was used in Podman:", err)
	}
	if len(e.a.approvals.waitingFor(info.ID)) != 1 || e.run.count() != 0 {
		t.Fatal("the question is gone, or it ran")
	}
	e.move(t, info.ID, AccessChange{Location: OnHost})
	if err := e.a.Confirm(t.Context(), info.ID, w[0].ID, AnswerOnce); err != nil {
		t.Fatal(err)
	}
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil || !exists(filepath.Join(e.home, "made")) {
		t.Fatal("not done where it was meant for", err)
	}
}

// A level that changes while a call waits does not make the call read as never run later.
func TestReplayKeepsACallAcrossALevelChange(t *testing.T) {
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessAsk, chosen: true}, call(runCall("a", "touch made; echo REALOUT")), say("done"), say("later"))
	info, err := e.a.Start(t.Context(), NewSession{Prompt: "go", Mode: ModeChat, Grants: []string{"run"}})
	if err != nil {
		t.Fatal(err)
	}
	ch, _ := e.a.Events(t.Context(), info.ID, 0)
	for ev := range ch {
		if ev.Type == EvConfirm {
			break
		}
	}
	e.move(t, info.ID, AccessChange{Access: AccessFull})
	if _, err := e.a.Wait(t.Context(), info.ID); err != nil {
		t.Fatal(err)
	}
	e.a.Close()
	e.open(t, e.a.dir)
	e.again(t, info.ID, "what happened?")
	var all strings.Builder
	for _, m := range e.sc.reqs[len(e.sc.reqs)-1].Messages {
		all.WriteString(m.Content)
	}
	if !strings.Contains(all.String(), "REALOUT") || strings.Contains(all.String(), "stopped before this call was decided") {
		t.Fatal(all.String())
	}
}

// A paired device that knows no locations saw containers, so that is what it gets.
func TestAnOlderClientGetsAContainer(t *testing.T) {
	e := newHostAgent(t, &memAccess{at: OnHost, m: AccessFull, chosen: true}, say("hi"), say("hi"))
	for _, older := range []bool{true, false} {
		info, err := e.a.Start(t.Context(), NewSession{Prompt: "go", Mode: ModeChat, Origin: OriginClient, Unplaced: older})
		if err != nil || (info.Location == InPodman) != older {
			t.Fatal(older, info.Location, err)
		}
	}
}

// A choice that cannot be read is repaired by choosing again.
func TestADamagedChoiceIsChosenAgain(t *testing.T) {
	st := &memAccess{at: OnHost, m: AccessAsk, chosen: true}
	e := newHostAgent(t, st)
	load := e.a.access.Load
	broken := true
	e.a.access.Load = func() (StoredAccess, error) {
		if broken {
			return StoredAccess{Chats: AccessOff, ChatsChosen: true}, os.ErrInvalid
		}
		return load()
	}
	save := e.a.access.Save
	e.a.access.Save = func(c WorkChoice) error { broken = false; return save(c) }
	if got, err := e.a.SetAccess(t.Context(), "", AccessChange{Location: OnHost, Access: AccessFull}); err != nil || got.Mode != AccessFull {
		t.Fatal(got, err)
	}
}
