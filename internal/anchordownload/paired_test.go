package anchordownload

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"testing"

	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPairedDeviceCannotStartUnreviewedDownload(t *testing.T) {
	ctx := t.Context()
	owner := memsol.New().AddPerson("owner")
	phone := owner.AddDevice("phone", false)
	anchor := owner.Devices[0]
	workspace, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer workspace.Close()
	receipts, e := os.OpenRoot(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer receipts.Close()
	jobs := NewManager(ctx, anchor.ID, workspace, receipts)
	started := make(chan struct{})
	stopped := make(chan struct{})
	jobs.fetch = func(ctx context.Context, _ *os.Root, _, _ string) (int64, error) {
		close(started)
		<-ctx.Done()
		close(stopped)
		return 0, ctx.Err()
	}
	h := NewHost(anchor.ID, owner.ID, jobs, func(_ context.Context, o Origin, target string) string {
		if o.Device == phone.ID && o.Owner == owner.ID && target == anchor.ID {
			return "fixture-scope-1"
		}
		return ""
	})
	type input struct {
		Op      string
		Request Request
	}
	type output struct {
		Preview Preview
		Status  Status
		OK      bool
	}
	owner.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) {
		defer conn.Close()
		var in input
		if json.NewDecoder(io.LimitReader(conn, 8192)).Decode(&in) != nil {
			return
		}
		origin, ok := SolOrigin(c)
		var out output
		if ok {
			var err error
			switch in.Op {
			case "preview":
				out.Preview, err = h.Preview(ctx, origin, in.Request)
				out.OK = err == nil
			case "start":
				out.Status, err = h.Start(ctx, origin, in.Request)
				out.OK = err == nil
			case "status":
				out.Status, out.OK = h.Status(ctx, origin, in.Request.ID)
			case "cancel":
				out.OK = h.Cancel(origin, in.Request.ID)
			}
		}
		_ = json.NewEncoder(conn).Encode(out)
	})
	dial := remote.Dialer(phone.Client("raygent"), owner.ID, anchor.ID)
	send := func(op string, r Request) output {
		c, e := dial(ctx)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		if e = json.NewEncoder(c).Encode(input{op, r}); e != nil {
			t.Fatal(e)
		}
		var res output
		if e = json.NewDecoder(c).Decode(&res); e != nil {
			t.Fatal(e)
		}
		return res
	}
	r := Request{ID: "id", Runner: anchor.ID, URL: "https://example.com/fixture", Name: "download"}
	if p := send("preview", r); !p.OK || p.Preview.Runner != anchor.ID {
		t.Fatal(p)
	}
	if send("start", r).OK || send("status", r).OK || send("cancel", r).OK {
		t.Fatal("unreviewed operation admitted")
	}
	if e := h.Approve(ctx, Origin{Owner: owner.ID, Device: anchor.ID}, Origin{Owner: owner.ID, Device: phone.ID}, r); e != nil {
		t.Fatal(e)
	}
	altered := r
	altered.Name = "not-approved"
	if send("start", altered).OK {
		t.Fatal("unreviewed target admitted")
	}
	// The controlled fetch never touches any network.
	if res := send("start", r); !res.OK || res.Status.Runner != anchor.ID {
		t.Fatal(res)
	}
	<-started
	if res := send("status", r); !res.OK || res.Status.Runner != anchor.ID || res.Status.State != "running" {
		t.Fatal(res)
	}
	if res := send("start", r); !res.OK {
		t.Fatal("retry did not return receipt", res)
	}
	if !send("cancel", r).OK {
		t.Fatal("authenticated cancellation refused")
	}
	<-stopped
}
