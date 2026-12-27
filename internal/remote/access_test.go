package remote

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type accessHost struct {
	*fakecore.Core
	id    core.SessionID
	at    core.Location
	mode  core.AccessMode
	start core.NewSession
}

func (h *accessHost) Access(_ context.Context, id core.SessionID) (core.AccessState, error) {
	h.id = id
	return core.AccessState{Session: id, Revision: "fixture", Node: "homelab", Location: h.at, Mode: h.mode, Root: "/home/apv"}, nil
}
func (h *accessHost) SetAccess(ctx context.Context, id core.SessionID, c core.AccessChange) (core.AccessState, error) {
	if c.Revision != "fixture" {
		return core.AccessState{}, errors.New("changed meanwhile")
	}
	if c.Access != "" {
		if _, err := core.ParseAccess(string(c.Access)); err != nil {
			return core.AccessState{}, err
		}
		h.mode = c.Access
	}
	if c.Location != "" {
		h.at = c.Location
	}
	return h.Access(ctx, id)
}
func (h *accessHost) Start(ctx context.Context, n core.NewSession) (core.SessionInfo, error) {
	h.start = n
	return h.Core.Start(ctx, n)
}

// The owner's paired device reads and sets location and level on the runner; an unreachable
// runner is an error naming it, never this device's own choice.
func TestRemoteAccess(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("me")
	phone := me.AddDevice("phone", false)
	host := &accessHost{Core: fakecore.New("homelab", fakecore.Options{}), at: core.InPodman, mode: core.AccessAsk}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(context.Background(), host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "homelab")
	ctx := context.Background()
	st, err := c.Access(ctx, "")
	if err != nil || st.Mode != core.AccessAsk || st.Location != core.InPodman || st.Root != "/home/apv" || host.id != "" {
		t.Fatal(st, err)
	}
	if st, err = c.SetAccess(ctx, "chat-1", core.AccessChange{Location: core.OnHost, Access: core.AccessFull}); err != nil ||
		st.Session != "chat-1" || st.Mode != core.AccessFull || host.at != core.OnHost {
		t.Fatal(st, err)
	}
	if _, err = c.SetAccess(ctx, "chat-1", core.AccessChange{Access: "root"}); err == nil || host.mode != core.AccessFull {
		t.Fatal("bad level accepted")
	}
	// Work starts there with what was shown here.
	in, err := c.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat, Location: core.OnHost, Access: core.AccessFull})
	if err != nil || in.Location != core.OnHost || in.Access != core.AccessFull || host.start.Location != core.OnHost {
		t.Fatal(in, err)
	}
	// A client that names no place says so, and gets the runner's own choice only when it knows it.
	if _, err := c.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat, Origin: core.OriginClient}); err != nil || host.start.Unplaced || host.start.Location != host.at {
		t.Fatalf("%+v %v", host.start, err)
	}
	if err := c.call(ctx, request{M: "start", New: &core.NewSession{Prompt: "hi", Mode: core.ModeChat, Origin: core.OriginClient}}, &in); err != nil || !host.start.Unplaced {
		t.Fatalf("an older client passed for a new one: %+v %v", host.start, err)
	}
	// An app of v0.3.33 can show nothing wrong and change nothing.
	if err := c.call(ctx, request{M: "chat-access-set-v2"}, nil); err == nil || !strings.Contains(err.Error(), "update Raygent") || host.mode != core.AccessFull {
		t.Fatal(err)
	}
	// A host without access levels says so.
	old := fakecore.New("old", fakecore.Options{})
	other := n.AddPerson("other")
	other.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(context.Background(), old, conn, caller) })
	oc := NewClient(Dialer(other.AddDevice("p", false).Client("raygent"), other.ID, other.Devices[0].ID), "old")
	if _, err := oc.Access(ctx, ""); err == nil || !strings.Contains(err.Error(), "update Raygent") {
		t.Fatal(err)
	}
	// It has containers alone, so work meant for one goes on there.
	if _, err := oc.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat, Origin: core.OriginClient, Location: core.InPodman}); err != nil {
		t.Fatal(err)
	}
	u := Unavailable{Name: "homelab", Cause: errors.New("offline")}
	if _, err := u.Access(ctx, ""); err == nil || !strings.Contains(err.Error(), "homelab") {
		t.Fatal(err)
	}
	if _, err := u.SetAccess(ctx, "", core.AccessChange{Access: core.AccessFull}); err == nil {
		t.Fatal("set on an unreachable runner")
	}
}
