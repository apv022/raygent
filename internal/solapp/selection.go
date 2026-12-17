package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/drive"
)

// Never register this as a Sol action. The daemon authenticates the local
// UI, or ExternalHandler verifies the loopback host, origin and UI cookie.
func (a *App) browseSelection(w http.ResponseWriter, r *http.Request) {
	h, ok := a.cfg.Core.(interface {
		BrowseSelection(context.Context, drive.Selection) drive.Result
	})
	if !ok || r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Drive") != "selection" ||
		r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "" {
		http.Error(w, "Use Chat on your paired device.", 403)
		return
	}
	var in drive.Selection
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "Check the file selection.", 400)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(h.BrowseSelection(r.Context(), in))
}
