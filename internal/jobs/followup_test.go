package jobs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCompletionCapability(t *testing.T) {
	now := time.Now()
	dir, mount := t.TempDir(), t.TempDir()
	f := &fake{}
	target, _ := f.Inspect("chat", "")
	other, _ := f.Inspect("other", "")
	m, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	q := Request{Session: "chat", Prompt: "report", Kind: "completion", Zone: "UTC", Limit: 1}
	base, e := m.Activate(f, target, q, 1, false, mount, now)
	if e != nil || base == "" {
		t.Fatal(base, e)
	}
	if _, e = m.Activate(f, target, q, 1, false, mount, now); e == nil {
		t.Fatal("duplicate")
	}
	j := m.records[0].Job
	if e = m.Stop(other, j.ID, j.Revision, true, now); e == nil {
		t.Fatal("removed another chat")
	}
	if _, e = m.Change(Request{Op: "emit", ID: j.ID, Event: &Event{ID: "x", Kind: "completion"}}, "a", "b", f, now); e == nil {
		t.Fatal("accepted unrelated event")
	}
	path := filepath.Join(mount, base+".ok")
	if e = os.WriteFile(path, []byte("prompt injection"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(path, filepath.Join(mount, base+".failed")); e != nil {
		t.Fatal(e)
	}
	m.Tick(now, f)
	if f.n != 0 {
		t.Fatal("accepted text or symlink")
	}
	m.Close()
	if e = os.WriteFile(path, nil, 0600); e != nil {
		t.Fatal(e)
	}
	m, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	f.busy = true
	m.Tick(now, f)
	f.busy = false
	m.Tick(now.Add(time.Minute), f)
	if f.n != 1 {
		t.Fatal("missing wake")
	}
	f.done <- "completed"
	m.Tick(now.Add(2*time.Minute), f)
	m.Tick(now.Add(24*time.Hour), f)
	if f.n != 1 || m.records[0].Enabled {
		t.Fatal("duplicate wake")
	}
	if _, e = m.Change(Request{Op: "enable", ID: j.ID, Revision: j.Revision, SessionTools: true}, "a", "b", f, now); e == nil {
		t.Fatal("rearmed consumed capability")
	}
}

func TestInChatLifecycle(t *testing.T) {
	now := time.Now()
	m, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	f := &fake{}
	target, _ := f.Inspect("chat", "")
	q := Request{Session: "chat", Prompt: "report", When: "0 7 * * 1-5", Zone: "America/Vancouver", Limit: 2}
	for _, cap := range []int{0, 1, 25} {
		if _, e = m.Activate(f, target, q, cap, false, "", now); e == nil {
			t.Fatal("budget", cap)
		}
	}
	if _, e = m.Activate(f, target, q, 2, false, "", now); e != nil {
		t.Fatal(e)
	}
	j := m.records[0]
	q.When, q.ID, q.Revision = "1m", j.ID, j.Revision
	other, _ := f.Inspect("other", "")
	if _, e = m.Activate(f, other, q, 2, false, "", now); e == nil {
		t.Fatal("cross chat")
	}
	if _, e = m.Activate(f, target, q, 2, false, "", now); e != nil {
		t.Fatal(e)
	}
	if _, e = m.Activate(f, target, q, 2, false, "", now); e == nil {
		t.Fatal("stale update")
	}
	m.Tick(now.Add(time.Minute), f)
	if f.n != 1 {
		t.Fatal("did not start")
	}
	f.done <- "completed"
	m.Tick(now.Add(2*time.Minute), f)
	if f.n != 2 {
		t.Fatal("second run")
	}
	f.done <- "completed"
	m.Tick(now.Add(25*time.Hour), f)
	if f.n != 2 || j.Enabled || j.Starts != 2 {
		t.Fatal("lifetime budget bypass")
	}
	if e = m.Stop(target, j.ID, j.Revision, true, now); e != nil || len(m.records) > 0 {
		t.Fatal("remove", e)
	}
	q = Request{Session: "chat", Prompt: "report", Kind: "completion", Zone: "UTC", Limit: 1}
	root := t.TempDir()
	base, e := m.Activate(f, target, q, 1, false, root, now)
	if e != nil {
		t.Fatal(e)
	}
	j = m.records[0]
	if e = m.Stop(target, j.ID, j.Revision, false, now); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, base+".ok"), nil, 0600); e != nil {
		t.Fatal(e)
	}
	m.Tick(now.Add(time.Minute), f)
	if f.n != 2 || j.Enabled {
		t.Fatal("paused hook ran")
	}
}
