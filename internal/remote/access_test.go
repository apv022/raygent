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
	mode string
}

func (h *accessHost) ChatAccess(context.Context) (core.AccessState, error) {
	return core.AccessState{Revision: "fixture", Node: "homelab", Mode: core.AccessMode(h.mode), Root: "/srv/SolDrive"}, nil
}
func (h *accessHost) SetChatAccess(ctx context.Context, m string) (core.AccessState, error) {
	if _, err := core.ParseAccess(m); err != nil {
		return core.AccessState{}, err
	}
	h.mode = m
	return h.ChatAccess(ctx)
}

// The owner's paired device reads and sets the runner's level; a Sol agent can't; an
// unreachable runner is an error naming it, never this device's level.
func TestRemoteChatAccess(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("me")
	phone := me.AddDevice("phone", false)
	host := &accessHost{Core: fakecore.New("homelab", fakecore.Options{}), mode: "changes"}
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(context.Background(), host, conn, caller) })
	c := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "homelab")
	ctx := context.Background()
	st, err := c.ChatAccess(ctx)
	if err != nil || st.Mode != "changes" || st.Root != "/srv/SolDrive" {
		t.Fatal(st, err)
	}
	if st, err = c.SetChatAccess(ctx, "full"); err != nil || st.Mode != "full" || host.mode != "full" {
		t.Fatal(st, err)
	}
	if _, err = c.SetChatAccess(ctx, "root"); err == nil || host.mode != "full" {
		t.Fatal("bad level accepted")
	}
	// A host without access levels says so.
	old := fakecore.New("old", fakecore.Options{})
	other := n.AddPerson("other")
	other.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { ServeConn(context.Background(), old, conn, caller) })
	oc := NewClient(Dialer(other.AddDevice("p", false).Client("raygent"), other.ID, other.Devices[0].ID), "old")
	if _, err := oc.ChatAccess(ctx); err == nil || !strings.Contains(err.Error(), "update Raygent") {
		t.Fatal(err)
	}
	u := Unavailable{Name: "homelab", Cause: errors.New("offline")}
	if _, err := u.ChatAccess(ctx); err == nil || !strings.Contains(err.Error(), "homelab") {
		t.Fatal(err)
	}
	if _, err := u.SetChatAccess(ctx, "full"); err == nil {
		t.Fatal("set on an unreachable runner")
	}
}
