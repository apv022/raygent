package tui

import (
	"context"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
)

type continuityFixture struct {
	core.Core
	connections int
	cursors     chan int64
}

func (f *continuityFixture) Session(context.Context, core.SessionID) (core.SessionInfo, error) {
	epoch := "first"
	if f.connections >= 2 {
		epoch = "restarted"
	}
	return core.SessionInfo{ID: "chat", StreamEpoch: epoch, State: core.StateIdle, Title: "chat"}, nil
}
func (f *continuityFixture) Events(ctx context.Context, id core.SessionID, after int64) (<-chan core.Event, error) {
	f.cursors <- after
	f.connections++
	ch := make(chan core.Event, 3)
	switch f.connections {
	case 1:
		ch <- core.Event{Session: id, Seq: 1, Type: core.EvUser, Text: "question"}
		ch <- core.Event{Session: id, Seq: 2, Type: core.EvText, Text: "partial"}
		close(ch)
	case 2:
		ch <- core.Event{Session: id, Seq: 2, Type: core.EvText, Text: "duplicate should be ignored"}
		ch <- core.Event{Session: id, Seq: 3, Type: core.EvText, Text: " continues"}
		close(ch)
	default:
		ch <- core.Event{Session: id, Seq: 1, Type: core.EvUser, Text: "question"}
		ch <- core.Event{Session: id, Seq: 2, Type: core.EvText, Text: "replayed complete reply"}
		go func() { <-ctx.Done(); close(ch) }()
	}
	return ch, nil
}
func TestTerminalStreamResumeAndEpochReplay(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &continuityFixture{cursors: make(chan int64, 5)}
	updates := make(chan streamUpdate, 64)
	go followSession(ctx, f, "chat", 7, updates, time.Millisecond)
	u := ui{cur: "chat", followGen: 7, input: []rune("unsent draft"), defaultModel: "main"}
	deadline := time.After(time.Second)
	resets, events := 0, 0
	for events < 5 {
		select {
		case v := <-updates:
			if v.reset {
				resets++
			}
			if v.event != nil {
				events++
			}
			u.applyStream(v)
		case <-deadline:
			t.Fatal("stream did not resume")
		}
	}
	if resets != 2 {
		t.Fatalf("expected only initial + changed epoch replay, got %d", resets)
	}
	for _, want := range []int64{0, 2, 0} {
		if got := <-f.cursors; got != want {
			t.Fatalf("cursor %d want %d", got, want)
		}
	}
	if len(u.blocks) != 2 || u.blocks[1].text != "replayed complete reply" || string(u.input) != "unsent draft" {
		t.Fatalf("replay or draft: %+v", u)
	}
	// Old queued events from a cancelled/reopened session must not apply.
	u.applyStream(streamUpdate{gen: 6, id: "chat", event: &core.Event{Session: "chat", Seq: 3, Type: core.EvText, Text: "stale"}})
	if u.blocks[1].text != "replayed complete reply" {
		t.Fatal("stale generation applied")
	}
}
func TestTerminalOfflineKeepsDraftAndHidesStaleApproval(t *testing.T) {
	u := ui{ctx: t.Context(), cur: "chat", streamStatus: "Runner disconnected", state: core.StateConfirming,
		blocks: []*block{{kind: bConfirm, status: "pending", conf: &core.ConfirmInfo{ID: "old"}}}}
	if u.pending() != nil {
		t.Fatal("offline approval exposed")
	}
	u.send("not delivered")
	if string(u.input) != "not delivered" {
		t.Fatal("draft lost")
	}
	u.streamStatus = ""
	u.state = core.StateIdle
	if u.pending() != nil {
		t.Fatal("stale approval survived restart")
	}
}
