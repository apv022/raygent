package solapp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

type liveGate struct {
	mu   sync.Mutex
	next time.Time
}

// Owner UI only. Never publish a Sol action for chargeable negotiation.
func (a *App) liveOffer(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	if !a.ownerAccess(r) || r.Header.Get("Sol-Self") != "1" {
		http.Error(w, "Use the paired owner interface.", 403)
		return
	}
	h, ok := a.cfg.Core.(interface {
		CreateLive(context.Context, string, string) (string, error)
	})
	if !ok {
		http.Error(w, "Live unavailable on this device.", 409)
		return
	}
	var q struct {
		Device string `json:"device"`
		SDP    string `json:"sdp"`
		Paid   bool   `json:"paid"`
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || dec.Decode(new(any)) != io.EOF || !q.Paid || !ValidLiveOffer(q.SDP) {
		http.Error(w, "Confirm an audio-only Live call.", 400)
		return
	}
	a.live.mu.Lock()
	if time.Now().Before(a.live.next) {
		a.live.mu.Unlock()
		http.Error(w, "Wait 30 seconds between paid connection attempts.", 429)
		return
	}
	a.live.next = time.Now().Add(30 * time.Second)
	a.live.mu.Unlock()
	answer, err := h.CreateLive(r.Context(), q.Device, q.SDP)
	if err != nil {
		http.Error(w, err.Error(), 502)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"sdp": answer})
}

// ValidLiveOffer restricts both local and paired negotiation to microphone and events.
func ValidLiveOffer(s string) bool {
	if !strings.HasPrefix(s, "v=0\r\n") {
		return false
	}
	audio, data := 0, 0
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r", "\n"), "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		switch {
		case strings.HasPrefix(line, "m=audio "):
			audio++
		case strings.HasPrefix(line, "m=application "):
			data++
		case strings.HasPrefix(line, "m="):
			return false
		}
	}
	return audio == 1 && data == 1
}
