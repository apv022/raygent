package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/jobs"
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
