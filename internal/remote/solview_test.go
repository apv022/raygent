package remote

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/fakesol"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/raygent/internal/tools"
	"github.com/apv022/sol/sdk/go/sol"
)

// solHost is a runner with its own Sol.
type solHost struct {
	core.Core
	link *sollink.Link
	set  *tools.Set
}

func (h solHost) SolView(ctx context.Context) (sollink.Env, error)  { return LookAtSol(ctx, h.link) }
func (h solHost) GrantStatus(ctx context.Context) []tools.GrantInfo { return h.set.GrantStatus(ctx) }

// A paired device sees the runner's Sol and gets the runner's tools, never its own.
func TestPairedDeviceUsesTheRunnersSol(t *testing.T) {
	t.Setenv("RAYGENT_SOL_AGENT_KEY", "off")
	t.Setenv("RAYGENT_SOL", "/nonexistent/sol")
	link := sollink.FromAPI(fakesol.New().API("raygent"), "raygent")
	host := solHost{fakecore.New("homelab", fakecore.Options{}), link, tools.NewSet(tools.Config{Sol: link})}
	serve := func(h core.Core) *Client {
		return NewClient(func(ctx context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go ServeConn(context.Background(), h, b, sol.Caller{Self: true})
			return a, nil
		}, "homelab")
	}
	c, ctx := serve(host), context.Background()
	if got := strings.Join(tools.DefaultGrants(c.GrantStatus(ctx)), ","); !strings.Contains(got, "apps") || strings.Contains(got, "tasks") {
		t.Fatal(got)
	}
	v, err := c.SolView(ctx)
	if err != nil || v.Device.Name != "homelab" || !strings.Contains(v.Report(), "zeta") || v.MeID != "" {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := serve(fakecore.New("old", fakecore.Options{})).SolView(ctx); err == nil || !strings.Contains(err.Error(), "can't describe") {
		t.Fatal(err)
	}
}
