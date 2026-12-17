package solapp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/apv022/raygent/internal/coding"
	"github.com/apv022/raygent/internal/remote"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/sol/sdk/go/sol"
)

// Heartbeat keeps proxies and the browser from timing out an idle stream, and lets a dead
// connection surface as a write error.
const heartbeat = 25 * time.Second

// sessionsPoll is how often the session list stream looks at the core. The Core interface has
// no change feed for the list, and this is an in-process call, not a network poll.
const sessionsPoll = time.Second

// startSSE writes the stream headers and returns the flusher.
func startSSE(w http.ResponseWriter) (http.Flusher, bool) {
	fl, ok := w.(http.Flusher)
	if !ok {
		sol.WriteError(w, sol.Errorf("internal", "no streaming"))
		return nil, false
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, ": raygent\n\n")
	fl.Flush()
	return fl, true
}

// streamEvents is GET /api/sessions/{id}/events?after=N: Server-Sent Events of core.Event, the
// events after N first, then new ones as they happen. Each message's id is its Seq, so the
// browser's own reconnect (Last-Event-ID) resumes without a gap; when both are given the
// larger wins.
func (a *App) streamEvents(w http.ResponseWriter, r *http.Request) {
	id := core.SessionID(r.PathValue("id"))
	after := int64(0)
	if v := r.URL.Query().Get("after"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 0 {
			sol.WriteError(w, sol.Errorf("bad_request", "after must be a non-negative integer"))
			return
		}
		after = n
	}
	if v := r.Header.Get("Last-Event-ID"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > after {
			after = n
		}
	}
	info, err := a.cfg.Core.Session(r.Context(), id)
	if err != nil {
		sol.WriteError(w, apiError(err))
		return
	}
	epoch := r.URL.Query().Get("epoch")
	if epoch != "" && epoch != info.StreamEpoch {
		after = 0
	}
	ch, err := a.cfg.Core.Events(r.Context(), id, after)
	if err != nil {
		sol.WriteError(w, apiError(err))
		return
	}
	fl, ok := startSSE(w)
	if !ok {
		return
	}
	if info.StreamEpoch != "" && r.URL.Query().Get("epochs") == "1" {
		if _, err := fmt.Fprintf(w, "event: epoch\ndata: %s\n\n", info.StreamEpoch); err != nil {
			return
		}
		fl.Flush()
	}
	tick := time.NewTicker(heartbeat)
	defer tick.Stop()
	for {
		select {
		case e, open := <-ch:
			if !open {
				return
			}
			b, err := json.Marshal(e)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "id: %d\ndata: %s\n\n", e.Seq, b); err != nil {
				return
			}
		case <-tick.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
		case <-r.Context().Done():
			return
		}
		fl.Flush()
	}
}

// streamSessions is GET /api/sessions/stream: the session list as an "sessions" event, now and
// again whenever it changes.
func (a *App) streamSessions(w http.ResponseWriter, r *http.Request) {
	list, err := a.cfg.Core.Sessions(r.Context())
	if err != nil && remote.Kind(err) == "" {
		sol.WriteError(w, apiError(err))
		return
	}
	fl, ok := startSSE(w)
	if !ok {
		return
	}
	var last []byte
	// The chosen device can't be listed: say why (permission or reachability) instead of
	// showing an empty history, and keep trying.
	sendErr := func(err error) bool {
		b, _ := json.Marshal(map[string]string{"kind": remote.Kind(err), "message": err.Error()})
		if bytes.Equal(b, last) {
			return true
		}
		last = b
		_, werr := fmt.Fprintf(w, "event: sessions_error\ndata: %s\n\n", b)
		fl.Flush()
		return werr == nil
	}
	send := func(list []core.SessionInfo) bool {
		if list == nil {
			list = []core.SessionInfo{}
		}
		b, err := json.Marshal(list)
		if err != nil || bytes.Equal(b, last) {
			return true
		}
		last = b
		_, err = fmt.Fprintf(w, "event: sessions\ndata: %s\n\n", b)
		fl.Flush()
		return err == nil
	}
	if err != nil {
		if !sendErr(err) {
			return
		}
	} else if !send(list) {
		return
	}
	poll := time.NewTicker(sessionsPoll)
	defer poll.Stop()
	ping := time.NewTicker(heartbeat)
	defer ping.Stop()
	for {
		select {
		case <-poll.C:
			list, err := a.cfg.Core.Sessions(r.Context())
			if err != nil {
				if remote.Kind(err) != "" {
					if !sendErr(err) {
						return
					}
					continue
				}
				a.logf("raygent: sessions: %v", err)
				continue
			}
			if !send(list) {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		case <-r.Context().Done():
			return
		}
	}
}

func (a *App) streamCoding(w http.ResponseWriter, r *http.Request) {
	srv, ok := a.cfg.Core.(coding.Service)
	if !ok || r.Header.Get("Sol-Agent") != "" {
		sol.WriteError(w, sol.ErrForbidden)
		return
	}
	q := coding.Request{Host: r.URL.Query().Get("host"), Op: "watch", ID: r.URL.Query().Get("id")}
	fl, ok := startSSE(w)
	if !ok {
		return
	}
	for r.Context().Err() == nil {
		v, err := srv.Coding(r.Context(), q)
		if err != nil {
			fmt.Fprint(w, "event: offline\ndata: {}\n\n")
			fl.Flush()
			return
		}
		if q.After != v.Version {
			b, _ := json.Marshal(v)
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			q.After = v.Version
		} else if _, err := fmt.Fprint(w, ": alive\n\n"); err != nil {
			return
		}
		fl.Flush()
	}
}
