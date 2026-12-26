package remote

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

// A phone lists, reads, types into and stops the commands of a chat on its paired runner.
func TestProcessControlsOverPairedTransport(t *testing.T) {
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	phone := me.AddDevice("phone", false)
	var host core.Core = fakecore.New("host", fakecore.Options{})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "host")

	s, err := host.Start(ctx, core.NewSession{Prompt: "demo:build", Mode: core.ModeCoder, Project: "~/code/demo-app"})
	if err != nil {
		t.Fatal(err)
	}
	var term core.ProcessInfo
	for end := time.Now().Add(5 * time.Second); term.ID == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		list, err := c.Processes(ctx, s.ID)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range list {
			if p.PTY {
				term = p
			}
		}
	}
	if term.ID == "" {
		t.Fatal("no terminal in the demo task")
	}
	if err := c.TypeProcess(ctx, s.ID, term.ID, "1+1\r"); err != nil {
		t.Fatal(err)
	}
	log, err := c.ProcessLog(ctx, s.ID, core.ProcessQuery{ID: term.ID, After: -1})
	if err != nil || !strings.Contains(log.Text, "1+1") || log.Next == 0 {
		t.Fatalf("log %+v %v", log, err)
	}
	if p, err := c.StopProcess(ctx, s.ID, term.ID); err != nil || p.State != "killed" {
		t.Fatalf("stop %+v %v", p, err)
	}
	if err := c.TypeProcess(ctx, s.ID, term.ID, "x"); err == nil {
		t.Fatal("typed into an ended command")
	}

	host = chatHost{host} // a runner without the controls
	if err := c.TypeProcess(ctx, s.ID, term.ID, "x"); !errors.Is(err, core.ErrNoControl) {
		t.Fatalf("an older runner answered %v", err)
	}
}
