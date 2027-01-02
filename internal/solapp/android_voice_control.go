package solapp

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/voice"
)

const androidVoicePrefix = "/api/android/voice-control/"

type androidVoiceControl struct {
	app      *App
	secret   string
	sessions voice.Sessions
	mu       sync.Mutex
	phone    *phoneCall
	ticket   string
	until    time.Time
}

func newAndroidVoiceControl(a *App, secret string) *androidVoiceControl {
	return &androidVoiceControl{app: a, secret: secret}
}

func loopbackAddress(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return net.ParseIP(host).IsLoopback()
}

func (c *androidVoiceControl) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := c.app.dev // fixed authenticated device, never an identity in request JSON
	if owner == "" || !loopbackAddress(r.RemoteAddr) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	write := func(value any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	}
	if r.Method == "GET" && r.URL.Path == androidVoicePrefix+"status" {
		call, err := c.sessions.Observe(owner)
		if err != nil {
			write(map[string]any{"control_connected": false})
			return
		}
		id := hex.EncodeToString(call.ID[:])
		data := map[string]any{"control_connected": true, "runner": call.Runner, "id": id}
		c.mu.Lock()
		if p := c.phone; p != nil && p.id == id && p.ctx.Err() == nil {
			data["audio"] = true
			chat, waiting := p.talk.status()
			data["busy"] = p.busy || waiting
			data["chat"] = chat
		}
		c.mu.Unlock()
		write(data)
		return
	}
	// Mutations are for an explicit native user gesture only. The HttpOnly
	// WebView cookie does not make this independent native header available to JS.
	if r.Method != "POST" || c.secret == "" ||
		subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Raygent-Native-Voice")), []byte(c.secret)) != 1 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	switch r.URL.Path {
	case androidVoicePrefix + "interrupt":
		var in struct{ ID string }
		if !readNativeVoice(w, r, &in) {
			return
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		p := c.phone
		if p == nil || p.id != in.ID || p.ctx.Err() != nil || !p.current() {
			http.Error(w, "call unavailable", 409)
			return
		}
		p.talk.mu.Lock()
		p.talk.interruptLocked(frameCutAck)
		p.talk.hushed, p.talk.cued = true, true
		p.talk.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	case androidVoicePrefix + "turn":
		c.turn(w, r)
	case androidVoicePrefix + "ticket":
		var raw [24]byte
		if _, err := rand.Read(raw[:]); err != nil {
			http.Error(w, "not available", http.StatusServiceUnavailable)
			return
		}
		ticket := hex.EncodeToString(raw[:])
		c.mu.Lock()
		c.ticket, c.until = ticket, time.Now().Add(15*time.Second)
		c.mu.Unlock()
		w.Header().Set("X-Raygent-Ticket", ticket)
		write(map[string]string{"ticket": ticket})
	case androidVoicePrefix + "hold":
		var in struct {
			Ticket string
			Runner string
			Audio  bool
		}
		if !readNativeVoice(w, r, &in) {
			return
		}
		c.mu.Lock()
		valid := c.ticket != "" && time.Now().Before(c.until) &&
			subtle.ConstantTimeCompare([]byte(c.ticket), []byte(in.Ticket)) == 1
		if valid {
			c.ticket = ""
		}
		c.mu.Unlock()
		if !valid {
			http.Error(w, "voice ticket unavailable", http.StatusConflict)
			return
		}
		// Restrict this first slice to explicit selection: never discover,
		// configure or silently fall back to a provider or another runner.
		if c.app.cfg.Settings == nil {
			http.Error(w, "select a runner first", http.StatusConflict)
			return
		}
		st, err := c.app.cfg.Settings.Settings(r.Context())
		host, _ := st["host"].(string)
		auto, _ := st["host_auto"].(bool)
		local, _ := st["local_runner"].(bool)
		if err != nil || auto || local || host == "" || host != in.Runner {
			http.Error(w, "explicit runner unavailable", http.StatusConflict)
			return
		}
		fl, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "stream unavailable", http.StatusServiceUnavailable)
			return
		}
		call, err := c.sessions.Start(owner, host, true)
		if err != nil {
			http.Error(w, "call already active", http.StatusConflict)
			return
		}
		defer c.sessions.Stop(owner, call.ID)
		_ = c.sessions.Run(owner, call, func(ctx context.Context) error {
			if in.Audio {
				c.stream(ctx, w, r, call)
				return nil
			}
			// The diagnostic probe never handles PCM or provider requests.
			write(map[string]string{"id": hex.EncodeToString(call.ID[:]), "runner": host})
			fl.Flush()
			select {
			case <-ctx.Done():
			case <-r.Context().Done():
			case <-time.After(30 * time.Second):
			}
			return nil
		})
	case androidVoicePrefix + "stop":
		var in struct{ ID string }
		if !readNativeVoice(w, r, &in) {
			return
		}
		b, err := hex.DecodeString(in.ID)
		var id voice.SessionID
		if err != nil || len(b) != len(id) {
			http.Error(w, "invalid call id", http.StatusBadRequest)
			return
		}
		copy(id[:], b)
		if !c.sessions.Stop(owner, id) {
			http.Error(w, "call unavailable", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func readNativeVoice(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 2048)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if d.Decode(value) != nil || d.Decode(new(any)) != io.EOF {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return false
	}
	return true
}
