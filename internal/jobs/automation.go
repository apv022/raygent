package jobs

import (
	"crypto/rand"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// The clean face of the scheduler: what the schedule tool, the web UI, a paired phone and
// `raygent schedules` use. Field names are stable JSON.

// Spec describes a schedule to create, or the fields to change. Give one of At, In, Every,
// Cron, When, WhenAsk, WhenChanged and On. In an update an empty field stays as it is.
type Spec struct {
	Title string `json:"title,omitempty"`
	// Kind is "reminder" (Text appears in the chat at the time, no model call) or "work"
	// (Text is what the agent does).
	Kind string `json:"kind,omitempty"`
	Text string `json:"text,omitempty"`

	At      string `json:"at,omitempty"`       // "tomorrow at 9", RFC3339
	In      string `json:"in,omitempty"`       // "20 minutes"
	Every   string `json:"every,omitempty"`    // "15 minutes", "weekday at 9"
	Cron    string `json:"cron,omitempty"`     // five fields
	When    string `json:"when,omitempty"`     // shell command, true when it exits 0
	WhenAsk string `json:"when_ask,omitempty"` // a condition the model has to judge
	// WhenChanged is a shell command that is due each time its output differs from last time.
	WhenChanged string `json:"when_changed,omitempty"`
	// On is "process:ID", "task:CHAT", "file:PATH", "event:NAME", "sol:answer" (the owner answered
	// one of Raygent's requests in the Sol inbox) or "sol:person" (a contact changed).
	On string `json:"on,omitempty"`

	CheckEvery   string `json:"check_every,omitempty"` // for the when fields, default 5 minutes
	Zone         string `json:"zone,omitempty"`
	Until        string `json:"until,omitempty"`          // last moment, as At
	Runs         int    `json:"runs,omitempty"`           // most starts ever, 0 for no limit
	PerDay       int    `json:"per_day,omitempty"`        // most starts a day, default 288
	TokensPerDay int    `json:"tokens_per_day,omitempty"` // model tokens a day, default 4000000
	Quiet        *bool  `json:"quiet,omitempty"`
}

// Action is one request about schedules.
type Action struct {
	// Op is list, create, update, pause, resume, run, cancel, delete or history.
	Op      string `json:"op"`
	ID      string `json:"id,omitempty"`
	Session string `json:"session,omitempty"` // list: only this chat; create: the chat to report in
	Device  string `json:"device,omitempty"`  // the runner, "" for this device
	Limit   int    `json:"limit,omitempty"`   // history: how many runs, default 20
	Spec    *Spec  `json:"spec,omitempty"`
}

// Automation is one schedule as shown.
type Automation struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Session      string `json:"session"`
	SessionTitle string `json:"session_title,omitempty"`
	Node         string `json:"node"`
	Mode         string `json:"mode"` // chat or coder
	Project      string `json:"project,omitempty"`
	// Where its runs work and how freely: what the chat had when the schedule was made. Empty
	// for a schedule from before locations, which stays in its container at the chat's level.
	Location string  `json:"location,omitempty"` // host or podman
	Access   string  `json:"access,omitempty"`   // read, ask, full or off
	Kind     string  `json:"kind"`               // reminder or work
	Text     string  `json:"text"`
	Trigger  Trigger `json:"trigger"`
	// State is active, running, waiting (due, the chat is busy), paused or done.
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"` // why it is paused or done
	// Next is the next start, or the next check of a condition.
	Next     *time.Time `json:"next,omitempty"`
	Until    *time.Time `json:"until,omitempty"`
	Starts   int        `json:"starts"`
	MaxRuns  int        `json:"max_runs,omitempty"`
	Today    int        `json:"today"`
	PerDay   int        `json:"per_day"`
	Tokens   int        `json:"tokens"` // used today
	Budget   int        `json:"tokens_per_day"`
	Quiet    bool       `json:"quiet,omitempty"`
	Failures int        `json:"failures,omitempty"`
	Last     *RunInfo   `json:"last,omitempty"`
	Created  *time.Time `json:"created,omitempty"`
}

// Trigger says when a schedule runs. Label says it in words.
type Trigger struct {
	Type    string     `json:"type"` // at, every, cron, when, when_ask, when_changed, event, process, task, file, sol, completion
	Label   string     `json:"label"`
	At      *time.Time `json:"at,omitempty"`
	Every   string     `json:"every,omitempty"`
	Cron    string     `json:"cron,omitempty"`
	Command string     `json:"command,omitempty"` // when, when_changed
	Event   string     `json:"event,omitempty"`
	Process string     `json:"process,omitempty"`
	Task    string     `json:"task,omitempty"` // the other chat
	Path    string     `json:"path,omitempty"`
	Zone    string     `json:"zone"`
}

// RunInfo is one run of a schedule.
type RunInfo struct {
	ID      string     `json:"id"`
	Status  string     `json:"status"` // claimed, running, done, quiet, failed, cancelled, interrupted, skipped
	Due     *time.Time `json:"due,omitempty"`
	Started *time.Time `json:"started,omitempty"`
	Ended   *time.Time `json:"ended,omitempty"`
	Why     string     `json:"why,omitempty"`
	Missed  int        `json:"missed,omitempty"`
	Tokens  int        `json:"tokens,omitempty"`
}

// Automations is the answer to an Action.
type Automations struct {
	Automations []Automation `json:"automations"`
	Runs        []RunInfo    `json:"runs,omitempty"` // history
	ID          string       `json:"id,omitempty"`   // the schedule acted on
	Note        string       `json:"note,omitempty"` // what happened, in words
}

func ptr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func (x RunRecord) info() RunInfo {
	return RunInfo{ID: x.ID, Status: x.Status, Due: ptr(x.Due), Started: ptr(x.Started), Ended: ptr(x.Ended), Why: x.Why, Missed: x.Missed, Tokens: x.Tokens}
}

func (r *record) trigger() Trigger {
	t := Trigger{Zone: r.Zone}
	loc := r.location()
	every := func() string {
		if d, err := time.ParseDuration(r.When); err == nil {
			t.Every = r.When
			return "every " + spanText(d)
		}
		t.Cron = r.When
		return cronText(r.When)
	}
	switch {
	case r.Watch != nil:
		t.Type, t.Label = "completion", "when the background command ends"
	case r.Kind != "":
		t.Type, t.Event, t.Label = "event", r.Kind, "on the event "+r.Kind
	case strings.HasPrefix(r.On, "process:"):
		t.Type, t.Process = "process", r.On[len("process:"):]
		t.Label = "when process " + t.Process + " ends"
	case strings.HasPrefix(r.On, "task:"):
		t.Type, t.Task = "task", r.On[len("task:"):]
		t.Label = "when the task in the other chat ends"
	case strings.HasPrefix(r.On, "sol:"):
		t.Type, t.Event, t.Label = "sol", r.On[len("sol:"):], "when a person changes in Sol"
		if t.Event == "answer" {
			t.Label = "when you answer a request in the Sol inbox"
		}
	case strings.HasPrefix(r.On, "file:"):
		t.Type, t.Path = "file", r.On[len("file:"):]
		t.Label = "when " + t.Path + " changes"
	case r.Changed:
		t.Type, t.Command = "when_changed", r.Check
		t.Label = "when the output of `" + short(r.Check, 60) + "` changes, checked " + every()
	case r.Check != "":
		t.Type, t.Command = "when", r.Check
		t.Label = "when `" + short(r.Check, 60) + "` succeeds, checked " + every()
	case r.Conditional:
		t.Type = "when_ask"
		t.Label = "when the condition is met, checked " + every()
	default:
		if at, err := time.Parse(time.RFC3339, r.When); err == nil {
			t.Type, t.At, t.Label = "at", &at, at.In(loc).Format("Mon 2 Jan 2006 at 15:04")
			break
		}
		t.Type, t.Label = "every", every()
		if t.Cron != "" {
			t.Type = "cron"
		}
	}
	return t
}

func spanText(d time.Duration) string {
	unit := func(n int, s string) string {
		if n == 1 {
			return s
		}
		return fmt.Sprintf("%d %ss", n, s)
	}
	switch {
	case d%(24*time.Hour) == 0:
		return unit(int(d/(24*time.Hour)), "day")
	case d%time.Hour == 0:
		return unit(int(d/time.Hour), "hour")
	case d%time.Minute == 0:
		return unit(int(d/time.Minute), "minute")
	}
	return d.String()
}

// cronText puts common cron lines in words and shows the others as they are.
func cronText(expr string) string {
	f := strings.Fields(expr)
	var h, m int
	if len(f) != 5 || f[3] != "*" {
		return "cron " + expr
	}
	if _, err := fmt.Sscanf(f[1]+" "+f[0], "%d %d", &h, &m); err != nil || fmt.Sprint(h) != f[1] || fmt.Sprint(m) != f[0] {
		return "cron " + expr
	}
	at := fmt.Sprintf(" at %02d:%02d", h, m)
	switch {
	case f[2] == "*" && f[4] == "*":
		return "every day" + at
	case f[2] == "*" && f[4] == "1-5":
		return "every weekday" + at
	case f[2] == "*" && f[4] == "0,6":
		return "every weekend day" + at
	case f[2] == "*":
		names := []string{"Sunday", "Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday"}
		var days []string
		for _, d := range strings.Split(f[4], ",") {
			var n int
			if _, err := fmt.Sscan(d, &n); err != nil || fmt.Sprint(n) != d || n > 6 {
				return "cron " + expr
			}
			days = append(days, names[n])
		}
		return "every " + strings.Join(days, " and ") + at
	case f[4] == "*":
		var n int
		if _, err := fmt.Sscan(f[2], &n); err == nil && fmt.Sprint(n) == f[2] {
			return fmt.Sprintf("on day %d of every month%s", n, at)
		}
	}
	return "cron " + expr
}

func (r *record) automation(now time.Time) Automation {
	a := Automation{ID: r.ID, Title: r.name(), Session: r.Session, Node: r.Node, Mode: r.Mode, Project: r.Project, Location: r.Location, Kind: "work", Text: r.Prompt, Trigger: r.trigger(),
		State: "active", Next: ptr(r.Next), Until: ptr(r.Until), Starts: r.Starts, MaxRuns: r.Cap, Today: r.usedOn(now), PerDay: r.Limit, Budget: r.budget(), Quiet: r.Quiet, Failures: r.Failures, Created: ptr(r.Created)}
	if r.Day == r.day(now) {
		a.Tokens = r.Tokens
	}
	if r.Cap == 0 {
		a.Starts = 0
		for _, x := range r.Runs {
			if x.Status != runSkipped && !strings.HasSuffix(x.Slot, againMark) {
				a.Starts++
			}
		}
	}
	if r.Location != "" {
		a.Access = r.Access
		if a.Access == "each" { // Always Ask of a chat from before v0.3.34 (core.AccessLabels)
			a.Access = "ask"
		}
	}
	if r.Reminder {
		a.Kind = "reminder"
	}
	switch {
	case r.Running:
		a.State = "running"
	case r.Pending != nil:
		a.State = "waiting"
	case !r.Enabled && r.Ended != "":
		a.State, a.Reason = "done", r.Ended
	case !r.Enabled:
		a.State, a.Reason = "paused", r.Paused
	}
	if len(r.Runs) > 0 {
		x := r.Runs[0].info()
		a.Last = &x
	}
	return a
}

// apply writes the given fields of s into r and works out the next start.
func (r *record) apply(s Spec, now time.Time) error {
	s.Text, s.Title = strings.TrimSpace(s.Text), strings.TrimSpace(s.Title)
	if len(s.Text) > 8000 || len(s.Title) > 200 || len(s.When) > 4000 || len(s.WhenChanged) > 4000 || len(s.WhenAsk) > 2000 {
		return errors.New("that is too long for a schedule")
	}
	if s.Zone != "" {
		if _, err := location(s.Zone); err != nil {
			return err
		}
		r.Zone = s.Zone
	}
	if s.Title != "" {
		r.Title = s.Title
	}
	switch s.Kind {
	case "":
	case "reminder", "work":
		r.Reminder = s.Kind == "reminder"
	default:
		return errors.New("kind is reminder or work")
	}
	if s.Text != "" {
		r.Prompt = s.Text
	}
	if s.Quiet != nil {
		r.Quiet = *s.Quiet
	}
	if s.Runs < 0 || s.PerDay < 0 || s.PerDay > maxPerDay {
		return fmt.Errorf("runs cannot be negative and per_day is at most %d", maxPerDay)
	}
	if s.Runs > 0 {
		r.Cap = r.Starts + s.Runs
	}
	if s.PerDay > 0 {
		r.Limit = s.PerDay
	}
	if s.TokensPerDay < 0 || s.TokensPerDay > maxBudget {
		return fmt.Errorf("tokens_per_day is at most %d", maxBudget)
	}
	if s.TokensPerDay > 0 {
		r.Budget = s.TokensPerDay
	}
	given := 0
	for _, v := range []string{s.At, s.In, s.Every, s.Cron, s.When, s.WhenAsk, s.WhenChanged, s.On} {
		if strings.TrimSpace(v) != "" {
			given++
		}
	}
	if given > 1 {
		return errors.New("give one of at, in, every, cron, when, when_ask, when_changed and on")
	}
	fresh := given == 1
	if fresh {
		r.Kind, r.On, r.Check, r.Conditional, r.Changed, r.When = "", "", "", false, false, ""
		r.Stamp, r.StampNew, r.LastOutput, r.Unseen = "", "", "", 0
	}
	at := s.At
	if s.In != "" {
		at = "in " + strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s.In)), "in ")
	}
	repeat := s.CheckEvery
	switch {
	case at != "":
		t, err := ParseAt(at, r.Zone, now)
		if err != nil {
			return err
		}
		r.When = t.Format(time.RFC3339)
		if d := t.Sub(now); d < 2*time.Minute { // keep the seconds of a short timer
			r.When = t.Format(time.RFC3339Nano)
		}
	case s.Every != "":
		w, err := ParseEvery(s.Every)
		if err != nil {
			return err
		}
		r.When = w
	case s.Cron != "":
		loc, err := location(r.Zone)
		if err != nil {
			return err
		}
		r.When = strings.Join(strings.Fields(s.Cron), " ")
		if cronNext(r.When, now.In(loc)).IsZero() {
			return errors.New("that cron line has five fields (minute hour day month weekday) and must match some future time")
		}
	case s.When != "" || s.WhenAsk != "" || s.WhenChanged != "":
		r.Changed = s.WhenChanged != ""
		r.Check = strings.TrimSpace(s.When + s.WhenChanged)
		if s.WhenAsk != "" {
			r.Conditional = true
			r.Prompt = "Condition: " + strings.TrimSpace(s.WhenAsk)
			if s.Text != "" {
				r.Prompt += "\nWhen it is met: " + s.Text
			}
			r.Reminder = false
		}
		if repeat == "" {
			repeat = defaultCheckGap
		}
	case s.On != "":
		kind, what, ok := strings.Cut(strings.TrimSpace(s.On), ":")
		what = strings.TrimSpace(what)
		switch {
		case !ok || what == "":
			return errOn
		case kind == "sol" && (what == "person" || what == "answer"):
			r.On = "sol:" + what
		case kind == "event":
			if !name.MatchString(what) {
				return errors.New("an event name uses a-z, 0-9, dot, dash and underscore")
			}
			r.Kind = what
		case (kind == "process" || kind == "task") && opaque.MatchString(what):
			r.On = kind + ":" + what
		case kind == "file" && !strings.ContainsAny(what, "\x00\n") && len(what) < 1000:
			r.On = "file:" + path.Clean(what)
		default:
			return errOn
		}
	}
	if repeat != "" {
		if r.Check == "" && !r.Conditional {
			return errors.New("check_every goes with when, when_ask or when_changed")
		}
		w, err := ParseEvery(repeat)
		if err != nil {
			return err
		}
		r.When = w
	}
	if s.Until != "" {
		t, err := ParseAt(s.Until, r.Zone, now)
		if err != nil {
			return fmt.Errorf("until: %w", err)
		}
		r.Until = t
	}
	if r.Reminder && r.Prompt == "" && r.Check != "" {
		r.Prompt = map[bool]string{false: "The condition you asked about is met.", true: "The output you asked about changed."}[r.Changed]
	}
	if r.Prompt == "" {
		return errors.New("say what to remind about or what to do (text)")
	}
	if r.When == "" && r.Kind == "" && r.On == "" {
		return errors.New("say when: at, in, every, cron, when, when_ask, when_changed or on")
	}
	next, err := r.next(now)
	if err != nil {
		if at, e := time.Parse(time.RFC3339, r.When); e == nil && !fresh && !at.After(now) {
			return errors.New("its time is past. Give a new one")
		}
		return err
	}
	if !r.Until.IsZero() && next.After(r.Until) {
		return errors.New("the first run would be after the end date")
	}
	if fresh && r.Check != "" {
		next = now // look right away, then in the rhythm asked for
	}
	r.Next = next
	return nil
}

var errOn = errors.New("on is process:ID, task:CHAT, file:PATH, event:NAME, sol:answer or sol:person")

// Check says why s cannot be scheduled in zone at now, without saving anything.
func (s Spec) Check(now time.Time) error {
	if s.Zone == "" {
		s.Zone = "UTC"
	}
	return (&record{Job: Job{Limit: defaultPerDay}}).apply(s, now)
}

// Describe says in words when s would run.
func (s Spec) Describe(now time.Time) (string, error) {
	if s.Zone == "" {
		s.Zone = "UTC"
	}
	if s.Text == "" {
		s.Text = "x"
	}
	r := &record{Job: Job{Limit: defaultPerDay}}
	if err := r.apply(s, now); err != nil {
		return "", err
	}
	return r.trigger().Label + " (" + r.Zone + ")", nil
}

// Do carries out one Action for the owner on this runner.
func (m *Manager) Do(a Action, owner, device string, h Runner, now time.Time) (Automations, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := Automations{Automations: []Automation{}}
	if m.broken || owner == "" || device == "" {
		return out, ErrUnavailable
	}
	var r *record
	for _, x := range m.records {
		if x.ID == a.ID && a.ID != "" && x.Owner == owner && x.Device == device {
			r = x
		}
	}
	if a.Op != "list" && a.Op != "create" && r == nil {
		return out, errors.New("there is no schedule with that id. List them first")
	}
	spec := Spec{}
	if a.Spec != nil {
		spec = *a.Spec
	}
	switch a.Op {
	case "list":
		for _, x := range m.records {
			if x.Owner == owner && x.Device == device && (a.Session == "" || x.Session == a.Session) {
				out.Automations = append(out.Automations, x.automation(now))
			}
		}
		return out, nil
	case "history":
		n := a.Limit
		if n <= 0 || n > keepRuns {
			n = 20
		}
		for _, x := range r.Runs[:min(n, len(r.Runs))] {
			out.Runs = append(out.Runs, x.info())
		}
		out.ID, out.Automations = r.ID, append(out.Automations, r.automation(now))
		return out, nil
	case "create":
		if len(m.records) >= maxJobs {
			// Make room among finished ones before refusing.
			i := slices.IndexFunc(m.records, func(x *record) bool { return !x.Enabled && x.Ended != "" && !x.Running && x.Pending == nil })
			if i < 0 {
				return out, errors.New("there are too many schedules. Delete one first")
			}
			m.records = slices.Delete(m.records, i, i+1)
		}
		r = &record{Job: Job{ID: strings.ToLower(rand.Text()[:10]), Zone: spec.Zone, Limit: defaultPerDay, Created: now}, Seen: map[string]bool{}, SessionTools: true}
		if r.Zone == "" {
			r.Zone = "UTC"
		}
		if spec.Kind == "" && spec.WhenAsk == "" {
			return out, errors.New("kind is reminder or work")
		}
		if err := r.apply(spec, now); err != nil {
			return out, err
		}
		if err := m.bind(r, a.Session, owner, device, h); err != nil {
			return out, err
		}
		for _, old := range m.records {
			if old.Enabled && old.Target.same(r.Target) && old.Prompt == r.Prompt && sameTime(old.When, r.When) && old.Zone == r.Zone && old.Kind == r.Kind && old.On == r.On && old.Check == r.Check && old.Reminder == r.Reminder {
				out.ID, out.Automations, out.Note = old.ID, append(out.Automations, old.automation(now)), "That schedule already exists. Nothing was added."
				return out, nil
			}
		}
		r.Enabled = true
		m.records = append(m.records, r)
		r.log(now, "created")
		out.Note = "Scheduled."
	case "update":
		draft := *r
		if draft.Enabled || draft.Ended != "" || spec.At+spec.In+spec.Every+spec.Cron+spec.When+spec.WhenAsk+spec.WhenChanged+spec.On != "" {
			draft.Enabled = true
		}
		if r.Watch != nil {
			return out, errors.New("a completion signal cannot be changed. Create a new schedule")
		}
		if err := draft.apply(spec, now); err != nil {
			return out, err
		}
		if err := m.bind(&draft, r.Session, owner, device, h); err != nil {
			return out, err
		}
		draft.drop(now)
		draft.Paused, draft.Ended, draft.Failures, draft.Hold, draft.probe = "", "", 0, time.Time{}, nil
		if draft.exhausted() {
			draft.Starts = 0 // count anew
		}
		if !draft.Enabled {
			draft.Next = time.Time{}
		}
		*r = draft
		r.log(now, "changed")
		out.Note = "Changed."
	case "pause":
		if !r.Enabled && r.Pending == nil {
			out.Note = "It was not active."
			break
		}
		if run, ok := m.active[r.ID]; ok && run.Cancel != nil {
			run.Cancel()
		}
		r.drop(now)
		r.Enabled, r.Next, r.Paused, r.Ended, r.probe = false, time.Time{}, "", "", nil
		r.log(now, "paused by the owner")
		out.Note = "Paused. Nothing starts until it is resumed."
	case "resume":
		if r.Enabled {
			out.Note = "It is already active."
			break
		}
		if r.Watch != nil {
			return out, errors.New("a completion signal cannot be resumed. Create a new schedule")
		}
		if at, err := time.Parse(time.RFC3339, r.When); err == nil && !at.After(now) {
			return out, errors.New("its time is past. Change it to a new time, or run it now")
		}
		if !r.Until.IsZero() && !now.Before(r.Until) {
			return out, errors.New("its end date is past. Change that first")
		}
		if (strings.HasPrefix(r.On, "process:") || strings.HasPrefix(r.On, "task:")) && r.Ended != "" {
			return out, errors.New("that already ended")
		}
		next, err := r.next(now)
		if err != nil {
			return out, err
		}
		if err := m.bind(r, r.Session, owner, device, h); err != nil {
			return out, err
		}
		if r.exhausted() {
			r.Starts = 0 // count anew
		}
		r.Enabled, r.Next, r.Paused, r.Ended, r.Failures, r.Hold, r.SessionTools, r.Unseen = true, next, "", "", 0, time.Time{}, true, 0
		r.log(now, "resumed")
		out.Note = "Resumed."
	case "run":
		if r.Running || r.Pending != nil {
			out.Note = "A run is already on its way."
			break
		}
		if err := m.bind(r, r.Session, owner, device, h); err != nil {
			return out, err
		}
		r.Pending = &ticket{At: now, Expires: now.Add(24 * time.Hour), Slot: "now:" + rand.Text(), Due: now, Why: "started by hand"}
		out.Note = "It starts within a few seconds. The regular times stay as they are."
	case "place": // the owner moves it to where the chat works now, at the chat's level
		t, err := h.Inspect(r.Session, "")
		if err != nil {
			return out, err
		}
		if t.Owner != owner || t.Device != device || !r.Target.same(t) {
			return out, errors.New("the chat or its project changed. Create a new schedule there")
		}
		if r.Location, r.Target.Access = t.Location, t.Access; strings.HasPrefix(r.On, "file:") {
			if err := m.bind(r, r.Session, owner, device, h); err != nil {
				return out, err
			}
		}
		r.log(now, "moved to the chat's location and access")
		out.Note = "It now runs where the chat works, at the chat's access level."
	case "cancel":
		run, ok := m.active[r.ID]
		if !ok && r.Pending == nil {
			out.Note = "Nothing was running."
			break
		}
		if ok && run.Cancel != nil {
			run.Cancel()
		}
		r.drop(now)
		r.log(now, "run cancelled by the owner")
		out.Note = "The current run is being stopped. The schedule stays."
	case "delete":
		if run, ok := m.active[r.ID]; ok && run.Cancel != nil {
			run.Cancel()
		}
		delete(m.active, r.ID)
		m.records = slices.DeleteFunc(m.records, func(x *record) bool { return x == r })
		out.ID, out.Note = r.ID, "Deleted."
		return out, m.save()
	default:
		return out, errors.New("op is list, create, update, pause, resume, run, cancel, place, delete or history")
	}
	r.Revision = rand.Text()
	if err := m.save(); err != nil {
		if a.Op == "create" { // the owner hears that it was not made
			m.records = slices.DeleteFunc(m.records, func(x *record) bool { return x == r })
		}
		return out, err
	}
	out.ID, out.Automations = r.ID, append(out.Automations, r.automation(now))
	return out, nil
}

// keepPlace keeps the place and level a schedule was made with when its chat is looked at
// again. Only the owner's "place" changes them.
func (r *record) keepPlace(t *Target) {
	if r.Session != "" {
		t.Location, t.Access = r.Location, r.Target.Access
	}
}

// bind ties a job to its chat as it is now, and records what a watched file looks like.
func (m *Manager) bind(r *record, session, owner, device string, h Runner) error {
	t, err := h.Inspect(session, r.Title+"\n"+r.Prompt+"\n"+r.Check)
	if err != nil {
		return err
	}
	if t.Owner != owner || t.Device != device {
		return ErrUnavailable
	}
	if r.Session != "" && !r.Target.same(t) {
		return errors.New("the chat or its project changed. Create a new schedule there")
	}
	r.keepPlace(&t)
	r.Target = t
	if p, isFile := strings.CutPrefix(r.On, "file:"); isFile {
		stamp, err := h.FileStamp(t, p)
		if err != nil {
			return err
		}
		r.Stamp, r.StampNew = stamp, ""
	}
	return nil
}

// sameTime reports whether two whens mean the same. "In 20 minutes" asked twice within a
// minute or two gives two instants, but the owner wants one reminder.
func sameTime(a, b string) bool {
	x, err := time.Parse(time.RFC3339, a)
	y, err2 := time.Parse(time.RFC3339, b)
	return a == b || err == nil && err2 == nil && x.Sub(y).Abs() < 2*time.Minute
}
