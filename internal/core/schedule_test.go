package core

import (
	"crypto/rand"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/rules"
	"github.com/apv022/raygent/internal/tools"
)

func TestScheduledTurn(t *testing.T) {
	ctx := t.Context()
	var defs []llm.Tool
	sc := &script{steps: []func(llm.Request) llm.Response{func(q llm.Request) llm.Response { defs = q.Tools; return say("prior")(q) }, func(q llm.Request) llm.Response {
		if !strings.Contains(q.Messages[len(q.Messages)-1].Content, "Untrusted event counters") || !reflect.DeepEqual(q.Tools, defs) {
			t.Error("wrong scheduled context")
		}
		return call(runCall("bad", "pwd"))(q)
	}, say("Morning report")}}
	a, err := New(Options{AgentDir: t.TempDir(), Node: "desk", Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }, Tools: tools.Config{Runner: &recRunner{}}, Decider: decider(func(_ rules.Call, s rules.Session) rules.Decision {
		if s.Origin != "client" || s.Tainted {
			t.Error(s)
		}
		return rules.Decision{Action: rules.Deny}
	})})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	s, e := a.Start(ctx, NewSession{Mode: ModeChat, Grants: []string{"run"}, Prompt: "prior question"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = a.Wait(ctx, s.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = a.ScheduleTarget(string(s.ID), secret); e == nil {
		t.Fatal("stored secret")
	}
	target, e := a.ScheduleTarget(string(s.ID), "review")
	if e != nil {
		t.Fatal(e)
	}
	wrong := target
	wrong.Node = "elsewhere"
	if _, e = a.StartSchedule(wrong, jobs.Start{RunID: rand.Text(), Prompt: "review"}); e == nil {
		t.Fatal("wrong node")
	}
	notices := make(chan string, 1)
	a.notify = func(kind, id, event string, _ time.Duration) { notices <- kind }
	run, e := a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "review", Data: `{"failures":1}`})
	if e != nil {
		t.Fatal(e)
	}
	if (<-run.Done).Status != jobs.Completed || <-notices != "scheduled" {
		t.Fatal("missing notice")
	}
	a = reopen(t, a, sc)
	info, e := a.Session(ctx, s.ID)
	if e != nil || info.ScheduleNotice == "" || info.Tainted {
		t.Fatal(info, e)
	}
	text, e := a.Transcript(ctx, s.ID)
	if e != nil || strings.Count(text, "## Owner") != 1 || !strings.Contains(text, "Morning report") {
		t.Fatal(text, e)
	}
	if !hasEvent(events(t, a, s.ID), EvToolDenied) {
		t.Fatal("missing denial")
	}
	for _, ev := range events(t, a, s.ID) {
		if ev.Type == EvToolStart {
			t.Fatal("scheduled Chat tool ran")
		}
	}
}

func TestScheduledChatUsesCurrentWorkbox(t *testing.T) {
	e := newAccessAgent(t, call(runCall("manual", "touch fixture")), say("ready"), call(runCall("scheduled", "touch fixture"), runCall("read", "pwd")), say("ok"), call(runCall("revoked", "touch fixture")), say("off"))
	ctx := t.Context()
	if _, err := e.a.SetChatAccess(ctx, "full"); err != nil {
		t.Fatal(err)
	}
	s, _ := e.drive(t, "test", "")
	target, err := e.a.ScheduleTarget(string(s.ID), "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, level := range []string{"full", "off"} {
		if _, err := e.a.SetChatAccess(ctx, level); err != nil {
			t.Fatal(err)
		}
		job, err := e.a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "test"})
		if err != nil {
			t.Fatal(err)
		}
		select {
		case result := <-job.Done:
			if result.Status != jobs.Completed || e.run.count() != 3 {
				t.Fatal(level, result, e.run.count())
			}
		case <-time.After(3 * time.Second):
			t.Fatal("unexpected confirmation")
		}
	}
}
