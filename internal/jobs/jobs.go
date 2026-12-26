// Package jobs owns a runner-local scheduler. Only an authenticated owner
// sets policy. A producer supplies an opaque event ID and aggregate counters.
package jobs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"golang.org/x/sys/unix"
)

var ErrUnavailable = errors.New("schedule unavailable on this runner")
var ErrBusy = errors.New("conversation busy")
var name = regexp.MustCompile("^[a-z][a-z0-9_.-]{0,47}$")
var opaque = regexp.MustCompile("^[A-Za-z0-9_.:-]{1,128}$")

type Request struct {
	Op, Device, ID, Revision, Session, Prompt, When, Zone, Kind string
	Limit                                                       int
	Event                                                       *Event
	SessionTools                                                bool
}
type Event struct {
	ID, Kind string
	Data     map[string]string
}
type Target struct{ Owner, Device, Node, Session, Project, Network, Mode, Model, Scope string }
type Job struct {
	Target
	ID, Revision, Prompt, When, Zone, Kind string
	Enabled                                bool
	Limit, Used                            int
	Conditional                            bool
	Cap, Starts                            int // lifetime cap for in-chat authorizations (zero for Settings)
	Next                                   time.Time
	History                                []string
}
type View struct {
	Jobs   []Job
	Status string
}
type record struct {
	SessionTools bool
	Watch        *watch
	Job
	Day     string
	Seen    map[string]bool
	Pending *ticket
	Running bool
	Last    time.Time
}
type ticket struct {
	At, Expires time.Time
	Data        string
	Attempts    int
}
type Run struct {
	Done   <-chan string
	Cancel func()
}
type Runner interface {
	Inspect(session, prompt string) (Target, error)
	Start(Target, string, string, string) (Run, error)
}
type Manager struct {
	mu      sync.Mutex
	path    string
	lock    *os.File
	records []*record
	active  map[string]Run
	broken  bool
}

func Open(dir string) (*Manager, error) {
	if os.MkdirAll(dir, 0700) != nil {
		return nil, ErrUnavailable
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	m := &Manager{lock: f, path: filepath.Join(dir, "jobs.json"), active: map[string]Run{}}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, ErrUnavailable
	}
	b, err := os.ReadFile(m.path)
	if !os.IsNotExist(err) && (err != nil || json.Unmarshal(b, &m.records) != nil) {
		f.Close()
		return nil, ErrUnavailable
	}
	for _, r := range m.records {
		if r == nil || r.Seen == nil || r.ID == "" || r.Owner == "" || r.Device == "" || r.Session == "" || r.Limit < 1 || r.Limit > 24 {
			f.Close()
			return nil, ErrUnavailable
		}
		if !r.SessionTools && r.Enabled {
			r.Enabled, r.Pending, r.Next, r.Revision = false, nil, time.Time{}, rand.Text()
			r.log(time.Now(), "paused on upgrade · review conversation tools before enabling")
		}
		if r.Running {
			r.Running = false
			r.log(time.Now(), "interrupted · review chat before retrying")
			r.Enabled = false
			r.Pending = nil
		}
	}
	if m.save() != nil {
		f.Close()
		return nil, ErrUnavailable
	}
	return m, nil
}
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.broken = true
	for _, a := range m.active {
		a.Cancel()
	}
	m.lock.Close()
}

// Persist the lease and advance the clock before dispatch. A lost response
// never causes a second attempt after a model or tool might have run.
func (m *Manager) save() error {
	b, e := json.Marshal(m.records)
	if e == nil {
		e = replace(m.path, b)
	}
	if e != nil {
		for _, a := range m.active {
			a.Cancel()
		}
		m.broken = true
		return ErrUnavailable
	}
	return nil
}
func replace(path string, b []byte) error {
	dir, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer dir.Close()
	f, e := os.CreateTemp(dir.Name(), ".state-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e != nil {
		return e
	}
	if ce != nil {
		return ce
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return dir.Sync()
}
func (r *record) log(t time.Time, s string) {
	r.History = append([]string{t.UTC().Format(time.RFC3339) + " · " + s}, r.History...)
	r.History = r.History[:min(len(r.History), 20)]
}
func (r *record) next(now time.Time) (time.Time, error) {
	bad := errors.New("choose one event name, future RFC3339 time, interval ≥1m or five-field cron and IANA zone")
	loc, e := time.LoadLocation(r.Zone)
	if e != nil || r.Zone == "" || r.Zone == "Local" {
		return time.Time{}, bad
	}
	if name.MatchString(r.Kind) && r.When == "" {
		return time.Time{}, nil
	}
	if r.Kind != "" {
		return time.Time{}, bad
	}
	if d, e := time.ParseDuration(r.When); e == nil && d >= time.Minute && d%time.Second == 0 {
		return now.Add(d), nil
	}
	if t, e := time.Parse(time.RFC3339, r.When); e == nil && t.After(now) {
		return t, nil
	}
	if len(r.When) > 100 || len(strings.Fields(r.When)) != 5 || strings.ContainsAny(r.When, "=@") {
		return time.Time{}, bad
	}
	n := cronNext(r.When, now.In(loc))
	if n.IsZero() {
		return time.Time{}, bad
	}
	return n, nil
}
func counters(ev *Event, kind string) (string, string, error) {
	if ev == nil || kind == "" || kind != ev.Kind || !opaque.MatchString(ev.ID) || len(ev.Data) > 12 {
		return "", "", ErrUnavailable
	}
	counts := map[string]int{}
	for k, v := range ev.Data {
		n, e := strconv.Atoi(v)
		// Never interpolate arbitrary producer-controlled labels into the model prefix.
		switch k {
		case "count", "total", "ok", "failed", "failures", "errors", "new", "updated", "closed", "filtered", "duplicates", "skipped", "pending", "completed", "warnings":
		default:
			return "", "", errors.New("unsupported event counter")
		}
		if e != nil || n < 0 || n > 1e9 {
			return "", "", errors.New("use nonnegative integer counters")
		}
		counts[k] = n
	}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(ev.ID)))
	b, _ := json.Marshal(struct {
		Key    string         `json:"event_sha256"`
		Counts map[string]int `json:"counts"`
	}{key, counts})
	return key, string(b), nil
}

// candidate shares validation, target binding and clock semantics across
// Settings and approved in-chat proposals.
func candidate(q Request, owner, device string, h Runner, now time.Time) (*record, error) {
	if len(q.Prompt) > 4096 || strings.TrimSpace(q.Prompt) == "" || len(q.Zone) > 80 || len(q.When) > 100 || q.Limit < 1 || q.Limit > 24 {
		return nil, errors.New("provide a fixed prompt and 1–24 starts per day")
	}
	t, e := h.Inspect(q.Session, q.Prompt)
	if e != nil || t.Device != device || t.Owner != owner {
		return nil, ErrUnavailable
	}
	r := &record{Job: Job{Target: t, ID: rand.Text(), Revision: rand.Text(), Kind: q.Kind, When: q.When, Prompt: q.Prompt, Zone: q.Zone, Limit: q.Limit}, Seen: map[string]bool{}}
	r.Next, e = r.next(now)
	return r, e
}

func (m *Manager) Change(q Request, owner, device string, h Runner, now time.Time) (View, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var v View
	if m.broken || owner == "" || device == "" {
		return v, ErrUnavailable
	}
	var r *record
	for _, x := range m.records {
		if x.Owner == owner && x.Device == device && x.ID == q.ID {
			r = x
		}
	}
	if q.Session != "" && r != nil && r.Session != q.Session {
		return v, ErrUnavailable
	}
	if q.Op != "list" && q.Op != "create" && r == nil {
		return v, ErrUnavailable
	}
	switch q.Op {
	case "list":
	case "create", "edit":
		draft, e := candidate(q, owner, device, h, now)
		if e != nil {
			return v, e
		}
		draft.Next = time.Time{}
		if q.Op == "create" {
			if len(m.records) >= 32 {
				return v, errors.New("remove an old schedule first")
			}
			r = draft
			m.records = append(m.records, r)
		} else {
			if r.Running || r.Enabled || r.Target != draft.Target || q.Revision != r.Revision {
				return v, errors.New("disable first and keep the original target")
			}
			if (r.Watch != nil || r.Conditional) && q.Kind != r.Kind {
				return v, ErrUnavailable
			}
			r.Kind, r.When, r.Prompt, r.Zone, r.Limit = q.Kind, q.When, q.Prompt, q.Zone, q.Limit
		}
		r.Revision = rand.Text()
		r.log(now, "saved disabled")
		v.Status = r.ID
	case "enable":
		if r.exhausted() || r.Watch != nil && !now.Before(r.Watch.Until) {
			return v, ErrUnavailable
		}
		if !q.SessionTools || r.Revision == "" || q.Revision != r.Revision {
			return v, ErrUnavailable
		}
		if r.Running || r.Enabled {
			return v, ErrBusy
		}
		t, e := h.Inspect(r.Session, r.Prompt)
		if e != nil || t != r.Target {
			return v, ErrUnavailable
		}
		n, e := r.next(now)
		if e != nil {
			return v, e
		}
		r.Next = n
		r.SessionTools = true
		r.Enabled = true
		r.Revision = rand.Text()
		r.log(now, "enabled")
	case "remove":
		if r.Enabled || r.Running || q.Revision != r.Revision {
			return v, ErrBusy
		}
		m.records = slices.DeleteFunc(m.records, func(x *record) bool { return x == r })
	case "cancel", "disable", "pause":
		if q.Op != "cancel" || r.Watch != nil {
			r.Enabled = false
			r.Next = time.Time{}
		}
		r.Pending = nil
		if r.Watch != nil && len(r.Seen) > 0 {
			r.Starts = r.Cap
		}
		r.Revision = rand.Text()
		r.log(now, q.Op)
		if a, ok := m.active[r.ID]; ok {
			a.Cancel()
		}
	case "emit", "dry":
		if r.Watch != nil {
			return v, ErrUnavailable
		}
		key, data, e := counters(q.Event, r.Kind)
		if e != nil {
			return v, e
		}
		if r.Seen[key] {
			return View{Status: "duplicate"}, nil
		}
		if q.Op == "dry" {
			t, e := h.Inspect(r.Session, r.Prompt)
			if e != nil || t != r.Target {
				return v, ErrUnavailable
			}
			return View{Status: fmt.Sprintf("valid, enabled=%t, no run", r.Enabled)}, nil
		}
		if !r.Enabled || len(r.Seen) >= 4096 {
			return v, ErrUnavailable
		}
		if r.Day >= now.UTC().Format(time.DateOnly) && r.Used >= r.Limit {
			return v, ErrBusy
		}
		if r.Pending != nil || r.Running || now.Before(r.Last.Add(time.Minute)) {
			return v, ErrBusy
		}
		r.Seen[key] = true
		r.Pending = &ticket{At: now.Add(5 * time.Second), Expires: now.Add(2 * time.Hour), Data: data}
		r.log(now, "event accepted")
		return View{Status: "accepted"}, m.save()
	default:
		return v, ErrUnavailable
	}
	if q.Op != "list" {
		if e := m.save(); e != nil {
			return View{}, e
		}
	}
	for _, x := range m.records {
		if x.Owner == owner && x.Device == device && (q.Op != "list" || q.Session == "" || x.Session == q.Session) {
			j := x.Job
			if x.Day < now.UTC().Format(time.DateOnly) {
				j.Used = 0
			}
			j.Owner, j.Scope = "", ""
			v.Jobs = append(v.Jobs, j)
		}
	}
	return v, nil
}
func (m *Manager) Tick(now time.Time, h Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return
	}
	dirty := false
	for _, r := range m.records {
		if a, ok := m.active[r.ID]; ok {
			select {
			case status := <-a.Done:
				delete(m.active, r.ID)
				r.Running = false
				r.log(now, status)
				if r.Conditional && status != Waiting {
					r.Enabled = false
					r.Next = time.Time{}
					r.log(now, "condition check ended")
				}
				dirty = true
			default:
			}
		}
		if r.Enabled && !r.Running && r.Pending == nil && (r.exhausted() || r.Kind == "" && r.Next.IsZero()) {
			r.Next = time.Time{}
			r.Enabled = false
			dirty = true
		}
		if !r.Enabled {
			continue
		}
		if r.Watch != nil && !r.Running && r.Pending == nil && r.poll(now) {
			dirty = true
		}
		if !r.Next.IsZero() && !now.Before(r.Next) {
			due := r.Next
			n, _ := r.next(due)
			grace := 2 * time.Hour
			if !n.IsZero() {
				grace = min(grace, max(2*time.Minute, n.Sub(due)/2))
			}
			if !n.IsZero() && !n.After(now) {
				// Collapse a long outage to the latest eligible occurrence.
				if d, e := time.ParseDuration(r.When); e == nil {
					due = due.Add(now.Sub(due) / d * d)
					n = due.Add(d)
				} else {
					due = now.Add(-grace - time.Minute)
					for n, _ = r.next(due); !n.IsZero() && !n.After(now); n, _ = r.next(due) {
						due = n
					}
				}
				r.log(now, "skipped older occurrences")
			}
			r.Next = n
			dirty = true
			if r.Running || r.Pending != nil || now.Sub(due) > grace {
				r.log(now, "missed · overlap or outside grace")
			} else {
				r.Pending = &ticket{At: now, Expires: due.Add(grace)}
			}
		}
		p := r.Pending
		if p == nil || now.Before(p.At) {
			continue
		}
		dirty = true
		if r.Day < now.UTC().Format(time.DateOnly) {
			r.Day = now.UTC().Format(time.DateOnly)
			r.Used = 0
		}
		if now.After(p.Expires) || r.Used >= r.Limit || p.Attempts >= 6 {
			r.Pending = nil
			if r.Watch != nil {
				r.Enabled = false
				r.Starts = r.Cap
			}
			r.log(now, "missed · expired, busy or daily limit")
			continue
		}
		if len(m.active) > 0 {
			p.At = now.Add(15 * time.Second)
			continue
		}
		r.Pending = nil
		r.Running = true
		r.Used++
		if r.Cap > 0 {
			r.Starts++
		}
		r.log(now, "claimed")
		if m.save() != nil {
			return
		}
		if r.Conditional {
			p.Data = Check
		}
		a, e := h.Start(r.Target, r.Prompt, p.Data, r.Zone)
		if e == nil {
			m.active[r.ID] = a
			r.Last = now
			r.log(now, "started")
			continue
		}
		r.Running = false
		r.Used--
		if r.Cap > 0 {
			r.Starts--
		}
		if errors.Is(e, ErrBusy) {
			p.Attempts++
			p.At = now.Add(time.Second * 15 << p.Attempts)
			r.Pending = p
			r.log(now, "busy · retry queued")
		} else {
			r.Enabled = false
			r.log(now, "disabled · check runner, model and target")
		}
	}
	if dirty {
		_ = m.save()
	}
}
func (m *Manager) Serve(ctx context.Context, h Runner) {
	timer := time.NewTicker(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-timer.C:
			m.Tick(now, h)
		}
	}
}
