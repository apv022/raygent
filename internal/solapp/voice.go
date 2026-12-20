package solapp

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"path"
	"strings"

	"github.com/apv022/raygent/internal/voice"
)

func (a *App) handleVoice(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	send := func(status int, v any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(v) }
	bad := func(status int, msg string) { send(status, map[string]string{"error": msg}) }
	q := voice.Request{Op: path.Base(r.URL.Path)}
	if r.Method == http.MethodPost {
		media, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" || r.Header.Get("Sec-Fetch-Site") == "same-site" {
			bad(403, "Only same-origin voice calls are allowed.")
			return
		}
		switch q.Op {
		case "transcribe":
			if media != "audio/wav" {
				bad(415, "Expected WAV audio.")
				return
			}
			b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, voice.MaxWAV))
			if err != nil || !voice.ValidWAV(b) {
				bad(400, "Expected up to 45 seconds of mono 16 kHz PCM WAV.")
				return
			}
			q.Binding = r.Header.Get("X-Raygent-Voice-Binding")
			q.WAV = b
			q.Preview = r.Header.Get("X-Raygent-Preview") == "1"
			if !q.Preview {
				q.Terms = a.voiceTerms(r.Context())
			}
		case "speak":
			if media != "application/json" {
				bad(415, "Expected JSON speech text.")
				return
			}
			var in struct {
				Text   string `json:"text"`
				Engine string `json:"engine"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, voice.MaxText*6+64))
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF || len(in.Text) > voice.MaxText || strings.TrimSpace(in.Text) == "" {
				bad(400, "Invalid speech text.")
				return
			}
			q.Text = in.Text
			q.Engine = in.Engine
		}
	}
	engine := voice.Local
	if svc, ok := a.cfg.Core.(voice.Service); ok {
		engine = svc.Voice
	}
	out, err := engine(r.Context(), q)
	if err == voice.ErrRunnerChanged {
		bad(http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		bad(503, err.Error())
		return
	}
	if q.Op == "speak" {
		if len(out.WAV) == 0 {
			bad(503, out.Error)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		_, _ = w.Write(out.WAV)
		return
	}
	if q.Op == "transcribe" && out.Error != "" {
		bad(503, out.Error)
		return
	}
	if q.Op == "transcribe" {
		send(200, map[string]string{"text": out.Text})
		return
	}
	send(200, out)
}

// voiceTerms is the owner's chosen agent name from this node's settings,
// the only extra word recognition is biased toward. It never comes from
// the request, a file or a transcript.
func (a *App) voiceTerms(ctx context.Context) []string {
	if a == nil {
		return nil
	}
	// Reading the name never needs the settings panel's device or rule lists.
	if h, ok := a.cfg.Core.(interface{ VoiceName() string }); ok {
		return voice.CleanTerms([]string{h.VoiceName()})
	}
	if a.cfg.Settings == nil {
		return nil
	}
	st, err := a.cfg.Settings.Settings(ctx)
	if err != nil {
		return nil
	}
	if name, ok := st["agent_name"].(string); ok && name != "" {
		return voice.CleanTerms([]string{name})
	}
	return nil
}
