package fakecore

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
)

// Schedules of the demo, kept in memory. A run started by hand reports into its chat as a
// notice; nothing starts by the clock.

func note(t time.Time, s string) string { return t.UTC().Format(time.RFC3339) + " · " + s }

func (c *Core) seedJobs(second core.SessionID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var first core.SessionID
	for id, s := range c.sessions {
		if s.info.Title == "Which 2 TB drive should I buy for the home server?" {
			first = id
		}
	}
	now := c.clock()
	seven := time.Date(now.Year(), now.Month(), now.Day()+1, 7, 0, 0, 0, now.Location())
	add := func(id core.SessionID, j jobs.Job) {
		c.jobN++
		j.ID, j.Revision = fmt.Sprintf("job%d", c.jobN), fmt.Sprintf("r%d", c.jobN)
		j.Session, j.Node, j.Zone, j.Model = string(id), c.node, "UTC", "alpha-large"
		c.jobs = append(c.jobs, j)
	}
	add(first, jobs.Job{Prompt: "Summarise what changed in my projects since yesterday and what needs me today.", When: "0 7 * * 1-5", Limit: 1, Enabled: true, Next: seven,
		History: []string{note(now.Add(-17*time.Hour), "completed"), note(now.Add(-17*time.Hour), "started"), note(now.Add(-41*time.Hour), "completed"), note(now.Add(-65*time.Hour), "missed · overlap or outside grace")}})
	add(second, jobs.Job{Prompt: "Check that last night's backup finished and tell me only if it didn't.", When: "30 6 * * *", Limit: 1, Enabled: true, Next: seven.Add(-30 * time.Minute),
		History: []string{note(now.Add(-18*time.Hour), "failed · the backup disk was not mounted"), note(now.Add(-42*time.Hour), "completed")}})
	add(second, jobs.Job{Prompt: "Look for a new release of the kit and list what changed.", When: "0 18 * * 0", Limit: 1,
		History: []string{note(now.Add(-70*time.Hour), "pause"), note(now.Add(-150*time.Hour), "completed")}})
}

// Jobs answers the page's schedule requests.
func (c *Core) Jobs(_ context.Context, q jobs.Request) (jobs.View, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	i := slices.IndexFunc(c.jobs, func(j jobs.Job) bool { return j.ID == q.ID })
	if q.Op != "list" && q.Op != "create" && i < 0 {
		return jobs.View{}, jobs.ErrUnavailable
	}
	if q.Op != "list" && q.Op != "create" && q.Revision != "" && q.Revision != c.jobs[i].Revision {
		return jobs.View{}, errors.New("changed elsewhere")
	}
	stamp := func(j *jobs.Job, s string) {
		j.History = append([]string{note(now, s)}, j.History...)
		c.jobN++
		j.Revision = fmt.Sprintf("r%d", c.jobN)
	}
	switch q.Op {
	case "list":
	case "create":
		if _, ok := c.sessions[core.SessionID(q.Session)]; !ok || q.Prompt == "" {
			return jobs.View{}, jobs.ErrUnavailable
		}
		c.jobN++
		j := jobs.Job{ID: fmt.Sprintf("job%d", c.jobN), Prompt: q.Prompt, When: q.When, Zone: q.Zone, Kind: q.Kind, Limit: q.Limit}
		j.Session, j.Node, j.Model = q.Session, c.node, "alpha-large"
		stamp(&j, "saved disabled")
		c.jobs = append(c.jobs, j)
		return jobs.View{Jobs: slices.Clone(c.jobs), Status: j.ID}, nil
	case "edit":
		j := &c.jobs[i]
		j.Prompt, j.When, j.Zone, j.Kind, j.Limit = q.Prompt, q.When, q.Zone, q.Kind, q.Limit
		stamp(j, "saved disabled")
	case "enable", "resume":
		c.jobs[i].Enabled, c.jobs[i].Next = true, now.Add(9*time.Hour)
		stamp(&c.jobs[i], "enabled")
	case "pause", "cancel":
		c.jobs[i].Enabled, c.jobs[i].Next = false, time.Time{}
		stamp(&c.jobs[i], q.Op)
	case "run":
		stamp(&c.jobs[i], "completed")
		if s := c.sessions[core.SessionID(c.jobs[i].Session)]; s != nil {
			n := core.Notice{ID: "schedule:" + c.jobs[i].Revision, Kind: "schedule", Source: c.jobs[i].ID, Title: "Scheduled run finished", Text: "Nothing needs you today."}
			c.emit(s, core.Event{Type: core.EvNotice, Notice: &n})
		}
	case "remove":
		c.jobs = slices.Delete(c.jobs, i, i+1)
	default:
		return jobs.View{}, jobs.ErrUnavailable
	}
	return jobs.View{Jobs: slices.Clone(c.jobs)}, nil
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
