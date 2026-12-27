package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/tools"
)

// Schedules is installed only by the runner that owns the scheduler. No client or model
// argument can select an owner, a runner, an access level or a mount.
type Schedules struct {
	Manager *jobs.Manager
	Host    jobs.Runner
}

// scheduleTool is how the model sets reminders and automations. It is offered per turn, so
// older conversations have it too. No delegate, dispatched child or scheduled turn gets it:
// a schedule can never make more schedules.
type scheduleTool struct {
	s    *session
	task *task
}

func (s *session) scheduleToolLocked(t *task) tools.Tool {
	i := s.info
	if s.a.schedules == nil || s.task != t || i.Origin != OriginClient || i.Parent != "" || i.ChatParent != "" || i.Archived || s.deleting || i.Mode != ModeChat && i.Project == "" {
		return nil
	}
	if t.job != nil {
		return scheduleDone{s, t}
	}
	return scheduleTool{s, t}
}

// callTool finds the tool a model call names, among everything offered in this turn.
func (s *session) callTool(t *task, name string) tools.Tool {
	switch name {
	case "current_time", "offer", keepSkill, "schedule", "schedule_done":
		s.mu.Lock()
		defer s.mu.Unlock()
		switch name {
		case "current_time":
			if s.hasClock(t) {
				return clockTool{s.a.now}
			}
			return nil
		case "offer":
			return s.offerToolLocked(t)
		case keepSkill:
			return s.keepToolLocked()
		}
		if x := s.scheduleToolLocked(t); x != nil && x.Def().Name == name {
			return x
		}
		return nil
	}
	if t := s.tool(name); t != nil {
		return t
	}
	s.tmu.RLock()
	offered := len(s.defs) > 0
	s.tmu.RUnlock()
	if offered {
		for _, x := range s.engineTools() {
			if x.Def().Name == name {
				return x
			}
		}
	}
	return nil
}

func (scheduleTool) Def() llm.Tool {
	return llm.Tool{Name: "schedule", Description: `Reminders and automations that report in this chat. Use it when the owner asks for something later, repeatedly, or when something happens. Do it right away, then confirm in one line with the weekday, date and time from the result.
kind reminder: text appears in this chat at the time, no model runs. "Remind me at 5 to call Sam": kind reminder, at "17:00", text "Call Sam".
kind work: you run text as instructions in this chat then, with this chat's tools and access. Write text so it stands alone: what to do, where, what to report. quiet true when the owner wants to hear only if there is something to say.
Give exactly one trigger: at, in, every, cron, when, when_changed, when_ask or on. Prefer when or when_changed with a small command over when_ask: a command costs nothing, when_ask runs you at every check. "When that build ends, run the tests": on "process:ID", kind work.
list shows ids and all chats' schedules in Chat. Update the one that exists instead of adding a second. No secrets in text or commands. A schedule repeats until cancelled unless runs or until is set.`,
		Parameters: json.RawMessage(`{"type":"object","additionalProperties":false,"properties":{
 "action":{"type":"string","enum":["create","list","update","pause","resume","run","cancel","delete","history"],"description":"run: start it now as well. cancel: stop the run in progress, the schedule stays. delete: remove the schedule."},
 "id":{"type":"string","description":"From list, or the exact title. Needed for everything but create and list."},
 "kind":{"type":"string","enum":["reminder","work"]},
 "title":{"type":"string","description":"2 to 6 words"},
 "text":{"type":"string","description":"The reminder's words, or the instructions for work"},
 "at":{"type":"string","description":"Once: \"17:00\", \"tomorrow at 9\", \"friday 17:30\", \"2027-01-05 08:00\" or RFC3339"},
 "in":{"type":"string","description":"Once after a while: \"20 minutes\""},
 "every":{"type":"string","description":"\"15 minutes\", \"day at 7:30\", \"weekday at 8\", \"monday and friday at 10\", \"month on the 1st at 9\""},
 "cron":{"type":"string","description":"Five fields, only if every cannot say it"},
 "when":{"type":"string","description":"Shell command, checked until it exits 0. Then the reminder or work happens once."},
 "when_changed":{"type":"string","description":"Shell command. Each time its output differs from the last look, the reminder or work happens."},
 "when_ask":{"type":"string","description":"A condition only you can judge. You check it each time and stay quiet until it is met, then do text once."},
 "on":{"type":"string","description":"\"process:ID\" or \"process\" when a background command here ends, \"task\" when this chat's Coder task ends, \"file:PATH\" each time a file changes, \"sol:answer\" when the owner answers a request in the Sol inbox, \"sol:person\" when a Sol contact changes, \"event:NAME\" for an outside producer"},
 "check_every":{"type":"string","description":"How often to look for the when fields, as every. Default 5 minutes."},
 "zone":{"type":"string","description":"IANA zone if not the owner's current one"},
 "until":{"type":"string","description":"Last moment, as at"},
 "runs":{"type":"integer","description":"Stop after this many runs"},
 "per_day":{"type":"integer","description":"Most runs a day, default 288"},
 "tokens_per_day":{"type":"integer","description":"Most model tokens a day, default 4000000"},
 "quiet":{"type":"boolean"}
 },"required":["action"]}`)}
}

type scheduleArgs struct {
	Action string `json:"action"`
	ID     string `json:"id"`
	jobs.Spec
}

func (x scheduleTool) Prepare(ts *tools.Session, args string) (*tools.Prepared, error) {
	var in scheduleArgs
	dec := json.NewDecoder(strings.NewReader(args))
	dec.DisallowUnknownFields()
	if len(args) > 16384 {
		return nil, errors.New("too long for a schedule")
	}
	if err := dec.Decode(&in); err != nil || dec.Decode(new(any)) != io.EOF {
		return nil, fmt.Errorf("invalid schedule fields: %v", err)
	}
	a, svc := x.s.a, x.s.a.schedules
	x.s.mu.Lock()
	chat, zone := x.s.info.Mode == ModeChat, x.s.zone
	x.s.mu.Unlock()
	target, err := svc.Host.Inspect(ts.ID, "")
	if err != nil {
		return nil, err
	}
	do := func(act jobs.Action) (jobs.Automations, error) {
		return svc.Manager.Do(act, target.Owner, target.Device, svc.Host, time.Now())
	}
	p := &tools.Prepared{NoRule: "the runner's own schedules, no tool grants", Effect: tools.EffectNotes}
	act := jobs.Action{Op: in.Action, ID: in.ID, Session: ts.ID}

	if in.Action == "create" || in.Action == "update" {
		if in.Zone == "" && in.Action == "create" {
			if in.Zone = zone; zone == "" {
				if in.Zone = runnerZone(); in.Zone == "" {
					in.Zone = "UTC"
				}
			}
		}
		if err := x.resolveOn(&in.Spec); err != nil {
			return nil, err
		}
		spec := in.Spec
		act.Spec = &spec
	}
	var job jobs.Automation
	switch in.Action {
	case "create":
		if err := in.Spec.Check(time.Now()); err != nil {
			return nil, err
		}
	case "list":
		if chat {
			act.Session = ""
		}
		p.Effect = tools.EffectRead
	default:
		all, err := do(jobs.Action{Op: "list"})
		if err != nil {
			return nil, err
		}
		if job, err = findSchedule(all.Automations, in.ID, ts.ID, chat); err != nil {
			return nil, err
		}
		if in.Action == "update" && job.Session != ts.ID {
			return nil, errors.New("that schedule belongs to another chat. Change it there, or delete it and make a new one here")
		}
		if in.Action == "update" && job.Location == string(OnHost) && x.s.location() != OnHost {
			// What works in a container now must not write what Host will run.
			return nil, errors.New("that schedule runs in Host and this chat now works in Podman, so nothing was changed. The owner can edit it under Schedules, move it here with \"Use the chat's\", or move this chat back to Host")
		}
		act.ID = job.ID
		if in.Action == "history" {
			p.Effect = tools.EffectRead
		}
	}
	command := in.When + in.WhenChanged
	if command != "" {
		if err := x.s.checkCommand(command); err != nil {
			return nil, err
		}
	}
	// Notes stay notes. What will run tools later is a change, said in one summary.
	work := in.Kind == "work" || in.WhenAsk != "" || command != "" || in.Kind == "" && job.Kind == "work"
	switch in.Action {
	case "create", "update", "resume", "run":
		if work {
			p.Effect = tools.EffectChange
			p.ConfirmOnce = scheduleSummary(in, job, target)
		}
	}
	p.Run = func(ctx context.Context) tools.Result {
		if ctx.Err() != nil {
			return tools.Result{IsError: true, Output: "Cancelled. Nothing was changed."}
		}
		out, err := do(act)
		if err != nil {
			return tools.Result{IsError: true, Output: "Nothing was changed: " + err.Error()}
		}
		return tools.Result{Output: a.scheduleReport(in.Action, ts.ID, out)}
	}
	return p, nil
}

// resolveOn fills in "process" and "task" when only one can be meant.
func (x scheduleTool) resolveOn(spec *jobs.Spec) error {
	x.s.mu.Lock()
	id, processes := x.s.info.ID, slices.Clone(x.s.info.Processes)
	x.s.mu.Unlock()
	switch strings.TrimSuffix(strings.TrimSpace(spec.On), ":") {
	case "process":
		var running []string
		for _, p := range processes {
			if p.State == "running" {
				running = append(running, p.ID)
			}
		}
		if len(running) != 1 {
			return fmt.Errorf("%d background processes are running here, name one: process:ID", len(running))
		}
		spec.On = "process:" + running[0]
	case "task":
		child := x.s.a.linkedCoder(id)
		if child == nil {
			return errors.New("this chat has no Coder task to wait for")
		}
		spec.On = "task:" + string(child.ID)
	}
	if spec.On == "task:"+string(id) {
		return errors.New("that is this chat itself")
	}
	if p, ok := strings.CutPrefix(spec.On, "process:"); ok && !slices.ContainsFunc(processes, func(i ProcessInfo) bool { return i.ID == p }) {
		return errors.New("this chat has no background process with that id. Start the command in the background first, then schedule on its id")
	}
	return nil
}

func findSchedule(all []jobs.Automation, id, here string, chat bool) (jobs.Automation, error) {
	var hits []jobs.Automation
	id = strings.TrimSpace(id)
	for _, j := range all {
		if j.Session != here && !chat {
			continue
		}
		if j.ID == id && id != "" {
			return j, nil
		}
		if id != "" && strings.EqualFold(j.Title, id) {
			hits = append(hits, j)
		}
	}
	if len(hits) != 1 {
		return jobs.Automation{}, errors.New("give the id of one schedule. Call schedule with action list to see them")
	}
	return hits[0], nil
}

// scheduleSummary is what the owner reads when a schedule that will run tools needs a yes.
func scheduleSummary(in scheduleArgs, job jobs.Automation, target jobs.Target) string {
	when, text := job.Trigger.Label, job.Text
	if d, err := in.Spec.Describe(time.Now()); err == nil {
		when = d
	}
	if in.Text != "" {
		text = in.Text
	}
	if in.WhenAsk != "" {
		text = strings.TrimSpace("check: " + in.WhenAsk + ". " + text)
	}
	b := fmt.Sprintf("%s a schedule on %s: %s. ", map[string]string{"create": "Set up", "update": "Change", "resume": "Resume", "run": "Run now"}[in.Action], target.Node, when)
	if in.Kind == "reminder" {
		b += "It only shows a message: "
	} else {
		b += fmt.Sprintf("It runs in this chat with its tools, %s, and uses your model. It does: ", schedulePlace(target.Location, target.Access))
	}
	b += fmt.Sprintf("%q", oneLine(text, 600))
	if in.Runs > 0 {
		b += fmt.Sprintf(". It stops after %d runs", in.Runs)
	}
	return b + ". You can pause or delete it at any time."
}

// schedulePlace says where a schedule's runs work and how freely.
func schedulePlace(at, level string) string {
	return fmt.Sprintf("in %s with %s", LocationLabels[Location(at)], AccessLabels[AccessMode(level)])
}

// scheduleReport is the tool's answer: short, with times the way the owner reads them.
func (a *Agent) scheduleReport(action, here string, out jobs.Automations) string {
	var b strings.Builder
	if out.Note != "" {
		b.WriteString(out.Note + "\n")
	}
	for _, j := range out.Automations {
		if action == "list" && j.State == "done" && j.Last != nil && j.Last.Ended != nil && time.Since(*j.Last.Ended) > 48*time.Hour {
			continue
		}
		loc, err := time.LoadLocation(j.Trigger.Zone)
		if err != nil {
			loc = time.UTC
		}
		show := func(t *time.Time) string { return t.In(loc).Format("Monday 2 January 2006 15:04") }
		fmt.Fprintf(&b, "id %s, %s, %s: %q, %s (%s)", j.ID, j.State, j.Kind, j.Title, j.Trigger.Label, j.Trigger.Zone)
		if j.Reason != "" {
			b.WriteString(", because " + j.Reason)
		}
		if j.Next != nil && j.State != "paused" && j.State != "done" {
			b.WriteString(", next " + show(j.Next))
		}
		if j.Kind == "work" && j.Location != "" {
			b.WriteString(", runs " + schedulePlace(j.Location, j.Access))
		}
		if j.Until != nil {
			b.WriteString(", until " + show(j.Until))
		}
		if j.Last != nil {
			b.WriteString(", last run " + j.Last.Status)
			if j.Last.Ended != nil {
				b.WriteString(" " + show(j.Last.Ended))
			}
		}
		if j.Session != here {
			title := "another chat"
			if s, err := a.owned(SessionID(j.Session)); err == nil {
				if t := s.snapshot().Title; t != "" {
					title = fmt.Sprintf("the chat %q", t)
				}
			}
			b.WriteString(", reports in " + title)
		}
		if action != "list" && action != "delete" {
			b.WriteString("\nWhat it does: " + oneLine(j.Text, 1000))
		}
		b.WriteByte('\n')
		if action == "history" {
			for _, r := range out.Runs {
				b.WriteString("- " + r.Status)
				if r.Due != nil {
					b.WriteString(", due " + show(r.Due))
				}
				if r.Ended != nil {
					b.WriteString(", ended " + show(r.Ended))
				}
				if r.Why != "" {
					b.WriteString(", " + r.Why)
				}
				if r.Missed > 0 {
					fmt.Fprintf(&b, ", stands for %d missed", r.Missed)
				}
				b.WriteByte('\n')
			}
			if len(out.Runs) == 0 {
				b.WriteString("It has not run yet.\n")
			}
		}
	}
	if b.Len() == 0 {
		return "Nothing is scheduled."
	}
	return strings.TrimSpace(b.String())
}

// scheduleDone lets a scheduled run end quietly, end its schedule, or leave word for the next.
type scheduleDone struct {
	s    *session
	task *task
}

func (d scheduleDone) results() []string {
	out := []string{"report"}
	if d.task.job.quiet || d.task.job.check {
		out = append(out, "nothing")
	}
	if d.task.job.repeats && !d.task.job.check {
		out = append(out, "stop")
	}
	return out
}

func (d scheduleDone) Def() llm.Tool {
	enum, _ := json.Marshal(d.results())
	return llm.Tool{Name: "schedule_done", Description: "About this scheduled run. nothing: end it now without a message, because the condition is not met or there is nothing to report. stop: the purpose of the schedule is fulfilled, this is its last run. report: only save the note. After stop and report write the final answer as usual. note: what the next run has to know, such as the values you saw, so it can tell what changed.",
		Parameters: json.RawMessage(`{"type":"object","properties":{"result":{"type":"string","enum":` + string(enum) + `},"note":{"type":"string"}},"required":["result"],"additionalProperties":false}`)}
}

func (d scheduleDone) Prepare(_ *tools.Session, args string) (*tools.Prepared, error) {
	var in struct{ Result, Note string }
	if json.Unmarshal([]byte(args), &in) != nil || !slices.Contains(d.results(), in.Result) {
		return nil, errors.New("that result is not available in this run")
	}
	return &tools.Prepared{Effect: tools.EffectRead, NoRule: "this run's own outcome", Run: func(context.Context) tools.Result {
		d.s.mu.Lock()
		defer d.s.mu.Unlock()
		job := d.task.job
		if in.Note != "" {
			job.note = d.s.a.red.String(in.Note)
		}
		switch in.Result {
		case "nothing":
			job.nothing = true
			return tools.Result{Output: "Ended quietly."}
		case "stop":
			job.stop = true
			return tools.Result{Output: "This schedule ends with this run. Now write the final report."}
		}
		return tools.Result{Output: "Saved for the next run. Now write the report."}
	}}, nil
}
