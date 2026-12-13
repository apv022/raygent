package remote

import (
	"context"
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

// An unreachable desktop fails every call clearly, and nothing runs anywhere else.
func TestUnavailableDesktopFailsClearly(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("me")
	desktop := me.Devices[0]
	phone := me.AddDevice("phone", false)
	host := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		ServeConn(context.Background(), host, conn, caller)
	})
	ctx := context.Background()
	before, _ := host.Sessions(ctx)

	for name, c := range map[string]core.Core{
		"removed device": NewClient(Dialer(phone.Client("raygent"), me.ID, "dev-gone"), "desktop"),
		"setup failed":   Unavailable{Name: "desktop", Cause: errors.New("sol is not running")},
	} {
		if _, err := c.Start(ctx, core.NewSession{Prompt: "rm -rf build", Origin: core.OriginClient}); err == nil {
			t.Fatalf("%s: start succeeded", name)
		}
		if _, err := c.Sessions(ctx); err == nil {
			t.Fatalf("%s: sessions succeeded", name)
		}
	}
	u := Unavailable{Name: "desktop", Cause: errors.New("x")}
	if err := u.Prompt(ctx, "s", "hi"); err == nil || !strings.Contains(err.Error(), "nothing runs on this device") {
		t.Fatalf("unavailable error: %v", err)
	}

	me.SetOnline(false)
	off := NewClient(Dialer(phone.Client("raygent"), me.ID, desktop.ID), "desktop")
	if _, err := off.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient}); err == nil {
		t.Fatal("start on an offline desktop succeeded")
	}
	me.SetOnline(true)
	if after, _ := host.Sessions(ctx); len(after) != len(before) {
		t.Fatalf("a failed dispatch started a session: %d -> %d", len(before), len(after))
	}
}

// modeless is a host from before modes: it drops the mode and runs a full Coder session.
type modeless struct{ core.Core }

func (m modeless) Start(ctx context.Context, s core.NewSession) (core.SessionInfo, error) {
	s.Mode = ""
	return m.Core.Start(ctx, s)
}

func TestChatIsNotWidenedByAnOldDesktop(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("me")
	phone := me.AddDevice("phone", false)
	host := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		ServeConn(context.Background(), modeless{host}, conn, caller)
	})
	ctx := context.Background()
	before, _ := host.Sessions(ctx)
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "desktop")
	_, err := c.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient, Mode: core.ModeChat})
	if err == nil || !strings.Contains(err.Error(), "Chat") {
		t.Fatalf("chat on an old desktop: %v", err)
	}
	if after, _ := host.Sessions(ctx); len(after) != len(before) {
		t.Fatalf("the widened session was left on the desktop: %d -> %d", len(before), len(after))
	}
	// Coder still works, and a mode-aware desktop keeps Chat as Chat.
	if info, err := c.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient}); err != nil || info.Mode != core.ModeCoder {
		t.Fatalf("coder: %+v %v", info, err)
	}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		ServeConn(context.Background(), host, conn, caller)
	})
	if info, err := c.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient, Mode: core.ModeChat}); err != nil || info.Mode != core.ModeChat {
		t.Fatalf("chat: %+v %v", info, err)
	}
}
