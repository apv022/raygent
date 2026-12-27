package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/runner"
)

// access shows (GET) or sets (POST) where a session works and how freely, or, without a session,
// what new work on the selected device starts with (docs/EXECUTION.md). Setting it needs the
// owner's own UI on this device: no Sol agent, a same-origin JSON request with the settings
// header, from this device's person. The runner itself applies and stores it; one that can't be
// reached is an error, never a reason to describe or change this device instead.
func (a *App) access(w http.ResponseWriter, r *http.Request) {
	ac, ok := a.cfg.Core.(core.AccessController)
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodPost && !a.ownerAccess(r) {
		http.Error(w, "Use Raygent on your own device.", http.StatusForbidden)
		return
	}
	if !ok {
		http.Error(w, "The selected device cannot show access. Update Raygent there.", http.StatusConflict)
		return
	}
	id := r.URL.Query().Get("session")
	if id != "" && (len(id) > 128 || r.Header.Get("Sol-Agent") != "") {
		http.Error(w, "Invalid conversation.", http.StatusForbidden)
		return
	}
	var (
		st  core.AccessState
		err error
	)
	if r.Method == http.MethodPost {
		var in core.AccessChange
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 512))
		dec.DisallowUnknownFields()
		if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || in.Access == "" && in.Location == "" {
			http.Error(w, "Choose a location or an access level.", http.StatusBadRequest)
			return
		}
		if in.Revision == "" {
			http.Error(w, "Open the access control again to check the device.", http.StatusConflict)
			return
		}
		st, err = ac.SetAccess(r.Context(), core.SessionID(id), in)
	} else {
		st, err = ac.Access(r.Context(), core.SessionID(id))
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(st)
}

func (a *App) ownerAccess(r *http.Request) bool {
	return !(r.Header.Get("Sol-Agent") != "" || r.Header.Get("Sec-Fetch-Site") != "same-origin" ||
		r.Header.Get("Content-Type") != "application/json" || r.Header.Get("X-Raygent-Settings") != "access" ||
		r.Header.Get("Sol-Device") != a.dev || r.Header.Get("Sol-Person") != a.me || a.dev == "" || a.me == "")
}

// A local settings endpoint, deliberately absent from the Sol action catalog.
func (a *App) projectFolder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.ownerAccess(r) {
		http.Error(w, "Use the paired owner interface.", 403)
		return
	}
	h, ok := a.cfg.Core.(interface {
		ProjectFolder(context.Context, runner.FolderRequest) (runner.FolderResult, error)
	})
	if !ok {
		http.Error(w, "Update the selected runner to create a project folder.", 409)
		return
	}
	var q runner.FolderRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid folder selection.", 400)
		return
	}
	out, err := h.ProjectFolder(r.Context(), q)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

// chatCoder is a direct owner gesture, never callable by an inference tool.
// Construct a fresh, tainted session with no grants, history or attachments.
func (a *App) chatCoder(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if !a.ownerAccess(r) || r.Header.Get("Sol-Self") != "1" {
		http.Error(w, "Use the paired owner interface.", 403)
		return
	}
	var q struct {
		core.Dispatch
		Zone      string  `json:"zone"`
		RequestID string  `json:"request_id"`
		Device    *string `json:"device"`
		Project   string  `json:"project"`
		Name      string  `json:"name"`
		Brief     string  `json:"brief"`
		Approved  bool    `json:"approved"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32768))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || !q.Approved || q.Device == nil ||
		strings.TrimSpace(q.Name) == "" || len(q.Name) > 160 || strings.ContainsAny(q.Name, "\r\n") || strings.TrimSpace(q.Brief) == "" {
		http.Error(w, "Review and approve a named Coder task.", 400)
		return
	}
	info, err := a.cfg.Core.Start(core.WithZone(r.Context(), q.Zone), core.NewSession{RequestID: q.RequestID, Dispatch: &q.Dispatch,
		Project: q.Project, ProjectDevice: *q.Device, Mode: core.ModeCoder, Origin: core.OriginClient,
		Prompt: q.Name + "\n" + q.Brief, NoDefaultGrants: true, Tainted: true})
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	if info.ChatParent != q.Chat || info.ID == "" || info.Project != q.Project || info.Mode != core.ModeCoder {
		http.Error(w, "Unverified admission. Check history before retrying.", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"session": info.ID, "status": info.CoderStatus})
}
