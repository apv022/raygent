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
