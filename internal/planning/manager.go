// Package planning runs one recurring, read-only planning check per Sol runner.
// No prompts, commands, destination addresses or arbitrary actions are stored.
package planning

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
	_ "time/tzdata"
)

type Request struct {
	Device     string    `json:"device"`
	Weekday    string    `json:"weekday,omitempty"`
	Occurrence time.Time `json:"occurrence"`
	Op         string    `json:"op"`
	Revision   string    `json:"revision"`
	At         string    `json:"at"`
	Zone       string    `json:"zone"`
	Notify     bool      `json:"notify"`
}
type Counts struct{ Due, Overdue, Events int }
type State struct {
	CanRetry                    bool `json:",omitempty"`
	Revision, At, Zone, Weekday string
	Retried                     bool
	Enabled, Notify             bool
	Next, Last                  time.Time
	Status, Notice              string
	Counts                      Counts
}
type record struct {
	State
	Owner, Device string
	WeeklyAt      string `json:",omitempty"`
}
type Check func(context.Context, string, string, time.Time, bool) (Counts, error)
type Notify func(context.Context, string, string, string) error

type Manager struct {
	mu     sync.Mutex
	dir    string
	lock   *os.File
	data   record
	check  Check
	notify Notify
	stop   context.CancelFunc
	active context.CancelFunc
	done   chan struct{}
}

var ErrUnavailable = errors.New("planning unavailable on this runner")
var ErrNotificationsOff = errors.New("runner notifications off")
var ErrChanged = errors.New("schedule changed or invalid; refresh and check the time and zone")

func revision() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Scan actual instants in local wall time. Skip nonexistent minutes and use
// only the first occurrence of a repeated minute, including on creation.
func next(after time.Time, at, zone, weekday string) (time.Time, error) {
	loc, e := time.LoadLocation(zone)
	if e != nil || zone == "" || zone == "Local" || len(zone) > 80 {
		return time.Time{}, ErrChanged
	}
	clock, e := time.Parse("15:04", at)
	if e != nil || clock.Format("15:04") != at {
		return time.Time{}, ErrChanged
	}
	y, m, d := after.In(loc).Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Add(-15 * time.Hour)
	seen := ""
	for i := 0; i < 17*24*60; i++ {
		t := start.Add(time.Duration(i) * time.Minute).In(loc)
		if t.Hour() != clock.Hour() || t.Minute() != clock.Minute() {
			continue
		}
		if weekday != "" && weekday != t.Weekday().String() {
			continue
		}
		day := t.Format(time.DateOnly)
		if day == seen {
			continue
		}
		seen = day
		if t.After(after) {
			return t.UTC(), nil
		}
	}
	return time.Time{}, ErrChanged
}

func Open(dir string, check Check, notify Notify) (*Manager, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, e := lockDir(dir)
	if e != nil {
		return nil, e
	}
	m := &Manager{dir: dir, lock: f, check: check, notify: notify, done: make(chan struct{})}
	if e = m.load(); e != nil {
		f.Close()
		return nil, e
	}
	return m, nil
}
func (m *Manager) load() error {
	b, e := os.ReadFile(filepath.Join(m.dir, "daily.json"))
	if os.IsNotExist(e) {
		m.data.Revision = revision()
		return nil
	}
	if e != nil || json.Unmarshal(b, &m.data) != nil || m.data.Revision == "" {
		return ErrUnavailable
	}
	if m.data.Weekday != "" {
		if m.data.At != "" {
			return ErrUnavailable
		}
		m.data.At, m.data.WeeklyAt = m.data.WeeklyAt, ""
	}
	r := m.data
	if r.Enabled {
		if _, e := next(time.Now(), r.At, r.Zone, r.Weekday); e != nil || r.Next.IsZero() || r.Owner == "" || r.Device == "" {
			return ErrUnavailable
		}
	}
	if r.Status == "running" {
		r.Status = "interrupted"
		return m.save(r)
	}
	if r.Notice == "sending" {
		r.Notice = "unconfirmed"
		return m.save(r)
	}
	return nil
}

// Sync the claim before reads and the delivery intent before a single post.
func (m *Manager) save(r record) error {
	// An older daily-only runner must fail closed on a weekly record.
	disk := r
	if disk.Weekday != "" {
		disk.WeeklyAt, disk.At = disk.At, ""
	}
	b, e := json.Marshal(disk)
	if e != nil {
		return e
	}
	f, e := os.CreateTemp(m.dir, ".daily-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(b); e == nil {
		e = f.Sync()
	}
	if ce := f.Close(); e == nil {
		e = ce
	}
	if e == nil {
		e = os.Rename(f.Name(), filepath.Join(m.dir, "daily.json"))
	}
	if e != nil {
		return e
	}
	m.data = r
	return m.lock.Sync()
}

func (r record) canRetry(now time.Time) bool {
	return r.Enabled && !r.Retried && r.Notice == "" && (r.Status == "failed" || r.Status == "interrupted") && inWindow(now, r.Last, r.Zone)
}

func (m *Manager) Change(owner, device string, q Request, now time.Time) (State, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.data
	if m.lock == nil || owner == "" || device == "" || r.Owner != "" && (r.Owner != owner || r.Device != device) {
		return State{}, ErrUnavailable
	}
	if q.Op == "status" {
		r.CanRetry = r.canRetry(now)
		return r.State, nil
	}
	if q.Revision != r.Revision {
		return State{}, ErrChanged
	}
	switch q.Op {
	case "create", "create-weekly":
		if r.Enabled || (q.Op == "create-weekly") != (q.Weekday != "") {
			return State{}, ErrChanged
		}
		due, e := next(now, q.At, q.Zone, q.Weekday)
		if e != nil {
			return State{}, e
		}
		r = record{Owner: owner, Device: device, State: State{Revision: revision(), Enabled: true, At: q.At, Weekday: q.Weekday, Zone: q.Zone, Notify: q.Notify, Next: due, Status: "scheduled"}}
	case "retry":
		if !q.Occurrence.Equal(r.Last) || !r.canRetry(now) {
			return State{}, ErrChanged
		}
		// Requeue only this claimed read. The regular next occurrence stays intact.
		r.Revision, r.Status, r.Retried = revision(), "queued", true
	case "cancel":
		if !r.Enabled {
			return State{}, ErrChanged
		}
		r.State = State{Revision: revision(), Status: "cancelled"}
	default:
		return State{}, ErrChanged
	}
	if e := m.save(r); e != nil {
		return State{}, ErrUnavailable
	}
	if m.active != nil {
		m.active()
	}
	return r.State, nil
}

func (m *Manager) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	m.stop = cancel
	go func() {
		defer close(m.done)
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			m.tick(ctx, time.Now())
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}
func (m *Manager) Close() {
	if m.stop != nil {
		m.stop()
		<-m.done
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lock != nil {
		m.lock.Close()
		m.lock = nil
	}
}

func inWindow(now, due time.Time, zone string) bool {
	loc, err := time.LoadLocation(zone)
	return err == nil && !now.Before(due) && now.Sub(due) <= 4*time.Hour && now.In(loc).Format(time.DateOnly) == due.In(loc).Format(time.DateOnly)
}

func (m *Manager) tick(parent context.Context, now time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.data
	if m.lock == nil || !r.Enabled || (now.Before(r.Next) && r.Status != "queued") || m.active != nil || parent.Err() != nil {
		return
	}
	loc, e := time.LoadLocation(r.Zone)
	if e != nil {
		return
	}
	due := r.Last.In(loc)
	if !now.Before(r.Next) {
		due = r.Next.In(loc)
		r.Retried = false
		// After a long outage coalesce old checks. Still catch today's eligible slot.
		if now.Sub(due) > 4*time.Hour {
			candidate, err := next(now.Add(-4*time.Hour-time.Nanosecond), r.At, r.Zone, r.Weekday)
			if err == nil && !candidate.After(now) {
				due = candidate.In(loc)
			}
		}
		r.Next, e = next(now, r.At, r.Zone, r.Weekday)
		if e != nil {
			return
		}
	}
	r.Last, r.Status, r.Counts, r.Notice = due.UTC(), "running", Counts{}, ""
	if !inWindow(now, due, r.Zone) {
		r.Status = "missed"
	}
	if m.save(r) != nil {
		m.data.Status = "storage error"
		return
	}
	if r.Status == "missed" {
		return
	}

	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer func() { cancel(); m.active = nil }()
	m.active = cancel
	m.mu.Unlock()
	counts, err := m.check(ctx, r.Owner, r.Device, due, r.Weekday != "")
	if !r.Retried && errors.Is(err, ErrUnavailable) && ctx.Err() == nil {
		// Retry only transient reads. Never retry approval requests or inbox posts.
		counts, err = m.check(ctx, r.Owner, r.Device, due, r.Weekday != "")
	}
	m.mu.Lock()
	if m.data.Revision != r.Revision {
		return
	}
	if err != nil || ctx.Err() != nil {
		r.Status = "failed"
		m.finish(r)
		return
	}
	r.Counts, r.Status = counts, "completed"
	if r.Notify {
		r.Notice = "sending"
	}
	if m.save(r) != nil {
		m.data.Status = "storage error"
		return
	}
	if !r.Notify {
		return
	}
	event := r.Revision + due.Format("20060102")
	m.mu.Unlock()
	err = m.notify(ctx, r.Owner, r.Device, event)
	m.mu.Lock()
	if m.data.Revision != r.Revision {
		return
	}
	r.Notice = "acknowledged"
	if errors.Is(err, ErrNotificationsOff) {
		r.Notice = "disabled"
	} else if err != nil {
		r.Notice = "unconfirmed"
	}
	m.finish(r)
}

// A failed checkpoint must never be advertised as a completed delivery.
func (m *Manager) finish(r record) {
	if m.save(r) != nil {
		m.data.Status = "storage error"
		m.data.Notice = "unconfirmed"
	}
}

// Format only verified numbers and date, never task or calendar text.
func (m *Manager) Brief(owner, device string, now time.Time) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.data
	if !r.Enabled || r.Owner != owner || r.Device != device || r.Status != "completed" {
		return ""
	}
	loc, e := time.LoadLocation(r.Zone)
	if e != nil || now.Before(r.Last) || now.In(loc).Format(time.DateOnly) != r.Last.In(loc).Format(time.DateOnly) {
		return ""
	}
	period := "that day"
	if r.Weekday != "" {
		period = "over seven days starting that day (use skill_read weekly-goals if available)"
	}
	return fmt.Sprintf("\nPlanning snapshot at %s: %d tasks due %s, %d overdue, %d calendar occurrences. Compare with known near and long term goals when relevant. Recheck live data before acting.\n", r.Last.In(loc).Format(time.RFC3339), r.Counts.Due, period, r.Counts.Overdue, r.Counts.Events)
}

func (m *Manager) HasBrief() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.data.Enabled && m.data.Status == "completed"
}
