package appcore

import (
	"context"
	"time"

	"github.com/apv022/raygent/internal/cli"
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

type jobHost struct{ h *hotCore }

func (j jobHost) inspect(expected *jobs.Target, session, prompt, data string) (jobs.Target, jobs.Run, error) {
	h := j.h
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || cli.LoadSettings(h.paths).Host != "" {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.remoteOn != "" || h.err != nil || h.built == nil {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	a := h.built.Agent
	t, e := a.ScheduleTarget(session, prompt)
	t.Owner, t.Device = me.Person.ID, me.Device.ID
	if expected == nil {
		return t, jobs.Run{}, e
	}
	if e != nil || t != *expected {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	run, e := a.StartSchedule(t, prompt, data)
	return t, run, e
}
func (j jobHost) Inspect(id, prompt string) (jobs.Target, error) {
	t, _, e := j.inspect(nil, id, prompt, "")
	return t, e
}
func (j jobHost) Start(t jobs.Target, prompt, data string) (jobs.Run, error) {
	_, r, e := j.inspect(&t, t.Session, prompt, data)
	return r, e
}
