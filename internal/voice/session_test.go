package voice

import (
	"context"
	"errors"
	"sync"
	"testing"
)

func TestSessionsRendererDetachAndGeneration(t *testing.T) {
	var s Sessions
	if _, e := s.Start("phone", "anchor", false); e == nil {
		t.Fatal("started without a visible, explicit request")
	}
	call, e := s.Start("phone", "anchor", true)
	if e != nil {
		t.Fatal(e)
	}
	ctx, e := s.claim("phone", call)
	if e != nil {
		t.Fatal(e)
	}
	// A UI disappearing (e.g. Home or lock) is not the audio transport closing.
	// UI observe on return must not create a new generation or move runners.
	if viewed, err := s.Observe("phone"); err != nil || viewed != call || ctx.Err() != nil {
		t.Fatal("renderer reattach changed active call")
	}
	if _, e = s.Observe("other-phone"); e == nil {
		t.Fatal("cross-owner view")
	}
	if _, e = s.claim("phone", Call{ID: call.ID, Runner: "laptop"}); e == nil {
		t.Fatal("runner substitution")
	}
	if !s.Stop("phone", call.ID) || ctx.Err() == nil {
		t.Fatal("transport did not cancel")
	}
	if _, e = s.Observe("phone"); e == nil {
		t.Fatal("stopped call revived on reattach")
	}
	next, e := s.Start("phone", "anchor", true)
	if e != nil {
		t.Fatal(e)
	}
	if s.Stop("phone", call.ID) || next.ID == call.ID {
		t.Fatal("old stop affected new call")
	}
	if !s.Stop("phone", next.ID) {
		t.Fatal("could not stop new call")
	}
}

func TestSessionsConcurrentAdmission(t *testing.T) {
	var s Sessions
	var wg sync.WaitGroup
	results := make(chan Call, 12)
	for i := 0; i < cap(results); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if call, err := s.Start("phone", "anchor", true); err == nil {
				results <- call
			}
		}()
	}
	wg.Wait()
	close(results)
	if len(results) != 1 {
		t.Fatal("did not admit exactly one call")
	}
}

func TestSessionsTransportLossDoesNotReconnect(t *testing.T) {
	var s Sessions
	call, err := s.Start("phone", "anchor", true)
	if err != nil {
		t.Fatal(err)
	}
	lost := errors.New("disconnected")
	if err := s.Run("phone", call, func(ctx context.Context) error {
		if _, err := s.claim("phone", call); err == nil {
			t.Fatal("second audio worker attached")
		}
		return lost
	}); !errors.Is(err, lost) {
		t.Fatalf("wrong transport result: %v", err)
	}
	if _, err := s.Observe("phone"); err == nil {
		t.Fatal("transport loss left a live call")
	}
	if err := s.Run("phone", call, func(context.Context) error {
		t.Fatal("old transport restarted")
		return nil
	}); err == nil {
		t.Fatal("old generation accepted")
	}
}
