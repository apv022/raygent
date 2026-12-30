package solapp

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/voice"
)

// One transport per explicit native call. The held response belongs to the
// service. Reading status from any number of renderers cannot renew it.
type phoneCall struct {
	id      string
	ctx     context.Context
	target  core.Core
	speech  voice.Service
	current func() bool
	next    int
	busy    bool
	talk    *phoneTalk
}

// phoneCallMax ends a call someone forgot. Work it started goes on without it.
const phoneCallMax = 4 * time.Hour

type phoneBinder interface {
	PhoneRunner(context.Context, string) (core.Core, func() bool)
}

func (c *androidVoiceControl) stream(ctx context.Context, w http.ResponseWriter, r *http.Request, call voice.Call) {
	binder, ok := c.app.cfg.Core.(phoneBinder)
	if !ok {
		http.Error(w, "phone calls unavailable", 409)
		return
	}
	check, finish := context.WithTimeout(r.Context(), 5*time.Second)
	target, current := binder.PhoneRunner(check, call.Runner)
	finish()
	speech, ok := target.(voice.Service)
	if !ok || current == nil || !current() {
		http.Error(w, "runner unavailable", 409)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, phoneCallMax)
	defer cancel()
	detach := context.AfterFunc(r.Context(), cancel)
	defer detach()
	probe, done := context.WithTimeout(ctx, 10*time.Second)
	ready, err := speech.Voice(probe, voice.Request{Op: "status"})
	done()
	if err != nil || !ready.Ready || !current() || ctx.Err() != nil {
		http.Error(w, "voice unavailable", 503)
		return
	}
	p := &phoneCall{id: hex.EncodeToString(call.ID[:]), ctx: ctx, target: target, speech: speech, current: current, next: 1,
		talk: newPhoneTalk(ctx, cancel, target, speech, current)}
	c.mu.Lock()
	p.talk.mu.Lock()
	p.talk.assistant = r.Header.Get("X-Raygent-Assistant") == "1"
	p.talk.mu.Unlock()
	c.phone = p
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		if c.phone == p {
			c.phone = nil
		}
		c.mu.Unlock()
	}()
	w.Header().Set("X-Raygent-Call", p.id)
	w.Header().Set("X-Raygent-Max-Seconds", strconv.Itoa(max(15, ready.MaxSeconds)))
	w.Header().Set("Content-Type", "application/octet-stream")
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for next := []byte{frameAlive}; current() && ctx.Err() == nil; {
		if _, err := w.Write(next); err != nil {
			return
		}
		w.(http.Flusher).Flush()
		select {
		case <-ctx.Done():
			return
		case next = <-p.talk.out:
		case <-p.talk.phase:
			next = p.talk.phaseFrame()
		case <-ticker.C:
			next = []byte{frameAlive}
		}
	}
}

// turn accepts an utterance once, in order, and answers as soon as it was understood and
// passed on: 200, or 204 when it held no words. What Raygent says comes over the held response,
// however long the work takes. A reconnect never retries a prompt or plays an old response.
func (c *androidVoiceControl) turn(w http.ResponseWriter, r *http.Request) {
	seq, err := strconv.Atoi(r.Header.Get("X-Raygent-Turn"))
	c.mu.Lock()
	p := c.phone
	if err != nil || p == nil || p.id != r.Header.Get("X-Raygent-Call") || p.busy || p.next != seq || p.ctx.Err() != nil || !p.current() {
		c.mu.Unlock()
		http.Error(w, "call unavailable", 409)
		return
	}
	p.busy = true
	p.next++
	c.mu.Unlock()
	defer func() { c.mu.Lock(); p.busy = false; c.mu.Unlock() }()
	// The limit covers recognition and delivery, never the work itself.
	ctx, cancel := context.WithTimeout(core.WithZone(p.ctx, r.Header.Get("X-Raygent-Zone")), 90*time.Second)
	defer cancel()
	detach := context.AfterFunc(r.Context(), cancel)
	defer detach()
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, voice.MaxWAV))
	if err != nil || !voice.ValidWAV(data) {
		http.Error(w, "invalid audio", 400)
		return
	}
	live := func() bool { return ctx.Err() == nil && p.current() }
	var heard voice.Result
	for try := 0; try < 2 && live(); try++ { // recognition has no side effect
		if heard, err = p.speech.Voice(ctx, voice.Request{Op: "transcribe", WAV: data, Terms: c.app.voiceTerms(ctx)}); err == nil && heard.Error == "" {
			break
		}
	}
	if !live() {
		http.Error(w, "voice turn unavailable", 503)
		return
	}
	if err != nil || heard.Error != "" {
		p.talk.mu.Lock()
		p.talk.sayLocked("I could not make that out. Please say it again.")
		p.talk.mu.Unlock()
		w.WriteHeader(204)
		return
	}
	text := strings.TrimSpace(heard.Text)
	if text == "" {
		w.WriteHeader(204)
		return
	}
	p.talk.heard(ctx, text)
	w.WriteHeader(200)
}

// Piper writes mono signed 16-bit RIFF at the voice model's own rate.
// Skip bounded ancillary chunks and interpolate to the native 16 kHz clock.
func playbackPCM(b []byte) ([]byte, error) {
	bad := errors.New("invalid speech audio")
	if len(b) < 44 || len(b) > voice.MaxOutput || string(b[:4]) != "RIFF" || string(b[8:12]) != "WAVE" {
		return nil, bad
	}
	u := binary.LittleEndian
	rate := 0
	for b = b[12:]; len(b) >= 8; {
		n := int(u.Uint32(b[4:8]))
		if n < 0 || n > len(b)-8 {
			return nil, bad
		}
		chunk := b[8 : 8+n]
		switch string(b[:4]) {
		case "fmt ":
			if n < 16 || u.Uint16(chunk) != 1 || u.Uint16(chunk[2:]) != 1 || u.Uint16(chunk[14:]) != 16 {
				return nil, bad
			}
			rate = int(u.Uint32(chunk[4:]))
		case "data":
			if n < 2 || n%2 != 0 || rate < 8000 || rate > 48000 || n > rate*2*120 {
				return nil, bad
			}
			samples := n / 2
			result := make([]byte, 2*int(int64(samples)*16000/int64(rate)))
			sample := func(i int) int { return int(int16(u.Uint16(chunk[i*2:]))) }
			for i := 0; i < len(result)/2; i++ {
				pos := int64(i) * int64(rate)
				j, f := int(pos/16000), int(pos%16000)
				v := (sample(j)*(16000-f) + sample(min(j+1, samples-1))*f) / 16000
				u.PutUint16(result[2*i:], uint16(v))
			}
			return result, nil
		}
		b = b[8+n:]
		if n%2 == 1 && len(b) > 0 {
			b = b[1:]
		}
	}
	return nil, bad
}
