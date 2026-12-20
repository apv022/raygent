package remote

import (
	"context"
	"errors"
	"github.com/apv022/raygent/internal/coding"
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
	available := false
	for _, g := range c.GrantStatus(ctx) {
		if g.Name == "calendar" && g.Available {
			available = true
		}
	}
	if !available {
		t.Fatal("phone cannot see host calendar")
	}
	granted, err := c.SetGrants(ctx, info.ID, []string{"calendar"})
	if err != nil || len(granted.Grants) != 1 || granted.Grants[0] != "calendar" {
		t.Fatal("host grant failed", err)
	}
	revoked, err := c.SetGrants(ctx, info.ID, []string{})
	if err != nil || len(revoked.Grants) != 0 {
		t.Fatal("host revoke failed", err)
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

type codingHost struct {
	core.Core
	*coding.Manager
}

func TestRemoteCodingReconnect(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("owner")
	d := me.Devices[0]
	phone := me.AddDevice("phone", false)
	host := codingHost{fakecore.New("desktop", fakecore.Options{}), coding.Open(t.TempDir(), func(ctx context.Context, j coding.Job, p string, emit func(string, string, string)) error {
		emit("native-123", "ready", "")
		<-ctx.Done()
		return ctx.Err()
	})}
	defer host.Manager.Close()
	me.OnDial("raygent", func(c net.Conn, who sol.Caller, path string) { ServeConn(context.Background(), host, c, who) })
	open := func() *Client { return NewClient(Dialer(phone.Client("raygent"), me.ID, d.ID), "desktop") }
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	q := coding.Request{Op: "start", Runner: "claude", Token: "fixture-1", Prompt: "synthetic", Project: "example"}
	v, err := open().Coding(ctx, q)
	if err != nil || v.Detail == nil {
		t.Fatal(v, err)
	}
	offline := NewClient(func(context.Context) (net.Conn, error) { return nil, errors.New("offline") }, "offline")
	if _, err := offline.Coding(ctx, q); err == nil {
		t.Fatal("offline fallback")
	}
	v, err = open().Coding(ctx, q)
	if err != nil || len(v.Jobs) != 1 {
		t.Fatal(v, err)
	}
	v, err = open().Coding(ctx, coding.Request{Op: "stop", ID: q.Token})
	if err != nil {
		t.Fatal(err)
	}
	for v.Detail.State != "stopped" {
		v, err = open().Coding(ctx, coding.Request{Op: "watch", ID: q.Token, After: v.Version})
		if err != nil {
			t.Fatal(err)
		}
	}
}

type promptProbe struct {
	*fakecore.Core
	received chan string
}

func (p promptProbe) Prompt(ctx context.Context, id core.SessionID, text string) error {
	p.received <- core.RequestID(ctx)
	return nil
}

func TestFollowUpIDAcrossPairedTransport(t *testing.T) {
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	phone := me.AddDevice("phone", false)
	host := promptProbe{fakecore.New("host", fakecore.Options{}), make(chan string, 1)}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "host")
	key := "abcdef0123456789abcdef0123456789"
	if err := c.Prompt(core.WithRequestID(ctx, key), "session", "next"); err != nil {
		t.Fatal(err)
	}
	if got := <-host.received; got != key {
		t.Fatalf("missing receipt ID: %q", got)
	}
}

type chatHost struct{ core.Core }

func (chatHost) ChatControl(_ context.Context, id core.SessionID, op, name string) (core.ChatResult, error) {
	return core.ChatResult{Current: name, Notice: string(id) + "/" + op}, nil
}

func TestChatControlsTransport(t *testing.T) {
	for _, caller := range []sol.Caller{{Self: true}, {Self: false}} {
		c := NewClient(func(ctx context.Context) (net.Conn, error) {
			front, back := net.Pipe()
			go ServeConn(ctx, chatHost{}, back, caller)
			return front, nil
		}, "desk")
		for _, op := range []string{"model", "effort", "compress"} {
			out, err := c.ChatControl(t.Context(), "desk-chat", op, "small")
			if caller.Self {
				if err != nil || out.Current != "small" || out.Notice != "desk-chat/"+op {
					t.Fatal(out, err)
				}
			} else if err == nil {
				t.Fatal("peer admitted")
			}
		}
	}
}
