package jobs

import (
	"strings"
	"testing"
	"time"
)

// fake is an app with chats that never call a model.
type fake struct {
	n          int // agent runs started
	busy, gone bool
	err        error
	refuse     bool // the chat has seen every run ID
	done       chan Result
	starts     []Start
	messages   []Message
	probe      Probe
	probes     int
	end        EndState
	stamp      string
	cancelled  int
	at, level  string   // where the chat works now
	ran        []Target // what each start was told
}

func (f *fake) Inspect(id, p string) (Target, error) {
	return Target{Owner: "a", Device: "b", Session: id, Location: f.at, Access: f.level}, nil
}
func (f *fake) problem() error {
	switch {
	case f.gone:
		return ErrGone
	case f.busy:
		return ErrBusy
	}
	return f.err
}
func (f *fake) StartRun(t Target, st Start) (Run, error) {
	f.ran = append(f.ran, t)
	if e := f.problem(); e != nil {
		return Run{}, e
	}
	if f.refuse {
		f.refuse = false
		return Run{}, ErrDuplicate
	}
	f.n++
	f.starts = append(f.starts, st)
	done := make(chan Result, 1)
	f.done = done
	return Run{Done: done, Cancel: func() {
		f.cancelled++
		select {
		case done <- Result{Status: Cancelled}:
		default:
		}
	}}, nil
}
func (f *fake) Deliver(_ Target, m Message) error {
	if e := f.problem(); e != nil {
		return e
	}
	f.messages = append(f.messages, m)
	return nil
}
func (f *fake) Probe(Target, string) (<-chan Probe, error) {
	f.probes++
	c := make(chan Probe, 1)
	c <- f.probe
	return c, nil
}
func (f *fake) Ended(Target, string) (EndState, error)   { return f.end, nil }
func (f *fake) FileStamp(Target, string) (string, error) { return f.stamp, nil }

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
	// The run was cut off after it began. It gets one more attempt that knows about the first.
	m.Tick(now.Add(time.Hour), f)
	if f.n != 2 || !f.starts[1].Again || f.starts[1].Data != f.starts[0].Data || change(q).Status != "duplicate" {
		t.Fatal("cut off run", f.n, f.starts)
	}
	restart()
	m.Tick(now.Add(2*time.Hour), f)
	if f.n != 2 || len(f.messages) != 1 || !strings.Contains(f.messages[0].Text, "restarted") {
		t.Fatal("a second cut must be told, not tried again", f.n, f.messages)
	}
	if j := change(Request{Op: "list"}).Jobs[0]; !j.Enabled || j.Runs[0].Status != runInterrupted || j.Used != 1 {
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
