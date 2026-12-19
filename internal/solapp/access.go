package solapp

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/core"
)

// chatAccess shows (GET) or sets (POST) the selected runner's Chat access level
// (docs/CHAT-ACCESS.md). Setting it needs the owner's own UI on this device: no Sol agent, a
// same-origin JSON request with the settings header, from this device's person. The level is
// applied and stored by the runner itself; a runner that can't be reached is an error, never a
// reason to describe or change this device instead.
func (a *App) chatAccess(w http.ResponseWriter, r *http.Request) {
	ac, ok := a.cfg.Core.(core.AccessController)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		if r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
			r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Settings") != "access" ||
			r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "" {
			http.Error(w, "Change Chat access from Raygent on your own device.", http.StatusForbidden)
			return
		}
	}
	if !ok {
		http.Error(w, "The selected runner can't show Chat access. Update Raygent there.", http.StatusConflict)
		return
	}
	var (
		st  core.AccessState
		err error
	)
	if r.Method == http.MethodPost {
		var in struct {
			Mode string `json:"mode"`
		}
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
			http.Error(w, "Choose an access level.", http.StatusBadRequest)
			return
		}
		if _, err := core.ParseAccess(in.Mode); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		st, err = ac.SetChatAccess(r.Context(), in.Mode)
	} else {
		st, err = ac.ChatAccess(r.Context())
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}
