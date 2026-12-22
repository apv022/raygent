package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/planning"
)

// Deliberately absent from the model-callable action catalog.
func (a *App) daily(w http.ResponseWriter, r *http.Request) {
	if !a.ownerAccess(r) {
		http.Error(w, "Use the owner interface.", 403)
		return
	}
	var q planning.Request
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	d.DisallowUnknownFields()
	if d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid planning request.", 400)
		return
	}
	h, ok := a.cfg.Core.(interface {
		Daily(context.Context, planning.Request) (planning.State, error)
	})
	if !ok {
		http.Error(w, "Planning unavailable.", 409)
		return
	}
	s, e := h.Daily(r.Context(), q)
	if e != nil {
		http.Error(w, "Planning unavailable or changed. Refresh the selected runner and check the time zone.", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}
