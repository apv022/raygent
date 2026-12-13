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

// plainCore hides fakecore's Workspaces, like a desktop on an older Raygent.
type plainCore struct{ core.Core }

func hostClient(t *testing.T, host core.Core) *Client {
	t.Helper()
	n := memsol.New()
	me := n.AddPerson("me")
	desktop := me.Devices[0]
	phone := me.AddDevice("phone", false)
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		ServeConn(context.Background(), host, conn, caller)
	})
	return NewClient(Dialer(phone.Client("raygent"), me.ID, desktop.ID), "desktop")
}

func TestWorkspaceComesFromTheDesktop(t *testing.T) {
	host := fakecore.New("desktop", fakecore.Options{})
	c := hostClient(t, host)
	ctx := context.Background()
	info, err := c.Start(ctx, core.NewSession{Prompt: "fix the cache", Mode: core.ModeCoder})
	if err != nil {
		t.Fatal(err)
	}
	st, err := c.Workspace(ctx, info.ID)
	if err != nil || st.Branch != "main" || len(st.Files) == 0 || st.Files[0].Origin == "" {
		t.Fatalf("workspace: %+v %v", st, err)
	}
	d, err := c.WorkspaceDiff(ctx, info.ID, "store/cache.go")
	if err != nil || d.Added == 0 || !strings.Contains(d.Text, "@@") {
		t.Fatalf("diff: %+v %v", d, err)
	}
	if _, err := c.WorkspaceDiff(ctx, info.ID, "../../etc/passwd"); err == nil {
		t.Fatal("read a file that isn't a change")
	}
	chat, _ := c.Start(ctx, core.NewSession{Prompt: "hi", Mode: core.ModeChat})
	if _, err := c.Workspace(ctx, chat.ID); err == nil {
		t.Fatal("a chat session has no working folder")
	}
}

func TestOlderDesktopSaysWorkspaceIsUnavailable(t *testing.T) {
	c := hostClient(t, plainCore{fakecore.New("desktop", fakecore.Options{})})
	_, err := c.Workspace(context.Background(), "")
	if !errors.Is(err, errNoWorkspaces) {
		t.Fatalf("old host: %v", err)
	}
	var u core.Workspaces = Unavailable{Name: "desktop", Cause: errors.New("offline")}
	if _, err := u.WorkspaceDiff(context.Background(), "x", "a"); err == nil ||
		!strings.Contains(err.Error(), "nothing runs on this device") {
		t.Fatalf("unavailable: %v", err)
	}
}
