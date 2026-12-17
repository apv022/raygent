package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/remote"
)

// Never register this as a Sol action. The daemon authenticates the local
// UI, or ExternalHandler verifies the loopback host, origin and UI cookie.
func (a *App) runnerModel(w http.ResponseWriter, r *http.Request) {
	h, ok := a.cfg.Core.(interface {
		ConfigureRunner(context.Context, remote.ModelSetup) bool
	})
	if !ok || r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Settings") != "model" ||
		r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "" {
		http.Error(w, "Use Settings on your paired device.", 403)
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
