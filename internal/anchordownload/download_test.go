package anchordownload

import (
	"context"
	"net/netip"
	"os"
	"strings"
	"testing"
)

func TestPublicPolicy(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.0.0.1", "169.254.169.254", "100.64.0.1", "::1", "::ffff:127.0.0.1", "fc00::1", "64:ff9b::7f00:1", "2002:7f00:1::1"} {
		if public(netip.MustParseAddr(s)) {
			t.Errorf("%s was allowed", s)
		}
	}
	for _, s := range []string{"1.1.1.1", "2606:4700:4700::1111"} {
		if !public(netip.MustParseAddr(s)) {
			t.Errorf("%s was denied", s)
		}
	}
}

func TestAtomicWorkspaceCommit(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ctx := context.Background()
	if n, err := save(ctx, root, "file.txt", strings.NewReader("safe")); n != 4 || err != nil {
		t.Fatal(n, err)
	}
	for _, name := range []string{"file.txt", "../escaped", ".git", "path/nested"} {
		if _, err := save(ctx, root, name, strings.NewReader("unexpected")); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := save(canceled, root, "cancel.txt", strings.NewReader("unexpected")); err == nil {
		t.Fatal("canceled download succeeded")
	}
	if data, err := root.ReadFile("file.txt"); string(data) != "safe" || err != nil {
		t.Fatal(string(data), err)
	}
	if list, err := os.ReadDir(root.Name()); len(list) != 1 || err != nil {
		t.Fatal(list, err)
	}
}

func TestPrivateTargetAndBadTransport(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, target := range []string{"file:///etc/hosts", "http://example.com", "https://127.0.0.1", "https://[::1]", "https://example.com:8443/", "https://user:pass@example.com/"} {
		if _, err := Fetch(context.Background(), root, target, "result"); err == nil {
			t.Fatalf("accepted %s", target)
		}
	}
}

func TestJobConsentAndCancel(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	receipts, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer receipts.Close()
	m := NewManager(context.Background(), "anchor", root, receipts)
	arrived := make(chan struct{})
	exited := make(chan struct{})
	m.fetch = func(ctx context.Context, _ *os.Root, _, _ string) (int64, error) {
		close(arrived)
		<-ctx.Done()
		close(exited)
		return 0, ctx.Err()
	}
	req := Request{ID: "123", Runner: "anchor", URL: "https://example.com/data", Name: "result"}
	if _, err := m.Start("phone", req, nil); err == nil {
		t.Fatal("allowed without consent")
	}
	if _, err := m.Start("phone", req, func(o string, r Request) bool { return o == "phone" && r == req }); err != nil {
		t.Fatal(err)
	}
	<-arrived
	if _, err := m.Start("phone", req, nil); err != nil {
		t.Fatal("exact retry:", err)
	}
	changed := req
	changed.Name = "different"
	if _, err := m.Start("phone", changed, nil); err == nil {
		t.Fatal("changed retry accepted")
	}
	if _, ok := m.Lookup("other", req.ID); ok || m.Cancel("other", req.ID) {
		t.Fatal("unauthorized access")
	}
	if !m.Cancel("phone", req.ID) {
		t.Fatal("cancel refused")
	}
	<-exited
	restarted := NewManager(context.Background(), "anchor", root, receipts)
	got, err := restarted.Start("phone", req, func(string, Request) bool { t.Fatal("replayed consent after restart"); return false })
	if err != nil || got.State != "outcome_unknown" {
		t.Fatal(got, err)
	}
	if _, err := restarted.Start("phone", changed, nil); err == nil {
		t.Fatal("changed replay accepted after restart")
	}
}
