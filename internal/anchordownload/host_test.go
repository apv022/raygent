package anchordownload

import (
	"context"
	"os"
	"testing"
)

func TestHostDownloadGate(t *testing.T) {
	ctx := context.Background()
	workspace, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer workspace.Close()
	receipts, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer receipts.Close()
	jobs := NewManager(ctx, "anchor", workspace, receipts)
	calls := make(chan string, 1)
	jobs.fetch = func(_ context.Context, _ *os.Root, _, name string) (int64, error) { calls <- name; return 10, nil }
	phone := Origin{Owner: "me", Device: "phone"}
	admin := Origin{Owner: "me", Device: "anchor"}
	req := Request{ID: "id", Runner: "anchor", URL: "https://example.com/file?token=test", Name: "file"}
	if _, e := NewHost("anchor", "me", jobs, nil).Preview(ctx, phone, req); e == nil {
		t.Fatal("enabled without scope")
	}
	revision := "first"
	host := NewHost("anchor", "me", jobs, func(_ context.Context, o Origin, s string) string {
		if o == phone && s == "anchor" {
			return revision
		}
		return ""
	})
	if p, e := host.Preview(ctx, phone, req); e != nil || p.SourceHost != "example.com" || p.Filename != "file" {
		t.Fatal(p, e)
	}
	other := req
	other.URL += "2"
	before, _ := host.Preview(ctx, phone, req)
	after, e := host.Preview(ctx, phone, other)
	if e != nil || len(before.RequestDigest) != 64 || before.RequestDigest == after.RequestDigest {
		t.Fatal("same host, different URL must have distinct previews")
	}
	if _, e := host.Start(ctx, phone, req); e == nil {
		t.Fatal("pairing implied approval")
	}
	if e := host.Approve(ctx, phone, phone, req); e == nil {
		t.Fatal("phone approved itself")
	}
	if e := host.Approve(ctx, admin, phone, req); e != nil {
		t.Fatal(e)
	}
	revision = ""
	if _, e := host.Start(ctx, phone, req); e == nil {
		t.Fatal("revoked capability admitted")
	}
	revision = "second"
	if _, e := host.Start(ctx, phone, req); e == nil {
		t.Fatal("old approval survived regrant")
	}
	if e := host.Approve(ctx, admin, phone, req); e != nil {
		t.Fatal(e)
	}
	altered := req
	altered.Name = "changed"
	if _, e := host.Start(ctx, phone, altered); e == nil {
		t.Fatal("altered effect admitted")
	}
	if _, e := host.Start(ctx, phone, req); e != nil {
		t.Fatal(e)
	}
	if got := <-calls; got != "file" {
		t.Fatal(got)
	}
	revision = ""
	if _, ok := host.Status(ctx, phone, req.ID); ok {
		t.Fatal("status disclosed after scope revocation")
	}
	revision = "second"
	if _, ok := host.Status(ctx, Origin{Owner: "not_me", Device: "phone"}, req.ID); ok {
		t.Fatal("status crossed owner boundary")
	}
}
