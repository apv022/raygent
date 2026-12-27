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
type Target struct {
	Owner, Device, Node, Session, Project, Network, Mode, Model, Scope string
	Access                                                             string `json:",omitempty"` // the level the schedule was made with
	Location                                                           string `json:",omitempty"` // host or podman; missing from before there was a choice
}
type Job struct {
	Target
	ID, Revision, Prompt, When, Zone, Kind string
	Enabled                                bool
	Limit, Used                            int // starts allowed and used on one day of the job's zone
	Conditional                            bool
	Cap, Starts                            int // most starts ever, zero for no limit
	Next                                   time.Time
	History                                []string

	// Added with conversational schedules. Older files load without them.
	Title    string      `json:",omitempty"`
	Reminder bool        `json:",omitempty"` // Prompt is delivered as it is, without a model
	Check    string      `json:",omitempty"` // a shell command; the job is due when it exits 0
	Changed  bool        `json:",omitempty"` // Check is due when its output differs from last time
	On       string      `json:",omitempty"` // "process:<id>", "task:<chat>", "file:<path>" or "sol:<what>"
	Until    time.Time   `json:",omitzero"`
	Quiet    bool        `json:",omitempty"` // a run with nothing to report leaves no message
	Paused   string      `json:",omitempty"` // why it is not enabled, "" for the owner's choice
	Ended    string      `json:",omitempty"` // why it will never run again
	Failures int         `json:",omitempty"` // in a row
	Created  time.Time   `json:",omitzero"`
	Note     string      `json:",omitempty"` // what the last run wants the next one to know
	Budget   int         `json:",omitempty"` // model tokens allowed on one day, zero for the default
	Tokens   int         `json:",omitempty"` // model tokens used on the day of Used
	Runs     []RunRecord `json:",omitempty"` // newest first
}

// RunRecord is one line of a job's ledger. ID is unique to the job and the slot it was due in,
// is saved before anything starts and is refused by the chat a second time, so a slot starts
// at most once whatever restarts in between.
type RunRecord struct {
	ID      string
	Slot    string    // the due time in UTC, "event:<digest>", "now:<random>" or "met:<time>"
	Due     time.Time `json:",omitzero"`
	Started time.Time `json:",omitzero"`
	Ended   time.Time `json:",omitzero"`
	Status  string    // see the run* constants
	Why     string    `json:",omitempty"`
	Missed  int       `json:",omitempty"` // older occurrences this run stands for
	Tokens  int       `json:",omitempty"`
	Data    string    `json:",omitempty"` // what set it off, kept while the run is open
}

// Run states.
const (
	runClaimed     = "claimed" // saved, not known to have started
	runRunning     = "running"
	runDone        = "done"
	runQuiet       = "quiet" // finished with nothing to report
	runFailed      = "failed"
	runCancelled   = "cancelled"
	runInterrupted = "interrupted" // the runner stopped in the middle
	runSkipped     = "skipped"
)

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

	Stamp, StampNew string    `json:",omitempty"` // file or output watch: the reported state and a newer one
	Hold            time.Time `json:",omitzero"`  // no start before this, after failures
	Capped          string    `json:",omitempty"` // the day whose limit was already reported
	Unseen          int       `json:",omitempty"` // checks in a row that did not find the process
	LastOutput      string    `json:",omitempty"` // output watch: the end of what was reported
	probe           <-chan Probe
}
type ticket struct {
	At, Expires time.Time
	Data        string
	Attempts    int
	ID, Slot    string    `json:",omitempty"`
	Due         time.Time `json:",omitzero"`
	Missed      int       `json:",omitempty"`
	Why         string    `json:",omitempty"`
}

// Run is a started agent run. Done gets one Result.
type Run struct {
	Done   <-chan Result
	Cancel func()
}

// Result is how a run ended. Status is one of the constants below or starts with Failed.
type Result struct {
	Status string
	Note   string // for the next run; "" keeps the old one
	Tokens int
}

// Start is one agent run to begin.
type Start struct {
	RunID, Title, Prompt, Data, Zone string
	// Check asks the model whether a condition holds; it ends quietly when not.
	Check bool
	// Quiet lets the run end without a message when there is nothing to report.
	Quiet bool
	// Repeats says later runs follow, so the run may end the schedule itself.
	Repeats bool
	// Late says when the run was due, if that was a while ago, and Missed how many older
	// occurrences it stands for.
	Late   time.Time
	Missed int
	// Again marks the second attempt of a run that a restart cut off after it began.
	Again bool
	// Note is what the previous run left for this one.
	Note string
	// MaxTokens stops the run when it has used this many model tokens.
	MaxTokens int
}

// Message is text put into the chat without a model call.
type Message struct {
	ID, Title, Text string
	// Alert marks news about the schedule itself, such as a pause after failures.
	Alert bool
}

// Probe is the result of a condition check.
type Probe struct {
	Met    bool
	Output string
	Err    error // the check itself did not work; says nothing about the condition
}

// EndState is what the runner knows about a background process or another chat's task.
type EndState struct {
	Found, Ended bool
	State        string // running, exited, killed, lost; done, failed for a task
	ExitCode     *int
	Tail         string
}

// Runner is the scheduler's side of the app: chats, commands and files.
type Runner interface {
	Inspect(session, prompt string) (Target, error)
	StartRun(Target, Start) (Run, error)
	Deliver(Target, Message) error
	Probe(t Target, command string) (<-chan Probe, error)
	// Ended looks at "process:<id>" of the chat, or "task:<chat>".
	Ended(t Target, what string) (EndState, error)
	// FileStamp describes a file's current version, "" when it does not exist.
	FileStamp(t Target, path string) (string, error)
}

// ErrDuplicate is returned by StartRun when the chat already has a run with that ID.
var ErrDuplicate = errors.New("this run already started")

// ErrGone is returned when the chat can never run the job again.
var ErrGone = errors.New("the chat is gone")

// What a finished run reports.
const (
	Completed = "completed"
	Cancelled = "cancelled"
	Stopped   = "stopped with the runner" // neither done nor failed: a restart settles it
	Nothing   = "completed · nothing to report"
	Finished  = "completed · schedule finished"
	Failed    = "failed · review chat"
)

const (
	maxJobs         = 200
	maxActive       = 3 // agent runs at once, in different chats
	maxFailures     = 5
	defaultPerDay   = 288
	defaultBudget   = 4_000_000 // tokens a day for one schedule
	maxBudget       = 100_000_000
	maxNote         = 2000
	maxPerDay       = 1440
	keepRuns        = 50
	lateAfter       = 5 * time.Minute
	maxCheckOutput  = 4000
	defaultCheckGap = "5m0s"
)

type Manager struct {
	mu      sync.Mutex
	path    string
	lock    *os.File
	records []*record
	active  map[string]Run
	broken  bool // the state is not on disk: nothing starts until it is
	closed  bool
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
		if r == nil || r.Seen == nil || r.ID == "" || r.Owner == "" || r.Device == "" || r.Session == "" || r.Limit < 1 || r.Limit > maxPerDay {
			f.Close()
			return nil, ErrUnavailable
		}
		if !r.SessionTools && r.Enabled {
			r.Enabled, r.Pending, r.Next, r.Revision = false, nil, time.Time{}, rand.Text()
			r.log(time.Now(), "paused on upgrade · review conversation tools before enabling")
		}
		if r.Running {
			// The slot is settled in the first Tick, when the chat can say whether it started.
			// The schedule itself goes on.
			r.Running = false
			if len(r.Runs) == 0 { // from before the ledger
				r.log(time.Now(), "interrupted by a restart")
			}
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
	m.broken, m.closed = true, true
	for _, a := range m.active {
		if a.Cancel != nil {
			a.Cancel()
		}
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
	m.broken = e != nil || m.closed
	if e != nil {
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
	if r.On != "" && r.When == "" {
		return time.Time{}, nil
	}
	if d, e := time.ParseDuration(r.When); e == nil && d >= time.Minute && d%time.Second == 0 {
		return now.Add(d), nil
	}
	if t, e := time.Parse(time.RFC3339, r.When); e == nil && t.After(now) {
		return t, nil
	}
	if len(r.When) > 100 || len(strings.Fields(r.When)) != 5 && !strings.HasPrefix(r.When, "@") || strings.ContainsAny(r.When, "=") {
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
	if len(q.Prompt) > 4096 || strings.TrimSpace(q.Prompt) == "" || len(q.Zone) > 80 || len(q.When) > 100 || q.Limit < 1 || q.Limit > maxPerDay {
		return nil, fmt.Errorf("provide a fixed prompt and 1 to %d starts per day", maxPerDay)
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
			if len(m.records) >= maxJobs {
				return v, errors.New("remove an old schedule first")
			}
			r = draft
			m.records = append(m.records, r)
		} else {
			if r.Running || r.Enabled || !r.Target.same(draft.Target) || q.Revision != r.Revision {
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
		if e != nil || !r.Target.same(t) {
			return v, ErrUnavailable
		}
		r.keepPlace(&t)
		r.Target = t
		n, e := r.next(now)
		if e != nil {
			return v, e
		}
		r.Next = n
		r.SessionTools = true
		r.Enabled = true
		r.Paused, r.Ended, r.Failures, r.Hold = "", "", 0, time.Time{}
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
		r.drop(now)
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
			if e != nil || !r.Target.same(t) {
				return v, ErrUnavailable
			}
			return View{Status: fmt.Sprintf("valid, enabled=%t, no run", r.Enabled)}, nil
		}
		if !r.Enabled || len(r.Seen) >= 4096 {
			return v, ErrUnavailable
		}
		if r.usedOn(now) >= r.Limit {
			return v, ErrBusy
		}
		if r.Pending != nil || r.Running || now.Before(r.Last.Add(time.Minute)) {
			return v, ErrBusy
		}
		r.Seen[key] = true
		r.Pending = &ticket{At: now.Add(5 * time.Second), Expires: now.Add(24 * time.Hour), Data: data, Slot: "event:" + key, Why: "event " + r.Kind}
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
			j.Used = x.usedOn(now)
			j.Owner, j.Scope = "", ""
			v.Jobs = append(v.Jobs, j)
		}
	}
	return v, nil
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
