package core

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/llm"
)

func TestRecallAfterRestart(t *testing.T) {
	env := &grantEnv{}
	a := newGrantAgent(t, &script{steps: []func(llm.Request) llm.Response{say("orchid answer"), say("orchid archived"), say("orchid revoked"), say("orchid tainted")}}, env)
	ns := NewSession{Mode: ModeChat, Prompt: "orchid fixture", Grants: []string{"skills"}}
	visible := startWait(t, a, ns)
	archived := startWait(t, a, ns)
	revoked := startWait(t, a, ns)
	ns.Tainted = true
	startWait(t, a, ns)
	if err := a.Archive(t.Context(), archived.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := a.SetGrants(t.Context(), revoked.ID, nil); err != nil {
		t.Fatal(err)
	}
	a.Close()
	search := func(answer Answer) string {
		step := call(tc("find", "memory", map[string]string{"action": "history", "subject": "Orchid"}))
		sc := &script{steps: []func(llm.Request) llm.Response{step, say("ok")}}
		b := newGrantAgent(t, sc, env)
		defer b.Close()
		b.access = (&memAccess{}).ctl() // Ask Before Changes
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		info, err := b.Start(ctx, NewSession{Mode: ModeChat, Prompt: "find it", Grants: []string{"skills"}})
		if err != nil {
			t.Fatal(err)
		}
		answerConfirms(t, b, info.ID, answer)
		if _, err = b.Wait(ctx, info.ID); err != nil {
			t.Fatal(err)
		}
		return lastTool(sc.reqs[1])
	}
	if got := search(AnswerDeny); strings.Contains(got, "orchid answer") {
		t.Fatal(got)
	}
	got := search(AnswerOnce)
	for _, want := range []string{string(visible.ID), "orchid answer", "orchid fixture", visible.Created.UTC().Format("2006-01-02")} {
		if !strings.Contains(got, want) {
			t.Fatal(want, got)
		}
	}
	for _, bad := range []string{"archived", "revoked", "tainted"} {
		if strings.Contains(got, bad) {
			t.Fatal(got)
		}
	}
}

func TestRecallBounds(t *testing.T) {
	env := &grantEnv{}
	a := newGrantAgent(t, &script{steps: []func(llm.Request) llm.Response{say("ok"), say("ok")}}, env)
	ns := NewSession{Mode: ModeChat, Prompt: "ok", Grants: []string{"skills"}}
	id := startWait(t, a, ns).ID
	caller, _ := a.get(startWait(t, a, ns).ID)
	src, _ := a.get(id)
	src.mu.Lock()
	src.emitLocked(Event{Type: EvUser, Text: "outside-the-budget"})
	src.history = nil // original events survive model compaction
	for i := range 10000 {
		kind := EvUser
		if i%2 == 0 {
			kind = EvReasoning
		}
		src.emitLocked(Event{Type: kind, Text: strings.Repeat("x", 2048) + " orchid"})
	}
	src.emitLocked(Event{Type: EvDone, Text: "orchid password: synthetic"})
	src.mu.Unlock()
	if len(a.recall(t.Context(), caller, "outside-the-budget")) != 0 {
		t.Fatal("scanned beyond budget")
	}
	hits := a.recall(t.Context(), caller, "orchid")
	if len(hits) != 6 {
		t.Fatal(len(hits))
	}
	for _, h := range hits {
		if len(h.Excerpt) > 250 || h.Role != "owner" {
			t.Fatal(h)
		}
	}
	t.Logf("10000 events returned %d excerpts of %d bytes", len(hits), len(hits[0].Excerpt))
	caller.tsess.CanRecall = func(string) bool { return false }
	if len(a.recall(t.Context(), caller, "orchid")) != 0 {
		t.Fatal("denied source")
	}
}

func TestHistoryApprovalIsolation(t *testing.T) {
	sc := &script{}
	for _, id := range []string{"one", "two", "three"} {
		sc.steps = append(sc.steps, call(tc(id, "memory", map[string]string{"action": "history", "subject": "missing"})))
	}
	sc.steps = append(sc.steps, say("done"))
	a := newGrantAgent(t, sc, &grantEnv{})
	a.access = (&memAccess{}).ctl()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	info, err := a.Start(ctx, NewSession{Mode: ModeChat, Prompt: "look up missing", Grants: []string{"skills"}})
	if err != nil {
		t.Fatal(err)
	}
	events, err := a.Events(ctx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for e := range events {
		if e.Type == EvDone {
			break
		}
		if e.Type != EvConfirm {
			continue
		}
		count++
		if !strings.Contains(e.Confirm.Reason, "dated excerpts") {
			t.Fatal(e.Confirm)
		}
		if err = a.Confirm(ctx, info.ID, e.Confirm.ID, AnswerOnce); err != nil {
			t.Fatal(err)
		}
	}
	if count != 3 || ctx.Err() != nil {
		t.Fatal(count, ctx.Err())
	}
	for _, info := range []SessionInfo{
		{Mode: ModeChat, Origin: OriginSchedule},
		{Mode: ModeChat, Origin: OriginDelegate},
		{Mode: ModeCoder, Origin: OriginClient, Project: "/fixture"},
		{Mode: ModeChat, Origin: OriginClient, Parent: "child"},
	} {
		s := &session{info: info, a: a}
		s.initToolSession(a)
		if s.tsess.RecallChats != nil {
			t.Fatal("inherited history", info)
		}
	}
}

func TestRecallRanksAcrossChats(t *testing.T) {
	env := &grantEnv{}
	long := strings.Repeat("Filler about nothing in particular. ", 20) + "We chose the oak shelves for the north wall. " + strings.Repeat("More filler here. ", 20)
	a := newGrantAgent(t, &script{steps: []func(llm.Request) llm.Response{
		say(long), say("Shelves are flat things."), say("shelves"), say("shelves"), say("shelves"), say("x"),
	}}, env)
	ns := NewSession{Mode: ModeChat, Prompt: "which shelves go on the north wall?", Grants: []string{"skills"}}
	want := startWait(t, a, ns)
	ns.Prompt = "what are shelves?"
	noisy := startWait(t, a, ns)
	for range 3 {
		prompt(t, a, noisy.ID, "tell me about shelves again")
	}
	ns.Prompt = "x"
	caller, _ := a.get(startWait(t, a, ns).ID)
	hits := a.recall(t.Context(), caller, "oak shelves for the north walls")
	if len(hits) == 0 || hits[0].Session != string(want.ID) || hits[0].Title == "" {
		t.Fatalf("%+v", hits)
	}
	if !strings.Contains(hits[0].Excerpt+hits[1].Excerpt, "oak shelves for the north wall") {
		t.Fatal("the excerpt misses the point:", hits[0].Excerpt)
	}
	chats := map[string]int{}
	for _, h := range hits[:min(3, len(hits))] {
		chats[h.Session]++
	}
	if len(chats) < 2 {
		t.Fatal("one chat took every place", hits)
	}
}
