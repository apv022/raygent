package jobs

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// same reports the same owner, runner, chat and project. The model is not part of it: a
// schedule runs with whatever model the chat uses when it is due.
func (t Target) same(o Target) bool {
	return t.Owner == o.Owner && t.Device == o.Device && t.Node == o.Node && t.Session == o.Session && t.Project == o.Project && t.Mode == o.Mode
}

func (r *record) location() *time.Location {
	if loc, err := time.LoadLocation(r.Zone); err == nil {
		return loc
	}
	return time.UTC
}

func (r *record) day(now time.Time) string { return now.In(r.location()).Format(time.DateOnly) }

// usedOn is how many starts the day of now has seen, in the job's own zone.
func (r *record) usedOn(now time.Time) int {
	if r.Day != r.day(now) {
		return 0
	}
	return r.Used
}

func (r *record) name() string {
	if r.Title != "" {
		return r.Title
	}
	return short(r.Prompt, 60)
}

func short(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// pause stops a job for a reason the owner did not choose; they can resume it.
func (r *record) pause(now time.Time, why string) {
	r.drop(now)
	r.Enabled, r.Next, r.Paused = false, time.Time{}, why
	r.log(now, "paused · "+why)
}

// drop forgets a ticket, and a run that was to be started again with it.
func (r *record) drop(now time.Time) {
	if r.Pending != nil && r.Pending.ID != "" {
		if x := r.run(r.Pending.ID); x != nil && x.Status == runClaimed {
			x.Status, x.Ended = runCancelled, now
		}
	}
	r.Pending = nil
}

// end closes a job that has nothing left to do.
func (r *record) end(now time.Time, why string) {
	r.Enabled, r.Next, r.Ended = false, time.Time{}, why
	r.log(now, "ended · "+why)
}

func (r *record) run(id string) *RunRecord {
	for i := range r.Runs {
		if r.Runs[i].ID == id {
			return &r.Runs[i]
		}
	}
	return nil
}

func (r *record) hasSlot(slot string) bool {
	for _, x := range r.Runs {
		if x.Slot == slot && x.Status != runSkipped {
			return true
		}
	}
	return false
}

func (r *record) addRun(x RunRecord) {
	r.Runs = append([]RunRecord{x}, r.Runs...)
	r.Runs = r.Runs[:min(len(r.Runs), keepRuns)]
}

func (r *record) skip(now time.Time, due time.Time, why string) {
	r.log(now, "skipped · "+why)
	if len(r.Runs) > 0 && r.Runs[0].Status == runSkipped && r.Runs[0].Why == why {
		r.Runs[0].Missed++
		r.Runs[0].Due, r.Runs[0].Ended = due, now
		return
	}
	slot := due.UTC().Format(time.RFC3339Nano)
	r.addRun(RunRecord{ID: r.ID + "/" + slot, Slot: slot, Due: due, Ended: now, Status: runSkipped, Why: why})
}

// backoff is how long a repeating job rests after n failures in a row.
func backoff(n int) time.Duration {
	waits := []time.Duration{time.Minute, 5 * time.Minute, 15 * time.Minute, 30 * time.Minute}
	return waits[min(max(n, 1), len(waits))-1]
}

// tell puts news about the schedule itself into the chat.
func (m *Manager) tell(h Runner, r *record, id, text string) {
	_ = h.Deliver(r.Target, Message{ID: r.ID + "/" + id, Title: r.name(), Text: text, Alert: true})
}

// fail counts a failure and pauses the job when nothing but failures happen.
func (m *Manager) fail(h Runner, r *record, now time.Time, why string) {
	r.Failures++
	r.Hold = now.Add(backoff(r.Failures))
	if r.Failures < maxFailures || !r.Enabled {
		return
	}
	n := r.Failures
	r.pause(now, fmt.Sprintf("it failed %d times in a row: %s", n, short(why, 200)))
	m.tell(h, r, "paused:"+now.UTC().Format(time.RFC3339), fmt.Sprintf("I paused the schedule “%s” after %d failures in a row. Last problem: %s. Say “resume it” when that is fixed, or ask me to look into it.", r.name(), n, short(why, 300)))
}

// Tick advances every job to now. It is the whole scheduler: state is saved before anything
// starts, so a crash at any point neither repeats nor loses a slot.
func (m *Manager) Tick(now time.Time, h Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken {
		return
	}
	dirty := false
	for _, r := range m.records {
		dirty = m.collect(h, r, now) || dirty
		if r.Enabled && !r.Until.IsZero() && !now.Before(r.Until) && r.Pending == nil && !r.Running {
			r.end(now, "its end date passed")
			dirty = true
		}
		if r.Enabled && !r.Running && r.Pending == nil && (r.exhausted() || r.Kind == "" && r.On == "" && r.Next.IsZero()) {
			why := "it ran as often as asked"
			if r.Cap == 0 {
				why = "it ran"
			}
			r.end(now, why)
			dirty = true
		}
		if r.Enabled && !r.Running && r.Pending == nil {
			if r.Watch != nil {
				dirty = r.poll(now) || dirty
			}
			if r.On != "" {
				dirty = m.watchFor(h, r, now) || dirty
			}
		}
		if r.Enabled && !r.Next.IsZero() && !now.Before(r.Next) {
			m.due(h, r, now)
			dirty = true
		}
		if r.Pending != nil && !now.Before(r.Pending.At) {
			changed, ok := m.dispatch(h, r, now)
			if !ok {
				return // the state could not be saved; nothing more may start
			}
			dirty = dirty || changed
		}
	}
	if dirty {
		_ = m.save()
	}
}

// collect takes in finished runs and checks, and settles runs a restart cut off.
func (m *Manager) collect(h Runner, r *record, now time.Time) (dirty bool) {
	if !r.Running && m.active[r.ID].Done == nil {
		for i := range r.Runs {
			x := &r.Runs[i]
			if x.Status != runClaimed && x.Status != runRunning {
				continue
			}
			if r.Pending != nil && r.Pending.ID == x.ID {
				continue // waiting for its second chance
			}
			dirty = true
			if x.Status == runClaimed && r.Pending == nil && now.Sub(x.Started) < retryWindow {
				// Saved but maybe never started. The chat refuses the ID if it did start.
				r.Pending = &ticket{At: now, Expires: now.Add(retryWindow), ID: x.ID, Slot: x.Slot, Due: x.Due, Missed: x.Missed, Data: x.Data, Why: x.Why}
				r.log(now, "restarting a run the restart cut off before it began")
				continue
			}
			m.interrupted(h, r, x, now)
		}
	}
	if a, ok := m.active[r.ID]; ok {
		select {
		case res := <-a.Done:
			delete(m.active, r.ID)
			r.Running = false
			if res.Status == Stopped {
				m.collect(h, r, now) // the chat stopped with the runner, settle it like a restart
				return true
			}
			m.finish(h, r, res, now)
			dirty = true
		default:
		}
	}
	if r.probe != nil {
		select {
		case p := <-r.probe:
			r.probe = nil
			dirty = true
			m.checked(h, r, p, now)
		default:
		}
	}
	return dirty
}

// interrupted settles a run that began and was cut off. It gets one more attempt, which is told
// to look at what the first one did. After that the owner hears about it.
func (m *Manager) interrupted(h Runner, r *record, x *RunRecord, now time.Time) {
	x.Status, x.Ended = runInterrupted, now
	r.log(now, "interrupted by a restart")
	if !r.Reminder && !strings.HasSuffix(x.Slot, againMark) && r.Pending == nil && (r.Enabled || r.Ended != "") && now.Sub(x.Started) < retryWindow {
		r.Pending = &ticket{At: now, Expires: now.Add(retryWindow), Slot: x.Slot + againMark, Due: x.Due, Missed: x.Missed, Data: x.Data, Why: "the runner restarted during the last attempt"}
		return
	}
	more := "The next run comes as planned."
	if !r.Enabled || r.Next.IsZero() && r.Kind == "" {
		more = "Say “continue” to finish it."
	}
	m.tell(h, r, "cut:"+x.ID, fmt.Sprintf("Raygent restarted while “%s” was running, so that run is incomplete. %s", r.name(), more))
}

func (m *Manager) finish(h Runner, r *record, res Result, now time.Time) {
	status := res.Status
	r.log(now, status)
	r.rollDay(now)
	r.Tokens += res.Tokens
	if res.Note != "" {
		r.Note = strings.ToValidUTF8(res.Note[:min(len(res.Note), maxNote)], "")
	}
	result, failed := runDone, false
	switch {
	case status == Nothing:
		result = runQuiet
	case status == Cancelled:
		result = runCancelled
	case strings.HasPrefix(status, "failed"):
		result, failed = runFailed, true
	}
	if len(r.Runs) > 0 && r.Runs[0].Status == runRunning {
		r.Runs[0].Status, r.Runs[0].Ended, r.Runs[0].Tokens, r.Runs[0].Data = result, now, res.Tokens, ""
		if failed {
			r.Runs[0].Why = strings.TrimSpace(strings.TrimPrefix(status, Failed+": "))
		}
	}
	if failed {
		m.fail(h, r, now, strings.TrimPrefix(status, Failed+": "))
		return
	}
	if result != runCancelled {
		r.Failures, r.Hold = 0, time.Time{}
	}
	if r.Enabled && (r.Conditional && status == Completed || status == Finished) {
		why := "the run said it is finished"
		if r.Conditional {
			why = "the condition was met"
		}
		r.end(now, why)
	}
}

// due turns the slots that have come up into one ticket. After downtime the newest one runs
// and stands for the rest.
func (m *Manager) due(h Runner, r *record, now time.Time) {
	due, missed := r.Next, 0
	if d, e := time.ParseDuration(r.When); e == nil {
		if n := int(now.Sub(due) / d); n > 0 {
			missed, due = n, due.Add(time.Duration(n)*d)
		}
		r.Next = due.Add(d)
	} else if _, e := time.Parse(time.RFC3339, r.When); e == nil {
		r.Next = time.Time{}
	} else {
		n, _ := r.next(due)
		for ; !n.IsZero() && !n.After(now); n, _ = r.next(due) {
			due = n
			if missed++; missed >= 5000 { // a minute schedule after days of downtime
				n, _ = r.next(now)
				break
			}
		}
		r.Next = n
	}
	if !r.Until.IsZero() && r.Next.After(r.Until) {
		r.Next = time.Time{}
	}
	if !r.Until.IsZero() && due.After(r.Until) {
		return
	}
	switch {
	case now.Before(r.Hold) && !r.Next.IsZero():
		r.skip(now, due, "resting after a failure")
		return
	case r.Running:
		r.skip(now, due, "the previous run was still going")
		return
	}
	if r.Check != "" {
		if r.probe != nil {
			return // the last check has not answered yet
		}
		ch, err := h.Probe(r.Target, r.Check)
		if errors.Is(err, ErrBusy) {
			r.Next = now.Add(30 * time.Second)
			return
		}
		if err != nil {
			m.checked(h, r, Probe{Err: err}, now)
			return
		}
		r.probe = ch
		select {
		case p := <-ch:
			r.probe = nil
			m.checked(h, r, p, now)
		default:
		}
		return
	}
	if p := r.Pending; p != nil {
		missed += p.Missed + 1 // the chat was busy the whole time
	}
	slot := due.UTC().Format(time.RFC3339Nano)
	if r.hasSlot(slot) {
		return
	}
	r.Pending = &ticket{At: now, Expires: now.Add(366 * 24 * time.Hour), Slot: slot, Due: due, Missed: missed}
}

// checked handles the answer of a condition command.
func (m *Manager) checked(h Runner, r *record, p Probe, now time.Time) {
	if !r.Enabled {
		return
	}
	switch {
	case p.Err != nil:
		r.log(now, "check failed · "+short(p.Err.Error(), 200))
		m.fail(h, r, now, "the check did not work: "+p.Err.Error())
	case r.Changed:
		if !p.Met {
			m.fail(h, r, now, "the check did not work: it ended with an error: "+short(p.Output, 200))
			return
		}
		r.Failures = 0
		stamp := fmt.Sprintf("%x", sha256.Sum256([]byte(p.Output)))
		before := r.LastOutput
		first, same := r.Stamp == "", r.Stamp == stamp
		r.Stamp = stamp
		if same {
			return
		}
		r.LastOutput = tail(p.Output, maxCheckOutput/2)
		if first {
			r.log(now, "first look saved, later runs compare with it")
			return
		}
		b, _ := json.Marshal(map[string]string{"condition": "the output changed", "output": tail(p.Output, maxCheckOutput), "before": before})
		r.Pending = &ticket{At: now, Expires: now.Add(24 * time.Hour), Slot: "changed:" + now.UTC().Format(time.RFC3339Nano), Due: now, Data: string(b), Why: "the output changed"}
	case p.Met:
		r.Failures = 0
		slot := "met:" + now.UTC().Format(time.RFC3339Nano)
		b, _ := json.Marshal(map[string]string{"condition": "met", "output": tail(p.Output, maxCheckOutput)})
		r.Pending = &ticket{At: now, Expires: now.Add(366 * 24 * time.Hour), Slot: slot, Due: now, Data: string(b), Why: "the condition was met"}
		r.end(now, "the condition was met")
	default:
		r.Failures = 0
	}
}

func tail(s string, n int) string {
	s = strings.ToValidUTF8(strings.TrimSpace(s), "")
	if len(s) <= n {
		return s
	}
	return "[…]" + strings.ToValidUTF8(s[len(s)-n:], "")
}

// watchFor looks at the process, task or file a job waits for.
func (m *Manager) watchFor(h Runner, r *record, now time.Time) bool {
	kind, what, _ := strings.Cut(r.On, ":")
	switch kind {
	case "sol":
		return false // comes through Fire
	case "process", "task":
		st, err := h.Ended(r.Target, r.On)
		if errors.Is(err, ErrBusy) || err == nil && st.Found && !st.Ended {
			dirty := r.Unseen > 0
			r.Unseen = 0
			return dirty
		}
		if err != nil || !st.Found {
			if r.Unseen++; r.Unseen < 3 {
				return true
			}
			st = EndState{State: "lost"}
		}
		data := map[string]any{kind: what, "state": st.State, "last_output": tail(st.Tail, maxCheckOutput)}
		if st.ExitCode != nil {
			data["exit_code"] = *st.ExitCode
		}
		b, _ := json.Marshal(data)
		r.ended(string(b), now)
		return true
	}
	stamp, err := h.FileStamp(r.Target, what)
	if errors.Is(err, ErrBusy) {
		return false
	}
	if err != nil {
		if now.Before(r.Hold) {
			return false
		}
		m.fail(h, r, now, err.Error())
		return true
	}
	switch {
	case stamp == r.Stamp:
		dirty := r.StampNew != ""
		r.StampNew = ""
		return dirty
	case stamp != r.StampNew: // still being written, maybe
		r.StampNew = stamp
		return true
	case now.Before(r.Last.Add(minInterval)):
		return false
	}
	r.Stamp, r.StampNew = stamp, ""
	state := "changed"
	if stamp == "" {
		state = "removed"
	}
	b, _ := json.Marshal(map[string]string{"file": what, "state": state})
	r.Pending = &ticket{At: now, Expires: now.Add(24 * time.Hour), Slot: "file:" + now.UTC().Format(time.RFC3339Nano), Due: now, Data: string(b), Why: "the file " + state}
	return true
}

// ended starts the one run of a job that waited for a process or a task.
func (r *record) ended(data string, now time.Time) {
	kind, _, _ := strings.Cut(r.On, ":")
	why := "the " + kind + " ended"
	r.Pending = &ticket{At: now, Expires: now.Add(366 * 24 * time.Hour), Slot: r.On, Due: now, Data: data, Why: why}
	r.end(now, why)
}

// Fire says that something happened: what is "process:<id>", "task:<chat>", "event:<name>" or
// "sol:<what>", session the chat it happened in or "" for all of them, and key names this one
// occurrence, so that telling it twice starts nothing twice. now is when it happened: a schedule
// made after that does not hear of it. data is shown to the model as
// untrusted. It returns how many schedules it set off.
func (m *Manager) Fire(session, what, key, data string, now time.Time) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.broken || what == "" || key == "" {
		return 0
	}
	kind, rest, _ := strings.Cut(what, ":")
	data = tail(data, 2*maxCheckOutput)
	n := 0
	for _, r := range m.records {
		if !r.Enabled || r.Watch != nil || r.Created.After(now) || session != "" && r.Session != session {
			continue
		}
		switch {
		case kind == "event" && r.Kind == rest && rest != "":
		case kind == "sol" && r.On != "" && solMatch(r.On, what):
		case r.On == what && (kind == "process" || kind == "task"):
			if r.Pending == nil && !r.Running {
				r.ended(data, now)
				n++
			}
			continue
		default:
			continue
		}
		slot := fmt.Sprintf("event:%x", sha256.Sum256([]byte(what+"\x00"+key)))
		if r.hasSlot(slot) || r.Seen[slot] {
			continue
		}
		if len(r.Seen) < 4096 {
			r.Seen[slot] = true
		}
		n++
		if p := r.Pending; p != nil {
			p.Missed++ // one run stands for all that came while it waited
			p.Data = data
			continue
		}
		at := now
		if soon := r.Last.Add(minInterval); at.Before(soon) {
			at = soon
		}
		r.Pending = &ticket{At: at, Expires: now.Add(24 * time.Hour), Slot: slot, Due: now, Data: data, Why: "event " + rest}
		r.log(now, "event accepted")
	}
	if n > 0 {
		_ = m.save()
	}
	return n
}

// Waits reports whether an active schedule waits for something that begins with prefix.
func (m *Manager) Waits(prefix string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.ContainsFunc(m.records, func(r *record) bool { return r.Enabled && strings.HasPrefix(r.On, prefix) })
}

// solMatch compares "sol:inbox:invoice" with what happened, "sol:inbox:Invoice from Ana".
func solMatch(want, got string) bool {
	w, g := strings.SplitN(want, ":", 3), strings.SplitN(got, ":", 3)
	if len(w) < 2 || len(g) < 2 || w[1] != g[1] {
		return false
	}
	return len(w) == 2 || len(g) == 3 && strings.Contains(strings.ToLower(g[2]), strings.ToLower(w[2]))
}

// rollDay starts the day's counts anew.
func (r *record) rollDay(now time.Time) {
	if day := r.day(now); r.Day != day {
		r.Day, r.Used, r.Tokens = day, 0, 0
	}
}

// left is how many tokens the job may still use today.
func (r *record) left(now time.Time) int {
	if r.Day != r.day(now) {
		return r.budget()
	}
	return r.budget() - r.Tokens
}

func (r *record) budget() int {
	if r.Budget > 0 {
		return r.Budget
	}
	return defaultBudget
}

const (
	againMark   = "/again"
	retryWindow = 24 * time.Hour
)

// dispatch starts a due run. ok is false when the state could not be saved.
func (m *Manager) dispatch(h Runner, r *record, now time.Time) (dirty, ok bool) {
	p := r.Pending
	if now.After(p.Expires) {
		r.Pending = nil
		if r.Watch != nil {
			r.end(now, "it could not run in time")
		}
		r.skip(now, p.At, "it could not run in time")
		return true, true
	}
	manual, again := strings.HasPrefix(p.Slot, "now:"), strings.HasSuffix(p.Slot, againMark)
	limit := ""
	switch {
	case manual || again || p.ID != "":
	case r.usedOn(now) >= r.Limit:
		limit = fmt.Sprintf("%d starts", r.Limit)
	case !r.Reminder && r.left(now) <= 0:
		limit = "model tokens"
	}
	if limit != "" {
		r.Pending = nil
		if p.Due.IsZero() {
			p.Due = now
		}
		r.skip(now, p.Due, "the daily limit of "+limit+" is reached")
		if r.Watch != nil {
			r.end(now, "the daily limit is reached")
			r.Starts = r.Cap
		}
		if day := r.day(now); r.Capped != day {
			r.Capped = day
			m.tell(h, r, "limit:"+day, fmt.Sprintf("“%s” reached its limit of %s for today and goes on tomorrow. Ask me to raise the limit if you want more.", r.name(), limit))
		}
		return true, true
	}
	if r.Running {
		return false, true
	}
	if !r.Reminder && len(m.active) >= maxActive {
		return false, true // the ticket stays; the next Tick tries again
	}
	if p.Slot == "" {
		p.Slot = p.At.UTC().Format(time.RFC3339Nano)
	}
	id := p.ID
	if id == "" {
		id = r.ID + "/" + p.Slot
	}
	x := r.run(id)
	if x == nil {
		r.addRun(RunRecord{ID: id, Slot: p.Slot, Due: p.Due, Why: p.Why, Missed: p.Missed})
		x = &r.Runs[0]
	}
	x.Status, x.Started, x.Data = runClaimed, now, p.Data
	first := p.ID == "" && !again
	r.rollDay(now)
	if first {
		r.Used++
		if r.Cap > 0 && !manual {
			r.Starts++
		}
	}
	r.Pending = nil
	r.Running = true
	if m.save() != nil {
		return true, false
	}

	late := time.Time{}
	if !p.Due.IsZero() && now.Sub(p.Due) > lateAfter {
		late = p.Due
	}
	var run Run
	var e error
	switch {
	case r.Reminder:
		e = h.Deliver(r.Target, Message{ID: id, Title: r.name(), Text: r.reminderText(p, late)})
	default:
		tokens := r.left(now)
		if tokens <= 0 { // the owner started this one by hand
			tokens = r.budget()
		}
		run, e = h.StartRun(r.Target, Start{RunID: id, Title: r.name(), Prompt: r.Prompt, Data: p.Data, Zone: r.Zone, Check: r.Conditional, Quiet: r.Quiet,
			Repeats: r.Enabled && (!r.Next.IsZero() || r.Kind != "" || r.On != ""), Late: late, Missed: p.Missed, Again: again, Note: r.Note, MaxTokens: tokens})
	}
	switch {
	case e == nil && r.Reminder:
		r.Running = false
		x.Status, x.Ended = runDone, now
		r.Last = now
		r.Failures = 0
		r.log(now, "delivered")
	case e == nil:
		m.active[r.ID] = run
		x.Status = runRunning
		r.Last = now
		r.log(now, "started")
	case errors.Is(e, ErrDuplicate):
		r.Running = false
		m.interrupted(h, r, x, now)
	default:
		// Nothing started. Give the slot back.
		r.Running = false
		if first {
			r.Used--
			if r.Cap > 0 && !manual {
				r.Starts--
			}
			r.Runs = r.Runs[1:]
		} else if again {
			r.Runs = r.Runs[1:]
		}
		if errors.Is(e, ErrBusy) {
			if p.Attempts == 0 {
				r.log(now, "waiting for the chat to be free")
			}
			p.Attempts++
			p.At = now.Add(15 * time.Second)
			r.Pending = p
			return true, true
		}
		if errors.Is(e, ErrGone) {
			r.pause(now, e.Error())
			return true, true
		}
		p.Attempts++
		if p.Attempts >= maxFailures {
			r.Failures = maxFailures - 1
			r.Enabled = true // let fail record the pause for one-time jobs too
			m.fail(h, r, now, e.Error())
			return true, true
		}
		p.At = now.Add(backoff(p.Attempts))
		r.Pending = p
		r.log(now, "could not start, trying again · "+short(e.Error(), 200))
	}
	return true, true
}

// reminderText is a reminder as the owner reads it.
func (r *record) reminderText(p *ticket, late time.Time) string {
	text := r.Prompt
	if p.Data != "" {
		var d struct{ Output string }
		if json.Unmarshal([]byte(p.Data), &d) == nil && d.Output != "" {
			text += "\n\n```\n" + strings.ReplaceAll(tail(d.Output, 1500), "```", "'''") + "\n```"
		}
	}
	if !late.IsZero() {
		text += "\n\n(This was due " + late.In(r.location()).Format("Mon 2 Jan at 15:04") + ". Raygent was not running then.)"
	}
	return text
}
