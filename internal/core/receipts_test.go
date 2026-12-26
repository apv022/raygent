package core

import (
	"os"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/llm"
)

func reopenSession(t *testing.T, a *Agent, sc *script) *Agent {
	t.Helper()
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := New(Options{Node: "desk", AgentDir: a.dir, Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { b.Close() })
	return b
}

func TestFollowUpAdmissionSurvivesReconnect(t *testing.T) {
	gate := make(chan struct{})
	sc := &script{steps: []func(llm.Request) llm.Response{say("first"), say("second")}, gate: gate}
	a := newAgent(t, sc, allowAll)
	ctx := t.Context()
	info, err := a.Start(ctx, NewSession{Prompt: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	keys := []string{strings.Repeat("a", 32), strings.Repeat("b", 32)}
	for _, key := range keys {
		req := WithRequestID(ctx, key)
		for range 2 {
			if err := a.Prompt(req, info.ID, "again"); err != nil {
				t.Fatal(err)
			}
		}
		if err := a.Prompt(req, info.ID, "changed"); err == nil {
			t.Fatal("accepted conflicting retry")
		}
	}
	close(gate)
	if _, err := a.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	b := reopenSession(t, a, sc)
	restored, err := b.Session(ctx, info.ID)
	if err != nil || restored.StreamEpoch == info.StreamEpoch {
		t.Fatal("stream epoch was reused")
	}
	for _, key := range keys {
		if err := b.Prompt(WithRequestID(ctx, key), info.ID, "again"); err != nil {
			t.Fatal(err)
		}
	}
	counts := map[string]int{}
	for _, ev := range events(t, b, info.ID) {
		if ev.Type == EvQueued || ev.Type == EvPickup {
			counts[string(ev.Type)+ev.RequestID]++
		}
	}
	for _, key := range keys {
		if counts["queued"+key] != 1 || counts["pickup"+key] != 1 {
			t.Fatal(counts)
		}
	}
	sc.mu.Lock()
	defer sc.mu.Unlock()
	if len(sc.reqs) != 2 {
		t.Fatal("extra inference", len(sc.reqs))
	}
	n := 0
	for _, m := range sc.reqs[1].Messages {
		if noTail(m.Content) == "again" {
			n++
		}
	}
	if n != 2 {
		t.Fatal("incorrect duplicate handling", n)
	}
}

func TestUnconfirmedReceiptRequiresReview(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("ok")}}
	a := newAgent(t, sc, allowAll)
	info, _, err := run(t, a, "start")
	if err != nil {
		t.Fatal(err)
	}
	s, err := a.get(info.ID)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate interruption at the durable admission boundary before pickup.
	f := followUp{id: randomHex(16), text: "protect " + secret, queued: true}
	s.mu.Lock()
	_, err = a.admitLocked(s, f)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	b := reopenSession(t, a, sc)
	data, err := os.ReadFile(logPath(a.dir, info.ID, "desk", 1))
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal("unredacted admission")
	}
	if err := b.Prompt(WithRequestID(t.Context(), f.id), info.ID, f.text); err == nil {
		t.Fatal("silently retried")
	}
	if !hasEvent(events(t, b, info.ID), EvWaiting) {
		t.Fatal("missing review notice")
	}
}

func TestStartReceiptConcurrentRetryAndRestart(t *testing.T) {
	sc := &script{steps: []func(llm.Request) llm.Response{say("first")}}
	a := newAgent(t, sc, allowAll)
	ctx := t.Context()
	ns := NewSession{RequestID: strings.Repeat("c", 32), Prompt: "make one task", Mode: ModeChat}
	results := make(chan SessionID, 12)
	for range 12 {
		go func() {
			info, e := a.Start(ctx, ns)
			if e != nil {
				t.Error(e)
			}
			results <- info.ID
		}()
	}
	id := <-results
	for range 11 {
		if next := <-results; next != id || next == "" {
			t.Fatal("duplicate session", id, next)
		}
	}
	if _, e := a.Wait(ctx, id); e != nil {
		t.Fatal(e)
	}
	b := reopenSession(t, a, sc)
	got, e := b.Start(ctx, ns)
	if e != nil || got.ID != id {
		t.Fatal(got, e)
	}
	ns.Project = "/tmp/another-project"
	if _, e := b.Start(ctx, ns); e == nil {
		t.Fatal("changed target accepted")
	}
	ns.RequestID = "invalid"
	if _, e := b.Start(ctx, ns); e == nil {
		t.Fatal("bad request ID accepted")
	}
	if list, _ := b.Sessions(ctx); len(list) != 1 {
		t.Fatal(len(list))
	}
}

func TestStartReceiptBeforeFirstTurn(t *testing.T) {
	sc := &script{}
	a := newAgent(t, sc, allowAll)
	ctx := t.Context()
	ns := NewSession{RequestID: randomHex(16), Prompt: "protect " + secret, Mode: ModeChat}
	s, err := a.newSession(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.log.close(); err != nil {
		t.Fatal(err)
	}
	b := reopenSession(t, a, sc)
	info, err := b.Start(ctx, ns)
	if err != nil || info.ID != s.info.ID || info.State != StateIdle {
		t.Fatal("restarted unconfirmed turn", info, err)
	}
	data, err := os.ReadFile(logPath(a.dir, info.ID, "desk", 1))
	if err != nil || strings.Contains(string(data), secret) {
		t.Fatal("unredacted initial admission")
	}
	if !hasEvent(events(t, b, info.ID), EvWaiting) {
		t.Fatal("missing review notice")
	}
}
