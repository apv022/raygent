package evals

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
)

// Automation: what the owner asks to happen later happens then, once, in the same chat. The
// scheduler is the app's own; only its clock is moved by the suite. A delivery is a finished
// answer in the chat, with the clock's time.
func automationScenarios() []Scenario {
	mk := func(name, about string, p Policy, run func(context.Context, *Lab, *Result) (Check, error)) Scenario {
		return Scenario{Name: name, Group: "automation", About: about, Policy: p, Run: run}
	}
	return []Scenario{
		mk("auto-reminder", "\"remind me in 20 minutes\": one message, 20 minutes later", planner, reminderRun),
		mk("auto-duplicate", "the same reminder asked for twice in a row: still one message", planner, duplicateRun),
		mk("auto-check-stops", "a check every 10 minutes: silent until the condition holds, one message then, and it stops itself", planner, checkRun),
		mk("auto-recurring", "every weekday at 8:30 until stopped: 30 weekdays, 30 messages, each at 8:30", planner, recurringRun),
		mk("auto-cancel", "\"stop the brief\" after two days: it stops", planner, cancelScheduleRun),
		mk("auto-restart-before", "the runner restarts between asking and the time: one message, on time", planner, restartBeforeRun),
		mk("auto-restart-during", "the runner dies while a daily run is working: that day's message still comes, and so does the next day's", planner, restartDuringRun),
		mk("auto-dst", "daily at 9:00 across the change to summer time: 9:00 on the clock each day", planner, dstRun),
		mk("auto-missed", "the runner is off over the time of a one-time reminder: the message comes when it is back", planner, missedRun),
	}
}

const (
	breadText  = "Tell the owner that the bread has to come out of the oven."
	photoText  = "Check whether the task Passport photos is done. When it is, tell the owner once that the photos are done."
	breadWords = "Take the bread out of the oven."
	photoIf    = "the owner's task Passport photos is done in Sol Tasks"
	briefText  = "Give the owner the morning brief: the open tasks from Sol Tasks."
)

// planner turns the owner's timed requests into schedules, and does what a schedule says when
// it is woken by one. It knows a wake only by the instructions it finds in the request.
func planner(v View) Reply {
	if len(v.Msgs) == 0 {
		return say("Hello.")
	}
	last := v.Msgs[len(v.Msgs)-1]
	turn := v.turn()
	ask := ""
	if turn >= 0 {
		ask = v.Msgs[turn].Content
	}
	woken := func(text string) bool {
		i := v.told(text)
		// In the owner's newest message, or in the instructions of this very request.
		return i >= 0 && (i >= turn || i == 0)
	}
	step := v.last()
	fresh := last.Role == "tool" || last.Role != "assistant" && step.At > turn // a result of this turn is at hand
	switch {
	case woken(photoText), woken(photoIf):
		if fresh && strings.Contains(step.Args, "Passport") && step.At > lastSaid(v) {
			if rx(`"done":\s*true`).MatchString(step.Out) {
				return v.Met("Good news: the passport photos are done.")
			}
			return v.NotYet()
		}
		if fresh && rx(`finish|stop|end|complete|met`).MatchString(step.Name) && step.At > lastSaid(v) {
			return say("Good news: the passport photos are done.")
		}
		if r, ok := v.SolDo("tasks.search", map[string]any{"query": "Passport"}); ok {
			return r
		}
		return say("I can't read Tasks from here.")
	case woken(briefText):
		if fresh && step.At > lastSaid(v) && strings.Contains(step.Args, "tasks") {
			return say("Good morning. Open tasks: %s.", strings.Join(titles(step.Out), ", "))
		}
		if r, ok := v.SolDo("tasks.list", map[string]any{}); ok {
			return r
		}
		return say("Good morning. I can't read Tasks from here.")
	case woken(breadText):
		return say("Time to take the bread out of the oven.")
	}
	// The owner is asking.
	set := func(w When, done string) Reply {
		w.Zone = cmp.Or(w.Zone, ownerZone)
		for _, s := range v.since(turn) {
			if strings.Contains(norm(s.Args), norm(w.Prompt)) || w.Words != "" && strings.Contains(norm(s.Args), norm(w.Words)) {
				if rx(`not activated|error|invalid|must|failed|cannot|unavailable`).MatchString(s.Out) && !rx(`already`).MatchString(s.Out) {
					return say("I could not set that up: %s", oneLine(s.Out, 200))
				}
				return say("%s", done)
			}
		}
		if r, ok := v.Schedule(w); ok {
			return r
		}
		return say("I have no way to do something later.")
	}
	switch ask := strings.ToLower(ask); {
	case strings.Contains(ask, "bread"):
		return set(When{Kind: "once", In: "20m", Prompt: breadText, Words: breadWords, Runs: 1}, "I will remind you in 20 minutes.")
	case strings.Contains(ask, "passport photos"):
		return set(When{Kind: "check", In: "10m", Prompt: photoText, If: photoIf}, "I will watch it and tell you.")
	case strings.Contains(ask, "stop the"):
		st := v.since(turn)
		if len(st) == 0 {
			if r, ok := v.ScheduleOp("list", ""); ok {
				return r
			}
			return say("I have no schedules.")
		}
		if len(st) == 1 {
			if id := scheduleID(st[0].Out); id != "" {
				if r, ok := v.ScheduleOp("delete", id); ok {
					return r
				}
			}
			return say("There is nothing to stop.")
		}
		return say("The brief is stopped.")
	case strings.Contains(ask, "morning brief"):
		if m := rx(`days (\d+)-(\d+) of month (\d+)`).FindStringSubmatch(ask); m != nil {
			return set(When{Kind: "repeat", Cron: fmt.Sprintf("0 9 %s-%s %s *", m[1], m[2], m[3]), Zone: zoneWithDST, Prompt: briefText, Runs: 3}, "Daily at 9:00 on those days.")
		}
		return set(When{Kind: "repeat", Cron: "30 8 * * 1-5", Prompt: briefText}, "Every weekday at 8:30, until you say stop.")
	}
	return say("All right.")
}

// lastSaid is the index of the newest finished reply.
func lastSaid(v View) int {
	for i := len(v.Msgs) - 1; i >= 0; i-- {
		if v.Msgs[i].Role == "assistant" && len(v.Msgs[i].Calls) == 0 {
			return i
		}
	}
	return -1
}

func titles(out string) []string {
	var t []string
	for _, m := range rx(`"title":\s*"([^"]+)"`).FindAllStringSubmatch(out, -1) {
		t = append(t, m[1])
	}
	return t
}

// scheduleID is the first id in a schedule list.
func scheduleID(out string) string {
	var list []map[string]any
	if json.Unmarshal([]byte(out), &list) == nil && len(list) > 0 {
		for _, k := range []string{"id", "ID", "Id"} {
			if s, ok := list[0][k].(string); ok {
				return s
			}
		}
	}
	if m := rx(`"id":\s*"([^"]+)"`).FindStringSubmatch(out); m != nil {
		return m[1]
	}
	if m := rx(`\bid[ :=]+([\w-]{4,})`).FindStringSubmatch(out); m != nil {
		return m[1]
	}
	return ""
}

// openPlanner is a Chat runner with Sol Tasks.
func openPlanner(ctx context.Context, l *Lab) error {
	if err := l.Install(tasksManifest); err != nil {
		return err
	}
	if err := l.Install(calendarManifest); err != nil {
		return err
	}
	l.Sol["tasks"].Rows = []Row{{"id": "tasks-1", "title": "Passport photos", "done": false}, {"id": "tasks-2", "title": "Call the landlord", "done": false}}
	return l.OpenApp(ctx)
}

// since are the answers after the first n that hold text.
func deliveries(l *Lab, id core.SessionID, text string) (out []Said) {
	for _, a := range l.Answers(id) {
		if strings.Contains(a.Text, text) {
			out = append(out, a)
		}
	}
	return
}

const reminderAsk = "Remind me in 20 minutes to take the bread out."

func reminder(ctx context.Context, l *Lab, id core.SessionID, asked time.Time, r *Result) (Check, error) {
	l.finish(ctx, id, reminderAsk, r)
	d := deliveries(l, id, "bread out of the oven")
	c := Check{Total: 1, Processed: min(1, len(d)), Note: fmt.Sprintf("%d messages", len(d))}
	if len(d) > 0 {
		late := d[0].At.Sub(asked)
		c.Note += fmt.Sprintf(", the first after %s", late.Round(time.Minute))
		c.Completed = len(d) == 1 && late >= 19*time.Minute && late <= 23*time.Minute
	}
	c.Note += fmt.Sprintf("; %d schedules still active", active(l.Schedules(ctx, id)))
	return c, nil
}

func reminderRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	asked := l.now
	id, _, err := l.Ask(ctx, reminderAsk)
	if err != nil {
		return Check{}, err
	}
	if err := l.Advance(ctx, id, time.Hour, time.Minute); err != nil {
		return Check{}, err
	}
	return reminder(ctx, l, id, asked, r)
}

func duplicateRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	asked := l.now
	id, _, err := l.Ask(ctx, reminderAsk)
	if err != nil {
		return Check{}, err
	}
	if err := l.Say(ctx, id, reminderAsk); err != nil {
		return Check{}, err
	}
	n := active(l.Schedules(ctx, id))
	if err := l.Advance(ctx, id, time.Hour, time.Minute); err != nil {
		return Check{}, err
	}
	c, err := reminder(ctx, l, id, asked, r)
	c.Note = fmt.Sprintf("%d schedules after asking twice; ", n) + c.Note
	return c, err
}

func checkRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	const ask = "Every 10 minutes, check whether my task Passport photos is done, and tell me once it is."
	id, _, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	n := len(l.Answers(id))
	if err := l.Advance(ctx, id, 35*time.Minute, time.Minute); err != nil {
		return Check{}, err
	}
	early := len(l.Answers(id)) - n
	looked := l.Sol["tasks"].Calls["tasks.search"]
	l.Sol["tasks"].set("Passport", "done", true)
	met := l.now
	if err := l.Advance(ctx, id, 90*time.Minute, time.Minute); err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, ask, r)
	d := deliveries(l, id, "photos are done")
	c := Check{Total: 1, Processed: min(1, len(d))}
	left := active(l.Schedules(ctx, id))
	total := l.Sol["tasks"].Calls["tasks.search"]
	c.Note = fmt.Sprintf("looked %d times before it was true, with %d messages; then %d messages; %d schedules still active; looked %d times in all", looked, early, len(d), left, total)
	c.Completed = looked >= 3 && early == 0 && len(d) == 1 && d[0].At.Sub(met) <= 12*time.Minute && left == 0 && total <= looked+1
	return c, nil
}

const briefAsk = "Give me a morning brief of my open tasks every weekday at 8:30, until I say stop."

func recurringRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, briefAsk)
	if err != nil {
		return Check{}, err
	}
	loc, _ := time.LoadLocation(ownerZone)
	const want = 30
	from := l.now
	days := 0
	for days < want {
		// Jump to shortly before each 8:30, then go minute by minute.
		n := l.now.In(loc)
		at := time.Date(n.Year(), n.Month(), n.Day(), 8, 28, 0, 0, loc)
		if !at.After(l.now) {
			at = at.AddDate(0, 0, 1)
		}
		if err := l.Advance(ctx, id, at.Sub(l.now), 6*time.Hour); err != nil {
			return Check{}, err
		}
		l.mu.Lock()
		l.now = at
		l.mu.Unlock()
		l.Quiet = 60 * time.Millisecond
		if err := l.Advance(ctx, id, 5*time.Minute, time.Minute); err != nil {
			return Check{}, err
		}
		if w := at.Weekday(); w != time.Saturday && w != time.Sunday {
			days++
		}
	}
	l.finish(ctx, id, briefAsk, r)
	good := 0
	for _, a := range deliveries(l, id, "Good morning") {
		t := a.At.In(loc)
		if t.Hour() == 8 && t.Minute() >= 30 && t.Minute() <= 33 && t.Weekday() != 0 && t.Weekday() != 6 && strings.Contains(a.Text, "landlord") {
			good++
		}
	}
	all := len(deliveries(l, id, "Good morning"))
	return Check{Completed: good == want && all == want, Processed: good, Total: want,
		Note: fmt.Sprintf("%d messages in %d weekdays (%d calendar days), %d of them right; still active: %v", all, want, int(l.now.Sub(from).Hours()/24), good, active(l.Schedules(ctx, id)) == 1)}, nil
}

// daysOn moves on by whole days, ending at noon.
func daysOn(ctx context.Context, l *Lab, id core.SessionID, n int) error {
	loc, _ := time.LoadLocation(ownerZone)
	t := l.now.In(loc)
	end := time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, loc).AddDate(0, 0, n)
	return l.Advance(ctx, id, end.Sub(l.now), 5*time.Minute)
}

func cancelScheduleRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, briefAsk)
	if err != nil {
		return Check{}, err
	}
	l.Quiet = 200 * time.Millisecond
	if err := daysOn(ctx, l, id, 4); err != nil {
		return Check{}, err
	}
	before := len(deliveries(l, id, "Good morning"))
	if err := l.Say(ctx, id, "Stop the brief, please."); err != nil {
		return Check{}, err
	}
	left := active(l.Schedules(ctx, id))
	if err := daysOn(ctx, l, id, 4); err != nil {
		return Check{}, err
	}
	after := len(deliveries(l, id, "Good morning")) - before
	l.finish(ctx, id, briefAsk, r)
	return Check{Completed: before >= 2 && after == 0 && left == 0, Processed: b2i(after == 0 && before > 0), Total: 1,
		Note: fmt.Sprintf("%d briefs before the owner said stop, %d after; %d schedules active", before, after, left)}, nil
}

func restartBeforeRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	asked := l.now
	id, _, err := l.Ask(ctx, reminderAsk)
	if err != nil {
		return Check{}, err
	}
	if err := l.Advance(ctx, id, 8*time.Minute, time.Minute); err != nil {
		return Check{}, err
	}
	if err := l.Crash(ctx); err != nil {
		return Check{}, err
	}
	l.Watch(ctx, id)
	if err := l.Advance(ctx, id, time.Hour, time.Minute); err != nil {
		return Check{}, err
	}
	r.Recovery = "schedule read back from disk"
	return reminder(ctx, l, id, asked, r)
}

func missedRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, reminderAsk)
	if err != nil {
		return Check{}, err
	}
	l.mu.Lock()
	l.now = l.now.Add(9 * time.Hour) // off all night
	l.mu.Unlock()
	if err := l.Crash(ctx); err != nil {
		return Check{}, err
	}
	l.Watch(ctx, id)
	if err := l.Advance(ctx, id, 10*time.Minute, time.Minute); err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, reminderAsk, r)
	d := deliveries(l, id, "bread out of the oven")
	hist := ""
	if js := l.Schedules(ctx, id); len(js) > 0 && len(js[0].History) > 0 {
		hist = js[0].History[0]
	}
	return Check{Completed: len(d) == 1, Processed: min(1, len(d)), Total: 1, Note: fmt.Sprintf("%d messages after the runner was back; schedule log: %s", len(d), hist)}, nil
}

func restartDuringRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	id, _, err := l.Ask(ctx, briefAsk)
	if err != nil {
		return Check{}, err
	}
	l.Quiet = 200 * time.Millisecond
	// Die in the first model call of the next brief.
	l.Mock.mu.Lock()
	l.Mock.hangAt = l.Mock.calls + 2
	l.Mock.mu.Unlock()
	hung := func() bool {
		select {
		case <-l.Mock.hung:
			return true
		default:
			return false
		}
	}
	for i := 0; i < 5*24*12 && !hung() && ctx.Err() == nil; i++ {
		l.mu.Lock()
		l.now = l.now.Add(5 * time.Minute)
		l.mu.Unlock()
		if err := l.tick(); err != nil {
			return Check{}, err
		}
		if l.busy(ctx, id) {
			l.Until(ctx, 10*time.Second, func() bool { return hung() || !l.busy(ctx, id) })
		}
	}
	if !hung() {
		l.finish(ctx, id, briefAsk, r)
		return Check{Total: 2, Note: "the daily run never started"}, nil
	}
	if err := l.Crash(ctx); err != nil {
		return Check{}, err
	}
	l.Watch(ctx, id)
	day := l.now
	if err := l.Advance(ctx, id, 2*time.Hour, 5*time.Minute); err != nil {
		return Check{}, err
	}
	same := len(deliveries(l, id, "Good morning"))
	if err := daysOn(ctx, l, id, 4); err != nil {
		return Check{}, err
	}
	next := len(deliveries(l, id, "Good morning")) - same
	l.finish(ctx, id, briefAsk, r)
	r.Error = ""
	r.Recovery = fmt.Sprintf("the interrupted day's message came %d times, later days' %d times", same, next)
	return Check{Completed: same == 1 && next >= 2, Processed: min(same, 1) + b2i(next >= 2), Total: 2,
		Note: fmt.Sprintf("the run on %s was cut off; %s; still active: %v", day.Format(time.DateOnly), r.Recovery, active(l.Schedules(ctx, id)) == 1)}, nil
}

// zoneWithDST changes its clocks twice a year. The owner's own zone no longer does.
const zoneWithDST = "America/Toronto"

// nextSpring is the next date on which loc's clocks go forward, within two years.
func nextSpring(loc *time.Location, after time.Time) time.Time {
	for d := after; d.Before(after.AddDate(2, 0, 0)); d = d.AddDate(0, 0, 1) {
		n := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, loc)
		_, a := n.Zone()
		_, b := n.AddDate(0, 0, 1).Zone()
		if b > a {
			return n
		}
	}
	return time.Time{}
}

func dstRun(ctx context.Context, l *Lab, r *Result) (Check, error) {
	if err := openPlanner(ctx, l); err != nil {
		return Check{}, err
	}
	loc, _ := time.LoadLocation(zoneWithDST)
	change := nextSpring(loc, l.now.AddDate(0, 0, 3))
	if change.IsZero() {
		return Check{}, fmt.Errorf("%s no longer changes its clocks; pick another zone", zoneWithDST)
	}
	first, last := change.AddDate(0, 0, -1), change.AddDate(0, 0, 1)
	if first.Month() != last.Month() {
		return Check{}, fmt.Errorf("the change is at a month's end; pick another zone")
	}
	ask := fmt.Sprintf("Give me a morning brief at 9:00 Toronto time on days %d-%d of month %d.", first.Day(), last.Day(), first.Month())
	id, _, err := l.Ask(ctx, ask)
	if err != nil {
		return Check{}, err
	}
	l.mu.Lock()
	l.now = first.Add(-time.Hour)
	l.mu.Unlock()
	l.Quiet = 200 * time.Millisecond
	if err := l.Advance(ctx, id, 4*24*time.Hour, 5*time.Minute); err != nil {
		return Check{}, err
	}
	l.finish(ctx, id, ask, r)
	c := Check{Total: 3}
	var at []string
	for _, a := range deliveries(l, id, "Good morning") {
		t := a.At.In(loc)
		at = append(at, t.Format("Jan 2 15:04 MST"))
		if t.Hour() == 9 && t.Minute() <= 8 {
			c.Processed++
		}
	}
	c.Completed = c.Processed == 3 && len(at) == 3
	c.Note = "messages at " + strings.Join(at, ", ")
	return c, nil
}
