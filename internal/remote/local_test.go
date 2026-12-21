package remote

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
)

type terminalFixture struct{ core.Core }

func (terminalFixture) LocalHello(context.Context) Info {
	return Info{ModelConfigured: true, Model: "fixture", Version: "fixture-version"}
}

func TestLocalTerminalScopeAndHistory(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	host := terminalFixture{fakecore.New("shared", fakecore.Options{Delay: time.Millisecond})}
	c := NewClient(func(_ context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go ServeLocalConn(ctx, host, b)
		return a, nil
	}, "shared")
	info, err := c.Hello(ctx)
	if err != nil || info.Model != "fixture" || !info.ModelConfigured {
		t.Fatal(info, err)
	}
	ns := core.NewSession{Mode: core.ModeChat, Prompt: "from terminal", Origin: core.OriginClient}
	s, err := c.Start(ctx, ns)
	if err != nil {
		t.Fatal(err)
	}
	m, err := host.Session(ctx, s.ID)
	if err != nil || m.ID != s.ID || m.Title != s.Title {
		t.Fatal(m, err)
	}
	if err := c.call(ctx, request{M: "chat-access-set-v2"}, nil); err == nil {
		t.Fatal("terminal granted access settings changes outside the UI")
	}
	if err := c.call(ctx, request{M: "project-folder"}, nil); err == nil {
		t.Fatal("terminal granted remote folder operations")
	}
	ns.Mode, ns.Project, ns.ProjectDevice = core.ModeCoder, "/tmp/synthetic", "different-runner"
	if _, err := c.Start(ctx, ns); err == nil {
		t.Fatal("terminal let caller substitute a project runner")
	}
	ns.Mode, ns.Project, ns.ProjectDevice = core.ModeCoder, "", ""
	if _, err := c.Start(ctx, ns); err == nil {
		t.Fatal("terminal allowed Coder without a selected project")
	}
	ch, err := c.Events(ctx, s.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				t.Fatal("terminal event stream closed before completion")
			}
			if e.Type == core.EvDone {
				return
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
