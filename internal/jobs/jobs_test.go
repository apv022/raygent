package jobs

import (
	"strings"
	"testing"
	"time"
)

type fake struct {
	n    int
	busy bool
	done chan string
}

func (f *fake) Inspect(id, p string) (Target, error) {
	return Target{Owner: "a", Device: "b", Session: id}, nil
}
func (f *fake) Start(t Target, p, data, zone string) (Run, error) {
	if f.busy {
		return Run{}, ErrBusy
	}
	f.n++
	f.done = make(chan string, 1)
	return Run{Done: f.done, Cancel: func() {
		select {
		case f.done <- "cancelled":
		default:
		}
	}}, nil
}
func TestDurable(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	f := &fake{}
	m, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("two dispatchers")
	}
	change := func(q Request) View {
		t.Helper()
		v, e := m.Change(q, "a", "b", f, now)
		if e != nil {
			t.Fatal(e)
		}
		return v
	}
	j := change(Request{Op: "create", Kind: "pass", Session: "s", Prompt: "review", Zone: "UTC", Limit: 1}).Jobs[0]
	q := Request{Op: "emit", ID: j.ID, Event: &Event{ID: "demo", Kind: "pass", Data: map[string]string{"errors": "1"}}}
	reject := func(q Request) {
		t.Helper()
		if _, err := m.Change(q, "a", "b", f, now); err == nil {
			t.Fatal("accepted invalid event")
		}
	}
	reject(q)
	reject(Request{Op: "enable", SessionTools: true, ID: j.ID})
	change(Request{Op: "enable", SessionTools: true, ID: j.ID, Revision: j.Revision})
	for _, bad := range []*Event{{ID: "x", Kind: "other"}, {ID: "x", Kind: "pass", Data: map[string]string{"k": "secret"}}, {ID: strings.Repeat("x", 129), Kind: "pass"}} {
		b := q
		b.Event = bad
		reject(b)
	}
	if _, err := m.Change(q, "a", "elsewhere", f, now); err == nil {
		t.Fatal("wrong runner")
	}
	if change(q).Status != "accepted" || change(q).Status != "duplicate" {
		t.Fatal("lost receipt")
	}
	restart := func() {
		m.Close()
		m, e = Open(dir)
		if e != nil {
			t.Fatal(e)
		}
	}
	restart()
	f.busy = true
	m.Tick(now.Add(time.Minute), f)
	if f.n != 0 {
		t.Fatal("overlap")
	}
	f.busy = false
	m.Tick(now.Add(2*time.Minute), f)
	restart()
	defer m.Close()
	m.Tick(now.Add(time.Hour), f)
	if f.n != 1 || change(q).Status != "duplicate" {
		t.Fatal("ambiguous run replayed")
	}
	if j := change(Request{Op: "list"}).Jobs[0]; !j.Enabled || j.Runs[0].Status != runInterrupted {
		t.Fatal("a restart in the middle of a run disabled the schedule", j)
	}
}
func TestClock(t *testing.T) {
	now := time.Date(2026, 3, 7, 12, 0, 0, 0, time.UTC)
	m, e := Open(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	f := &fake{}
	r := record{Job: Job{Zone: "America/Vancouver", When: "0 7 * * *"}}
	n, e := r.next(now)
	if e != nil || n.UTC().Hour() != 15 {
		t.Fatal(n, e)
	}
	if next, _ := r.next(n); next.UTC().Hour() != 14 {
		t.Fatal(next)
	}
	for _, s := range []string{"5s", "TZ=UTC 0 0 * *", "* * *", "60 * * * *"} {
		r.When = s
		if _, e := r.next(now); e == nil {
			t.Fatal(s)
		}
	}
	q := Request{Op: "create", Session: "s", Prompt: "report", Zone: "UTC", When: "1h", Limit: 1}
	v, e := m.Change(q, "a", "b", f, now)
	if e != nil {
		t.Fatal(e)
	}
	j := v.Jobs[0]
	if _, e = m.Change(Request{Op: "enable", SessionTools: true, ID: j.ID, Revision: j.Revision}, "a", "b", f, now); e != nil {
		t.Fatal(e)
	}
	m.Tick(now.Add(3*time.Hour+time.Minute), f)
	if f.n != 1 {
		t.Fatal("no catch-up")
	}
	if _, e = m.Change(Request{Op: "cancel", ID: j.ID}, "a", "b", f, now); e != nil {
		t.Fatal(e)
	}
	m.Tick(now.Add(4*time.Hour), f)
	if f.n != 1 {
		t.Fatal("budget bypass")
	}
}

func TestUpgradeNeedsSessionConsent(t *testing.T) {
	dir := t.TempDir()
	m, e := Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	f := &fake{}
	now := time.Now()
	v, e := m.Change(Request{Op: "create", Kind: "pass", Session: "s", Prompt: "review", Zone: "UTC", Limit: 1}, "a", "b", f, now)
	if e != nil {
		t.Fatal(e)
	}
	j := v.Jobs[0]
	m.records[0].Enabled = true
	m.records[0].Pending = &ticket{At: now}
	if e = m.save(); e != nil {
		t.Fatal(e)
	}
	m.Close()
	m, e = Open(dir)
	if e != nil {
		t.Fatal(e)
	}
	defer m.Close()
	r := m.records[0]
	if r.Enabled || r.Pending != nil || r.Revision == j.Revision {
		t.Fatal("legacy schedule still enabled")
	}
	if _, e = m.Change(Request{Op: "enable", ID: r.ID, Revision: r.Revision}, "a", "b", f, now); e == nil {
		t.Fatal("legacy consent accepted")
	}
}
