package fakecore

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
)

// Schedules of the demo: the real scheduler over a temporary folder, with runs that finish at
// once and report into their chat. Time passes only while a request is answered.

type demoRunner struct {
	c   *Core
	now time.Time
}

func (d demoRunner) Inspect(session, _ string) (jobs.Target, error) {
	s, err := d.c.Session(context.Background(), core.SessionID(session))
	if err != nil {
		return jobs.Target{}, errors.New("that chat is not on this runner")
	}
	return jobs.Target{Owner: "me", Device: "laptop", Node: d.c.node, Session: session, Project: s.Project, Mode: string(s.Mode), Model: "alpha-large", Location: string(cmp.Or(s.Location, core.OnHost)), Access: string(cmp.Or(s.Access, core.AccessFull))}, nil
}

func (d demoRunner) StartRun(t jobs.Target, st jobs.Start) (jobs.Run, error) {
	res := jobs.Result{Status: jobs.Completed}
	if strings.Contains(st.Prompt, "backup") && time.Since(d.now) < 30*time.Hour && time.Since(d.now) > time.Hour {
		res.Status = jobs.Failed
	}
	done := make(chan jobs.Result, 1)
	done <- res
	if time.Since(d.now) < time.Hour {
		_ = d.Deliver(t, jobs.Message{ID: "schedule:" + st.RunID, Title: st.Title, Text: "Nothing needs you today."})
	}
	return jobs.Run{Done: done}, nil
}

func (d demoRunner) Deliver(t jobs.Target, m jobs.Message) error {
	d.c.mu.Lock()
	defer d.c.mu.Unlock()
	if s := d.c.sessions[core.SessionID(t.Session)]; s != nil && time.Since(d.now) < time.Hour {
		d.c.emit(s, core.Event{Type: core.EvNotice, Notice: &core.Notice{ID: m.ID, Kind: "schedule", Title: m.Title, Text: m.Text}})
	}
	return nil
}

func (demoRunner) Probe(jobs.Target, string) (<-chan jobs.Probe, error) {
	p := make(chan jobs.Probe, 1)
	p <- jobs.Probe{Output: "not yet"}
	return p, nil
}

func (demoRunner) Ended(jobs.Target, string) (jobs.EndState, error) {
	return jobs.EndState{Found: true, State: "running"}, nil
}
func (demoRunner) FileStamp(jobs.Target, string) (string, error) { return "1", nil }

var _ core.Automator = (*Core)(nil)

// Automations implements core.Automator.
func (c *Core) Automations(ctx context.Context, a jobs.Action) (jobs.Automations, error) {
	if c.jobs == nil {
		return jobs.Automations{}, jobs.ErrUnavailable
	}
	now := c.clock()
	r := demoRunner{c, now}
	if a.Spec != nil && a.Spec.Zone == "" {
		a.Spec.Zone = "UTC"
	}
	out, err := c.jobs.Do(a, "me", "laptop", r, now)
	if err != nil || a.Op != "run" {
		return out, err
	}
	c.jobs.Tick(now, r) // starts it
	c.jobs.Tick(now, r) // and takes its result
	note := out.Note
	out, err = c.jobs.Do(jobs.Action{Op: "history", ID: a.ID}, "me", "laptop", r, now)
	out.Note = note
	return out, err
}

// seedJobs makes a few schedules three days ago and lets those days pass.
func (c *Core) seedJobs(second core.SessionID) {
	c.mu.Lock()
	var first core.SessionID
	for id, s := range c.sessions {
		if s.info.Title == "Which 2 TB drive should I buy for the home server?" {
			first = id
		}
	}
	c.mu.Unlock()
	now := c.clock()
	t := now.Add(-73 * time.Hour)
	add := func(id core.SessionID, s jobs.Spec) string {
		s.Zone = "UTC"
		out, err := c.jobs.Do(jobs.Action{Op: "create", Session: string(id), Spec: &s}, "me", "laptop", demoRunner{c, t}, t)
		if err != nil {
			panic("demo schedule: " + err.Error())
		}
		return out.ID
	}
	add(first, jobs.Spec{Kind: "work", Title: "Morning summary", Text: "Summarise what changed in my projects since yesterday and what needs me today.", Cron: "0 7 * * *"})
	add(second, jobs.Spec{Kind: "work", Title: "Backup check", Text: "Check that last night's backup finished and tell me only if it didn't.", Cron: "30 6 * * *"})
	kit := add(second, jobs.Spec{Kind: "work", Title: "New kit release", Text: "Look for a new release of the kit and list what changed.", Every: "24 hours"})
	add(second, jobs.Spec{Kind: "reminder", Text: "Renew the library card", At: now.Add(46 * time.Hour).Format(time.RFC3339)})
	for ; t.Before(now); t = t.Add(30 * time.Minute) {
		c.jobs.Tick(t, demoRunner{c, t})
	}
	_, _ = c.jobs.Do(jobs.Action{Op: "pause", ID: kit}, "me", "laptop", demoRunner{c, now}, now)
}

var demoModels = []string{"alpha-large", "alpha-mini", "alpha-coder-2026-12"}

// ChatControl implements core.ChatController: the demo only remembers the choice.
func (c *Core) ChatControl(_ context.Context, id core.SessionID, op, name string) (core.ChatResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sessions[id]
	if !ok {
		return core.ChatResult{}, ErrNotFound
	}
	out := core.ChatResult{Models: demoModels, Efforts: []string{"low", "medium", "high"}}
	switch op {
	case "model":
		if name != "" {
			s.info.ModelOverride, out.Changed = name, true
		}
	case "effort":
		if _, e, ok := cut2(name); ok {
			s.info.ReasoningEffort, out.Changed = e, true
			if e == "default" {
				s.info.ReasoningEffort = ""
			}
		}
	case "compress":
		out.Changed, out.Notice = true, "Context compressed. Original chat history retained."
	}
	out.Current, out.Effort = s.info.ModelOverride, s.info.ReasoningEffort
	if out.Current == "" {
		out.Current = demoModels[0]
	}
	return out, nil
}

func cut2(s string) (string, string, bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ' ' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}
