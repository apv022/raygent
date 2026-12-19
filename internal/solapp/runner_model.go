package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/learn"
	"github.com/apv022/raygent/internal/remote"
)

// Never register this as a Sol action. The daemon authenticates the local
// UI, or ExternalHandler verifies the loopback host, origin and UI cookie.
func (a *App) runnerModel(w http.ResponseWriter, r *http.Request) {
	h, ok := a.cfg.Core.(interface {
		ConfigureRunner(context.Context, remote.ModelSetup) bool
	})
	if !ownerSettings(w, r, a) {
		return
	}
	if r.URL.Path == "/api/runner-plan" {
		host, ok := a.cfg.Core.(interface {
			RunnerPlan(context.Context, remote.PlanRequest) (remote.PlanState, bool)
		})
		var q remote.PlanRequest
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
		d.DisallowUnknownFields()
		if !ok || d.Decode(&q) != nil || d.Decode(new(any)) != io.EOF || q.Device == "" {
			http.Error(w, "Check runner selection.", 400)
			return
		}
		out, ok := host.RunnerPlan(r.Context(), q)
		if !ok {
			http.Error(w, "Check manager permission, runner availability and current account.", 409)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(out)
		return
	}
	if !ok {
		http.Error(w, "Runner unavailable.", 409)
		return
	}
	var in remote.ModelSetup
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Device == "" {
		http.Error(w, "Check the model settings.", 400)
		return
	}
	if !h.ConfigureRunner(r.Context(), in) {
		http.Error(w, "Could not confirm the save. Check the selected runner, its Raygent version and the endpoint. Reuse requires the exact saved endpoint and an available key.", 409)
		return
	}
	w.WriteHeader(204)
}

// Never expose memory writes as a model tool or a generic settings patch.
func (a *App) correctMemory(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	h, ok := a.cfg.Core.(interface {
		CorrectMemory(context.Context, learn.Correction) bool
	})
	if !ok || r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Settings") != "memory" ||
		r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "" {
		http.Error(w, "Use the paired owner interface.", 403)
		return
	}
	var edit learn.Correction
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	if dec.Decode(&edit) != nil || dec.Decode(new(any)) != io.EOF || !h.CorrectMemory(r.Context(), edit) {
		http.Error(w, "Could not confirm the edit. Reload memory and check the runner, heading, size and private information.", 409)
		return
	}
	w.WriteHeader(204)
}

func ownerSettings(w http.ResponseWriter, r *http.Request, a *App) bool {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Settings") != "model" ||
		r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "" {
		http.Error(w, "Use Settings on your paired device.", 403)
		return false
	}
	return true
}

func (a *App) runnerKokoro(w http.ResponseWriter, r *http.Request) {
	if !ownerSettings(w, r, a) {
		return
	}
	h, ok := a.cfg.Core.(interface {
		RunnerKokoro(context.Context, remote.KokoroRequest) remote.KokoroState
	})
	var q remote.KokoroRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024))
	dec.DisallowUnknownFields()
	if !ok || dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || q.Device == "" || (q.Op != "status" && q.Op != "install") {
		http.Error(w, "Check runner selection.", 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(h.RunnerKokoro(r.Context(), q))
}
