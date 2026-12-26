package solapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/core"
)

// The page's own controls over a running chat: background processes, full tool logs, offers and
// continuing paused work. Like schedules they are owner-only requests from the page and stay out
// of the model-callable action catalog.

// maxLogRead bounds one log read, so opening a huge build log can't stall a phone.
const maxLogRead = 256 << 10

func (a *App) ownerJSON(w http.ResponseWriter, r *http.Request, limit int64, in any) bool {
	w.Header().Set("Cache-Control", "no-store")
	if !a.ownerAccess(r) {
		http.Error(w, "Use the owner interface.", http.StatusForbidden)
		return false
	}
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	d.DisallowUnknownFields()
	if d.Decode(in) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "Invalid request.", http.StatusBadRequest)
		return false
	}
	return true
}

// errNoControl is a control the selected runner does not have; the page hides it on a 501.
var errNoControl = errors.New("not available on this runner")

func reply(w http.ResponseWriter, out any, err error) {
	switch {
	case errors.Is(err, errNoControl):
		http.Error(w, "This runner can't do that yet. Update Raygent there.", http.StatusNotImplemented)
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

func (a *App) processes(w http.ResponseWriter, r *http.Request) {
	var q core.ProcessRequest
	if !a.ownerJSON(w, r, 64<<10, &q) {
		return
	}
	switch q.Op {
	case "list":
	case "read", "input", "resize", "interrupt", "stop":
		if q.Session == "" || q.ID == "" {
			http.Error(w, "Choose a process.", http.StatusBadRequest)
			return
		}
	default:
		http.Error(w, "Unknown operation.", http.StatusBadRequest)
		return
	}
	if q.Max <= 0 || q.Max > maxLogRead {
		q.Max = maxLogRead
	}
	h, ok := a.cfg.Core.(core.ProcessController)
	if !ok {
		reply(w, nil, errNoControl)
		return
	}
	v, err := h.Processes(r.Context(), q)
	if v.Processes == nil {
		v.Processes = []core.SessionProcess{}
	}
	reply(w, v, err)
}

func (a *App) toolLog(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session core.SessionID `json:"session"`
		Call    string         `json:"call"`
		After   int64          `json:"after"`
		Max     int            `json:"max"`
	}
	if !a.ownerJSON(w, r, 4<<10, &q) {
		return
	}
	if q.Session == "" || q.Call == "" {
		http.Error(w, "Choose a tool call.", http.StatusBadRequest)
		return
	}
	if q.Max <= 0 || q.Max > maxLogRead {
		q.Max = maxLogRead
	}
	h, ok := a.cfg.Core.(core.ToolLogger)
	if !ok {
		reply(w, nil, errNoControl)
		return
	}
	v, err := h.ToolLog(r.Context(), q.Session, q.Call, q.After, q.Max)
	reply(w, v, err)
}

func (a *App) offer(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session core.SessionID `json:"session"`
		ID      string         `json:"id"`
		Accept  bool           `json:"accept"`
	}
	if !a.ownerJSON(w, r, 4<<10, &q) {
		return
	}
	h, ok := a.cfg.Core.(core.OfferAnswerer)
	if !ok {
		reply(w, nil, errNoControl)
		return
	}
	v, err := h.AnswerOffer(r.Context(), q.Session, q.ID, q.Accept)
	reply(w, v, err)
}

func (a *App) resume(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session core.SessionID `json:"session"`
	}
	if !a.ownerJSON(w, r, 4<<10, &q) {
		return
	}
	h, ok := a.cfg.Core.(core.Resumer)
	if !ok {
		reply(w, nil, errNoControl)
		return
	}
	// The work outlives this request.
	err := h.Resume(context.WithoutCancel(r.Context()), q.Session)
	reply(w, map[string]bool{"ok": true}, err)
}
