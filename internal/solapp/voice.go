package solapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"

	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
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
		q.Binding = r.Header.Get("X-Raygent-Voice-Binding")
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
			q.WAV = b
			q.Preview = r.Header.Get("X-Raygent-Preview") == "1"
			if !q.Preview {
				q.Terms = a.voiceTerms(r.Context())
			}
		case "speak", "select":
			if q.Op == "select" && !ownerSettings(w, r, a) {
				return
			}
			if media != "application/json" {
				bad(415, "Expected JSON speech settings.")
				return
			}
			var in struct {
				Text   string `json:"text"`
				Engine string `json:"engine"` // previous clients
				phonon.Selection
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, voice.MaxText*6+256))
			dec.DisallowUnknownFields()
			if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
				bad(400, "Invalid speech request.")
				return
			}
			q.Text, q.Selection = in.Text, in.Selection
			if (in.Engine == "piper" || in.Engine == "kokoro") && in.Selection == (phonon.Selection{}) && q.Op == "speak" {
				q.Selection = phonon.Default()
			} else if in.Engine != "" && in.Engine != "phonon" {
				bad(400, "Unknown speech engine.")
				return
			}
			if (q.Op == "speak" && !voice.ValidText(q.Text)) ||
				(q.Op == "select" && (q.Text != "" || q.Binding == "")) ||
				((q.Op == "select" || q.Selection != (phonon.Selection{})) && !q.Selection.Known()) {
				bad(400, "Invalid speech text, voice or model.")
				return
			}
		}
	}
	engine := voice.Local
	if svc, ok := a.cfg.Core.(voice.Service); ok {
		engine = svc.Voice
	}
	started := false
	if q.Op == "speak" {
		control := http.NewResponseController(w)
		q.PCM = func(data []byte) error {
			if err := r.Context().Err(); err != nil {
				return err
			}
			if !started {
				w.Header().Set("Content-Type", "application/vnd.raygent.pcm")
				w.Header().Set("X-Raygent-Sample-Rate", "24000")
				started = true
			}
			if err := voice.WriteFrame(w, data); err != nil {
				return err
			}
			return control.Flush()
		}
	}
	out, err := engine(r.Context(), q)
	if started {
		// After the first frame the status is committed. A missing terminal
		// marker means interruption, never append JSON to the PCM stream.
		if err == nil && out.Error == "" && r.Context().Err() == nil {
			_ = voice.WriteFrame(w, nil)
		}
		return
	}
	if errors.Is(err, voice.ErrRunnerChanged) {
		bad(http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		bad(503, err.Error())
		return
	}
	if q.Op != "status" && out.Error != "" {
		bad(503, out.Error)
		return
	}
	if q.Op == "speak" {
		bad(503, "No speech audio was received.")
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
