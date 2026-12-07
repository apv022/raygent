package remote

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPhoneUsesTheDesktopsAgent(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("me")
	desktop := me.Devices[0]
	phone := me.AddDevice("phone", false)
	host := fakecore.New("desktop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		if path != Path {
			conn.Close()
			return
		}
		ServeConn(context.Background(), host, conn, caller)
	})
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, desktop.ID), "desktop")
	ctx := context.Background()

	info, err := c.Start(ctx, core.NewSession{Prompt: "run the tests", Origin: core.OriginClient})
	if err != nil || info.ID == "" || info.Owner != "desktop" {
		t.Fatalf("start: %+v %v", info, err)
	}
	list, err := c.Sessions(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("sessions: %v %v", list, err)
	}
	ectx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ch, err := c.Events(ectx, info.ID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sawUser, sawConfirm bool
	for e := range ch {
		sawUser = sawUser || e.Type == core.EvUser
		if e.Type == core.EvConfirm {
			sawConfirm = true
			// Answer the desktop's confirmation from the phone.
			if err := c.Confirm(ctx, info.ID, e.Confirm.ID, core.AnswerOnce); err != nil {
				t.Fatal(err)
			}
		}
		if e.Type == core.EvDone {
			break
		}
	}
	if !sawUser || !sawConfirm {
		t.Fatalf("events: user %v confirm %v", sawUser, sawConfirm)
	}
	if err := c.Rename(ctx, info.ID, "Tests"); err != nil {
		t.Fatal(err)
	}
	if s, _ := c.Session(ctx, info.ID); s.Title != "Tests" {
		t.Fatalf("rename: %+v", s)
	}
}

func TestOnlyOwnDevices(t *testing.T) {
	n := memsol.New()
	me, bob := n.AddPerson("me"), n.AddPerson("bob")
	n.Pair(me, bob)
	host := fakecore.New("desktop", fakecore.Options{})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		ServeConn(context.Background(), host, conn, caller)
	})
	c := NewClient(Dialer(bob.Client("raygent"), me.ID, ""), "desktop")
	if _, err := c.Sessions(context.Background()); err == nil {
		t.Fatal("a contact used my agent")
	}
}
