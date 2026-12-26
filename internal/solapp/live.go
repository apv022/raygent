package solapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/apv022/raygent/internal/core"
)

// The page's own controls over a running chat: background processes, full tool logs and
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

func reply(w http.ResponseWriter, out any, err error) {
	switch {
	case errors.Is(err, core.ErrNoControl):
		http.Error(w, "This runner can't do that yet. Update Raygent there.", http.StatusNotImplemented)
	case err != nil:
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// sessionProcess is a command together with the chat it belongs to.
type sessionProcess struct {
	core.ProcessInfo
	Session core.SessionID `json:"session"`
}

// processes is POST /api/processes {session, op, id, after, input}. list, with an empty session
// every chat's, answers {processes}; read answers a core.ProcessLog; input and stop answer
// {process}.
func (a *App) processes(w http.ResponseWriter, r *http.Request) {
	var q struct {
		Session core.SessionID `json:"session"`
		Op      string         `json:"op"`
		ID      string         `json:"id"`
		After   int64          `json:"after"`
		Input   string         `json:"input"`
	}
	if !a.ownerJSON(w, r, 64<<10, &q) {
		return
	}
	h, ok := a.cfg.Core.(core.ProcessKeeper)
	if !ok {
		reply(w, nil, core.ErrNoControl)
		return
	}
	if q.Op != "list" && (q.Session == "" || q.ID == "") {
		http.Error(w, "Choose a process.", http.StatusBadRequest)
		return
	}
	switch q.Op {
	case "list":
		out, err := a.listProcesses(r.Context(), h, q.Session)
		reply(w, map[string]any{"processes": out}, err)
	case "read":
		out, err := h.ProcessLog(r.Context(), q.Session, core.ProcessQuery{ID: q.ID, After: q.After})
		reply(w, out, err)
	case "stop":
		out, err := h.StopProcess(r.Context(), q.Session, q.ID)
		reply(w, map[string]any{"process": out}, err)
	case "input":
		t, ok := a.cfg.Core.(core.ProcessTyper)
		if !ok {
			reply(w, nil, core.ErrNoControl)
			return
		}
		reply(w, map[string]bool{"ok": true}, t.TypeProcess(r.Context(), q.Session, q.ID, q.Input))
	default:
		http.Error(w, "Unknown operation.", http.StatusBadRequest)
	}
}

func (a *App) listProcesses(ctx context.Context, h core.ProcessKeeper, id core.SessionID) ([]sessionProcess, error) {
	ids := []core.SessionID{id}
	if id == "" {
		ids = nil
		all, err := a.cfg.Core.Sessions(ctx)
		if err != nil {
			return nil, err
		}
		for _, s := range all {
			if len(s.Processes) > 0 {
				ids = append(ids, s.ID)
			}
		}
		if len(ids) == 0 && len(all) > 0 { // still tells a runner that lacks the control
			ids = append(ids, all[0].ID)
		}
	}
	out := []sessionProcess{}
	for _, id := range ids {
		list, err := h.Processes(ctx, id)
		if err != nil {
			return nil, err
		}
		for _, p := range list {
			out = append(out, sessionProcess{p, id})
		}
	}
	return out, nil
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
		reply(w, nil, core.ErrNoControl)
		return
	}
	v, err := h.ToolLog(r.Context(), q.Session, q.Call, q.After, q.Max)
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
		reply(w, nil, core.ErrNoControl)
		return
	}
	// The work outlives this request.
	err := h.Resume(context.WithoutCancel(r.Context()), q.Session)
	reply(w, map[string]bool{"ok": true}, err)
}
