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

func (j jobHost) inspect(expected *jobs.Target, session, prompt, data, zone string) (jobs.Target, jobs.Run, error) {
	h := j.h
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	me, e := h.sol.API().WhoAmI(ctx)
	if e != nil || cli.LoadSettings(h.paths).Host != "" {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	// Rebuild holds the write lock while joining the previous agent. A
	// follow-up tool in that agent must never wait behind its own shutdown.
	if !h.mu.TryRLock() {
		return jobs.Target{}, jobs.Run{}, jobs.ErrBusy
	}
	defer h.mu.RUnlock()
	if h.remoteOn != "" || h.err != nil || h.built == nil {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	a := h.built.Agent
	if expected == nil {
		t, e := a.ScheduleTarget(session, prompt)
		t.Owner, t.Device = me.Person.ID, me.Device.ID
		return t, jobs.Run{}, e
	}
	if expected.Owner != me.Person.ID || expected.Device != me.Device.ID {
		return jobs.Target{}, jobs.Run{}, jobs.ErrUnavailable
	}
	// StartSchedule checks the remaining binding under the task lock.
	run, e := a.StartSchedule(*expected, prompt, data, zone)
	return *expected, run, e
}
func (j jobHost) Inspect(id, prompt string) (jobs.Target, error) {
	t, _, e := j.inspect(nil, id, prompt, "", "")
	return t, e
}
func (j jobHost) Start(t jobs.Target, prompt, data, zone string) (jobs.Run, error) {
	_, r, e := j.inspect(&t, t.Session, prompt, data, zone)
	return r, e
}

func (h *hotCore) AllowFollowUp(ctx context.Context, c sol.Caller) bool {
	if h.sol == nil {
		return false
	}
	me, e := h.sol.API().WhoAmI(ctx)
	return e == nil && h.AllowModelSetup(ctx, c, me.Device.ID)
}
