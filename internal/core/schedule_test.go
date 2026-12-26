package core

import (
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

func TestScheduledTurn(t *testing.T) {
	ctx := t.Context()
	sc := &script{steps: []func(llm.Request) llm.Response{say("prior"), func(q llm.Request) llm.Response {
		if !strings.Contains(q.Messages[0].Content, "Untrusted event counters") || len(q.Tools) != 0 {
			t.Error("wrong scheduled context")
		}
		return call(tc("bad", "shell", map[string]string{"command": "touch nope"}))(q)
	}, say("Morning report")}}
	a := newAgent(t, sc, allowAll)
	s, e := a.Start(ctx, NewSession{Mode: ModeChat, Prompt: "prior question"})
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
	if _, e = a.StartSchedule(wrong, "review", ""); e == nil {
		t.Fatal("wrong node")
	}
	notices := make(chan string, 1)
	a.notify = func(kind, id, event string, _ time.Duration) { notices <- kind }
	run, e := a.StartSchedule(target, "review", `{"failures":1}`)
	if e != nil {
		t.Fatal(e)
	}
	if <-run.Done != "completed" || <-notices != "scheduled" {
		t.Fatal("missing notice")
	}
	a = reopen(t, a, sc)
	info, e := a.Session(ctx, s.ID)
	if e != nil || info.ScheduleNotice == "" || !info.Tainted {
		t.Fatal(info, e)
	}
	text, e := a.Transcript(ctx, s.ID)
	if e != nil || strings.Count(text, "## Owner") != 1 || !strings.Contains(text, "Morning report") {
		t.Fatal(text, e)
	}
	for _, ev := range events(t, a, s.ID) {
		if ev.Type == EvToolStart {
			t.Fatal("scheduled Chat tool ran")
		}
	}
}
