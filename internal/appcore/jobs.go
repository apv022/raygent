package appcore

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/cli"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/sol/sdk/go/sol"
)

// A local socket never proxies submissions to a selected remote, and Sol
// management calls cannot be used to inject events.
func (h *hotCore) LocalJobs(ctx context.Context, q jobs.Request) (jobs.View, error) {
	if q.Device != "" || (q.Op != "list" && q.Op != "dry" && q.Op != "emit") {
		return jobs.View{}, jobs.ErrUnavailable
	}
	return h.localJobs(ctx, q)
}
func (h *hotCore) Jobs(ctx context.Context, q jobs.Request) (jobs.View, error) {
	if q.Event != nil || q.Op == "emit" || q.Op == "dry" {
		return jobs.View{}, jobs.ErrUnavailable
	}
	if q.Device == "" {
		return h.localJobs(ctx, q)
	}
	dial := h.modelDial(ctx, q.Device)
	if dial == nil {
		return jobs.View{}, jobs.ErrUnavailable
	}
	return remote.NewClient(dial, q.Device).Jobs(ctx, q)
}
func (h *hotCore) ReceiveJobs(ctx context.Context, c sol.Caller, q jobs.Request) (jobs.View, error) {
	if q.Event != nil || q.Op == "emit" || q.Op == "dry" || !h.AllowModelSetup(ctx, c, q.Device) {
		return jobs.View{}, jobs.ErrUnavailable
	}
	return h.localJobs(ctx, q)
}
func (h *hotCore) localJobs(ctx context.Context, q jobs.Request) (jobs.View, error) {
	if h.jobs == nil || h.sol == nil || cli.LoadSettings(h.paths).Host != "" {
		return jobs.View{}, jobs.ErrUnavailable
	}
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || q.Device != "" && q.Device != me.Device.ID {
		return jobs.View{}, jobs.ErrUnavailable
	}
	return h.jobs.Change(q, me.Person.ID, me.Device.ID, jobHost{h}, time.Now())
}

// jobHost is the scheduler's way to the running agent.
type jobHost struct{ h *hotCore }

// agent returns the local agent, with the lock that keeps it from being replaced. The caller
// calls done. expected, when given, has to belong to this owner and device.
func (j jobHost) agent(expected *jobs.Target) (a *core.Agent, me sol.WhoAmI, done func(), err error) {
	h := j.h
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || cli.LoadSettings(h.paths).Host != "" {
		return nil, me, nil, jobs.ErrUnavailable
	}
	if expected != nil && (expected.Owner != me.Person.ID || expected.Device != me.Device.ID) {
		return nil, me, nil, jobs.ErrUnavailable
	}
	// Rebuild holds the write lock while joining the previous agent. A schedule call in that
	// agent must never wait behind its own shutdown.
	if !h.mu.TryRLock() {
		return nil, me, nil, jobs.ErrBusy
	}
	if h.remoteOn != "" || h.err != nil || h.built == nil {
		h.mu.RUnlock()
		return nil, me, nil, jobs.ErrUnavailable
	}
	return h.built.Agent, me, h.mu.RUnlock, nil
}

func (j jobHost) Inspect(session, prompt string) (jobs.Target, error) {
	a, me, done, e := j.agent(nil)
	if e != nil {
		return jobs.Target{}, e
	}
	defer done()
	t, e := a.ScheduleTarget(session, prompt)
	t.Owner, t.Device = me.Person.ID, me.Device.ID
	return t, e
}

func (j jobHost) StartRun(t jobs.Target, st jobs.Start) (jobs.Run, error) {
	a, _, done, e := j.agent(&t)
	if e != nil {
		return jobs.Run{}, e
	}
	defer done()
	return a.StartSchedule(t, st)
}

func (j jobHost) Deliver(t jobs.Target, m jobs.Message) error {
	a, _, done, e := j.agent(&t)
	if e != nil {
		return e
	}
	defer done()
	return a.DeliverSchedule(t, m)
}

func (j jobHost) Probe(t jobs.Target, command string) (<-chan jobs.Probe, error) {
	a, _, done, e := j.agent(&t)
	if e != nil {
		return nil, e
	}
	defer done()
	return a.ProbeSchedule(t, command)
}

func (j jobHost) Ended(t jobs.Target, what string) (jobs.EndState, error) {
	a, _, done, e := j.agent(&t)
	if e != nil {
		return jobs.EndState{}, e
	}
	defer done()
	return a.ScheduleEnded(t, what)
}

func (j jobHost) FileStamp(t jobs.Target, path string) (string, error) {
	a, _, done, e := j.agent(&t)
	if e != nil {
		return "", e
	}
	defer done()
	return a.ScheduleFileStamp(t, path)
}

func (h *hotCore) AllowFollowUp(ctx context.Context, c sol.Caller) bool {
	if h.sol == nil {
		return false
	}
	me, e := h.sol.API().WhoAmI(ctx)
	return e == nil && h.AllowModelSetup(ctx, c, me.Device.ID)
}

var _ core.Automator = (*hotCore)(nil)

// Automations answers the owner's own interface and the app's actions, for this device or the
// one that runs the agent for it.
func (h *hotCore) Automations(ctx context.Context, a jobs.Action) (jobs.Automations, error) {
	if a.Device == "" {
		a.Device = cli.LoadSettings(h.paths).Host
	}
	if h.sol == nil {
		return jobs.Automations{}, jobs.ErrUnavailable
	}
	if a.Device != "" {
		me, e := h.sol.API().WhoAmI(ctx)
		if e != nil {
			return jobs.Automations{}, jobs.ErrUnavailable
		}
		if a.Device != me.Device.ID {
			dial := h.modelDial(ctx, a.Device)
			if dial == nil {
				return jobs.Automations{}, jobs.ErrUnavailable
			}
			return remote.NewClient(dial, a.Device).Automations(ctx, a)
		}
	}
	return h.localAutomations(ctx, a)
}

// LocalAutomations answers the terminal of the same OS user on this machine.
func (h *hotCore) LocalAutomations(ctx context.Context, a jobs.Action) (jobs.Automations, error) {
	return h.Automations(ctx, a)
}

// ReceiveAutomations answers a paired administrator device.
func (h *hotCore) ReceiveAutomations(ctx context.Context, c sol.Caller, a jobs.Action) (jobs.Automations, error) {
	if !h.AllowModelSetup(ctx, c, a.Device) {
		return jobs.Automations{}, jobs.ErrUnavailable
	}
	return h.localAutomations(ctx, a)
}

func (h *hotCore) localAutomations(ctx context.Context, a jobs.Action) (jobs.Automations, error) {
	if h.jobs == nil || h.sol == nil || cli.LoadSettings(h.paths).Host != "" {
		return jobs.Automations{}, jobs.ErrUnavailable
	}
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || a.Device != "" && a.Device != me.Device.ID {
		return jobs.Automations{}, jobs.ErrUnavailable
	}
	if a.Op == "create" && a.Spec != nil && a.Spec.Zone == "" {
		spec := *a.Spec
		spec.Zone = core.Zone(ctx)
		a.Spec = &spec
	}
	out, e := h.jobs.Do(a, me.Person.ID, me.Device.ID, jobHost{h}, time.Now())
	if e != nil {
		return out, e
	}
	titles := map[string]string{}
	if list, e := h.Sessions(ctx); e == nil {
		for _, s := range list {
			titles[string(s.ID)] = s.Title
		}
	}
	for i := range out.Automations {
		out.Automations[i].SessionTitle = titles[out.Automations[i].Session]
	}
	return out, nil
}

// solEvents passes Sol's own events to schedules that wait for them. It listens only while one
// does. Raygent's own inbox posts never set anything off, or a report would start the next run.
func (h *hotCore) solEvents(ctx context.Context) {
	for wait := 5 * time.Second; ; {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if !h.jobs.Waits("sol:") {
			continue
		}
		sub, stop := context.WithCancel(ctx)
		events, e := h.sol.API().Events(sub, sol.EventOptions{Inbox: true, People: true})
		check := time.NewTicker(30 * time.Second)
		for e == nil {
			select {
			case ev, open := <-events:
				if !open || ev.Type == sol.EventError {
					events, e = nil, jobs.ErrUnavailable
					continue
				}
				h.solEvent(ev)
				continue
			case <-check.C:
				if h.jobs.Waits("sol:") {
					continue
				}
			case <-ctx.Done():
			}
			break
		}
		check.Stop()
		stop()
		if e != nil {
			wait = min(2*wait, 5*time.Minute)
		} else {
			wait = 5 * time.Second
		}
	}
}

func (h *hotCore) solEvent(ev sol.Event) {
	what, data := "", any(nil)
	switch {
	case ev.Inbox != nil && ev.Inbox.Answer == "" && !strings.HasPrefix(ev.Inbox.Title, "Raygent"):
		what, data = "sol:inbox:"+ev.Inbox.Title, map[string]string{"inbox_item": ev.Inbox.ID, "kind": ev.Inbox.Kind, "title": ev.Inbox.Title}
	case ev.Person != nil:
		what, data = "sol:person", map[string]string{"person": ev.Person.Name}
	default:
		return
	}
	key := ev.ID
	if ev.Inbox != nil {
		key = ev.Inbox.ID // one item changes more than once
	}
	b, _ := json.Marshal(data)
	h.jobs.Fire("", what, key, string(b), time.Now())
}
