package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/sol/sdk/go/sol"
)

// Deliberately absent from the model-callable action catalog.
func (a *App) schedules(w http.ResponseWriter, r *http.Request) {
	if !a.ownerAccess(r) {
		http.Error(w, "Use the owner interface.", 403)
		return
	}
	var q jobs.Request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid schedule request.", 400)
		return
	}
	h, ok := a.cfg.Core.(interface {
		Jobs(context.Context, jobs.Request) (jobs.View, error)
	})
	if !ok || q.Event != nil || q.Op == "emit" || q.Op == "dry" {
		http.Error(w, "Schedules unavailable.", 409)
		return
	}
	s, e := h.Jobs(r.Context(), q)
	if e != nil {
		http.Error(w, "Schedules unavailable or changed. Refresh the selected runner and check the time zone.", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}

// automations is POST /api/automations: a jobs.Action in, jobs.Automations out.
func (a *App) automations(w http.ResponseWriter, r *http.Request) {
	if !a.ownerAccess(r) {
		http.Error(w, "Use the owner interface.", 403)
		return
	}
	var act jobs.Action
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	d.DisallowUnknownFields()
	if d.Decode(&act) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid schedule request.", 400)
		return
	}
	h, ok := a.cfg.Core.(core.Automator)
	if !ok {
		http.Error(w, "Schedules are not available on this device.", 409)
		return
	}
	out, err := h.Automations(core.WithZone(r.Context(), r.Header.Get("X-Raygent-Zone")), act)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// actSchedules reads (raygent.schedules), actSchedule changes (raygent.schedule). Making and
// editing schedules is left to the chat and the owner's own interface.
func (a *App) actSchedules(ctx context.Context, c sol.Call) (any, error) {
	return a.scheduleAction(ctx, c, "list", "history")
}

func (a *App) actSchedule(ctx context.Context, c sol.Call) (any, error) {
	return a.scheduleAction(ctx, c, "pause", "resume", "run", "cancel", "delete")
}

func (a *App) scheduleAction(ctx context.Context, c sol.Call, ops ...string) (any, error) {
	if !c.Caller.Self {
		return nil, sol.ErrForbidden
	}
	var in struct {
		Op      string `json:"op"`
		ID      string `json:"id"`
		Session string `json:"session"`
	}
	if err := c.Decode(&in); err != nil {
		return nil, sol.Errorf("bad_request", "bad arguments")
	}
	if in.Op == "" && ops[0] == "list" {
		if in.Op = "list"; in.ID != "" {
			in.Op = "history"
		}
	}
	if !slices.Contains(ops, in.Op) {
		return nil, sol.Errorf("bad_request", "op is one of "+strings.Join(ops, ", "))
	}
	if c.DryRun && ops[0] != "list" {
		return map[string]any{"dry_run": true, "would": in.Op + " the schedule " + in.ID}, nil
	}
	h, ok := a.cfg.Core.(core.Automator)
	if !ok {
		return nil, sol.Errorf("unavailable", "schedules are not available on this device")
	}
	out, err := h.Automations(ctx, jobs.Action{Op: in.Op, ID: in.ID, Session: in.Session})
	if err != nil {
		return nil, sol.Errorf("unavailable", err.Error())
	}
	return out, nil
}
