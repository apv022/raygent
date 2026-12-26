package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/sollink"
)

// TestLiveSol runs the Sol tools against a real daemon in a throwaway home. It is off unless
// RAYGENT_LIVE_SOL names the sol binary and HOME is that throwaway home (docs/SOL-NATIVE.md).
func TestLiveSol(t *testing.T) {
	bin := os.Getenv("RAYGENT_LIVE_SOL")
	if bin == "" {
		t.Skip("set RAYGENT_LIVE_SOL to a sol binary with a running throwaway daemon")
	}
	t.Setenv("RAYGENT_SOL", bin)
	ctx := context.Background()
	link, err := sollink.Connect(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Sol: link, StateDir: t.TempDir(), AgentDir: t.TempDir()}
	r := &solRig{t: t, cfg: cfg, s: &Session{ID: "live", LocalNow: time.Now}}
	find, do := &solFindTool{cfg}, &solDoTool{cfg}
	t.Log(r.run(find, m{"check": true}).Output)
	t.Log(r.run(find, m{"query": "add a reminder"}).Output)
	t.Log(r.run(find, m{"query": "physics"}).Output)
	if res := r.run(do, m{"action": "tasks.add", "args": m{"title": "live", "due": "tomorrow"}}); res.IsError {
		t.Fatal(res.Output)
	} else {
		t.Log(res.Output)
	}
	run := fmt.Sprint(time.Now().UnixNano())
	items := make([]m, 622)
	for i := range items {
		items[i] = m{"title": fmt.Sprintf("batch %s %d", run, i), "due": "2026-12-30"}
	}
	start := time.Now()
	res := r.run(do, m{"action": "tasks.add", "items": items})
	t.Log(time.Since(start), res.Output)
	if res.IsError {
		t.Fatal("batch")
	}
	raw, err := link.Call(ctx, "tasks.search", json.RawMessage(`{"query":"batch `+run+`"}`), "", time.Second)
	if err != nil || strings.Count(string(raw), "batch "+run) != 622 {
		t.Fatalf("%d of 622 found (%v)", strings.Count(string(raw), "batch "+run), err)
	}
	res = r.run(do, m{"action": "tasks.search", "args": m{"query": "batch " + run}, "fields": []string{"id", "title", "due"}, "limit": 3})
	t.Log(res.Output)
	res = r.run(do, m{"action": "calendar.add", "args": m{"title": "live", "start": "2026-12-30T10:00", "zone": "America/New_York"}})
	t.Log(res.Output) // outside the key: Sol asks, answered below by the test's owner
}

// TestLiveSolApproval shows the Inbox path on a real daemon. Same switch.
func TestLiveSolApproval(t *testing.T) {
	bin := os.Getenv("RAYGENT_LIVE_SOL")
	if bin == "" {
		t.Skip("set RAYGENT_LIVE_SOL")
	}
	t.Setenv("RAYGENT_SOL", bin)
	link, err := sollink.Connect(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var p *sollink.PendingError
	_, err = link.Call(context.Background(), "tasks.delete", json.RawMessage(`{"ids":["none"]}`), "", time.Second)
	if !errors.As(err, &p) {
		t.Fatalf("a deletion ran without the owner: %v", err)
	}
	t.Log(p)
}
