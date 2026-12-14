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

// The phone's History must tell three cases apart: Sol refused the dial (no dial scope), the
// laptop is unreachable, and the laptop has no chats yet.
func TestHistoryDeniedUnavailableEmpty(t *testing.T) {
	ctx := context.Background()
	denied := NewClient(func(context.Context) (net.Conn, error) {
		return nil, &sol.Error{Code: "forbidden", Message: "the app's manifest lacks the dial scope"} // what Sol answers
	}, "laptop")
	_, err := denied.Sessions(ctx)
	if Kind(err) != KindDenied || !strings.Contains(err.Error(), "Reconnect Raygent to Sol") || !strings.Contains(err.Error(), "laptop") {
		t.Fatalf("denied: kind %q, %v", Kind(err), err)
	}

	n := memsol.New()
	me := n.AddPerson("me")
	laptop := me.Devices[0]
	phone := me.AddDevice("phone", false)
	host := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })

	empty := NewClient(Dialer(phone.Client("raygent"), me.ID, laptop.ID), "laptop")
	list, err := empty.Sessions(ctx)
	if err != nil || len(list) != 0 || Kind(err) != "" {
		t.Fatalf("empty history: %v %v", list, err)
	}

	me.SetOnline(false)
	_, err = empty.Sessions(ctx)
	if Kind(err) != KindUnavailable || !strings.Contains(err.Error(), "not reachable") {
		t.Fatalf("offline: kind %q, %v", Kind(err), err)
	}
	if _, err := empty.Start(ctx, core.NewSession{Prompt: "hi", Origin: core.OriginClient}); Kind(err) != KindUnavailable {
		t.Fatalf("offline start: %v", err)
	}
	me.SetOnline(true)

	// A setup that failed on the permission is a permission problem too.
	u := Unavailable{Name: "laptop", Cause: &sol.Error{Code: "forbidden", Message: "the app's manifest lacks the dial scope"}}
	if _, err := u.Sessions(ctx); Kind(err) != KindDenied || !strings.Contains(err.Error(), "Run tasks on") {
		t.Fatalf("unavailable, denied: %v", err)
	}
	if _, err := (Unavailable{Name: "laptop", Cause: errors.New("sol is not running")}).Sessions(ctx); Kind(err) != KindUnavailable {
		t.Fatalf("unavailable: %v", err)
	}
	if Kind(errors.New("no such session")) != "" {
		t.Fatal("an ordinary error is not a host error")
	}
}

// "app does not accept streams" is what the laptop's Sol answers when it has no Raygent app. The
// phone must say that, not that streams are unsupported, and still run nothing locally.
func TestNoRaygentAppOnHostIsExplained(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct{ msg, want string }{
		{"app does not accept streams", "not installed on laptop"},
		{"app raygent is not running", "installed on laptop but not running"},
		{"person is unreachable", "not reachable"},
	} {
		c := NewClient(func(context.Context) (net.Conn, error) { return nil, &sol.Error{Code: "not_found", Message: tc.msg} }, "laptop")
		_, err := c.Sessions(ctx)
		if Kind(err) != KindUnavailable || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "instead") {
			t.Fatalf("%s: kind %q, %v", tc.msg, Kind(err), err)
		}
		if strings.Contains(err.Error(), "stream") {
			t.Fatalf("%s: leaks Sol's wording: %v", tc.msg, err)
		}
	}
}

func TestHelloAdvertisesWhatAClientNeeds(t *testing.T) {
	ctx := context.Background()
	n := memsol.New()
	me := n.AddPerson("me")
	phone := me.AddDevice("phone", false)
	host := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "laptop")
	in, err := c.Hello(ctx)
	if err != nil || in.Node != "laptop" || in.Proto != ProtoVersion || State(in, err) != StateReady {
		t.Fatalf("hello: %+v %v", in, err)
	}
	if State(Info{Caps: []string{"chat"}}, nil) != StateOld {
		t.Fatal("a host without events can't serve a phone")
	}
}

// A phone changes a conversation's tools on the host it runs on, not on itself.
func TestClientSetsGrantsOnTheHost(t *testing.T) {
	ctx := context.Background()
	n := memsol.New()
	me := n.AddPerson("me")
	phone := me.AddDevice("phone", false)
	host := fakecore.New("laptop", fakecore.Options{Delay: time.Millisecond})
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(ctx, host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "laptop")
	info, err := c.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat, Origin: core.OriginClient})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Wait(ctx, info.ID); err != nil {
		t.Fatal(err)
	}
	got, err := c.SetGrants(ctx, info.ID, []string{"web_read"})
	if err != nil || len(got.Grants) != 1 || got.Grants[0] != "web_read" {
		t.Fatalf("grants: %+v %v", got, err)
	}
	if s, _ := host.Session(ctx, info.ID); len(s.Grants) != 1 {
		t.Fatalf("the host did not change: %+v", s)
	}
}
