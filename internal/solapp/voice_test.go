package solapp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
	"net/http"
	"net/http/httptest"
	"testing"
)

type voiceCore struct {
	*fakecore.Core
	seen voice.Request
}

func (c *voiceCore) Voice(_ context.Context, q voice.Request) (voice.Result, error) {
	c.seen = q
	if q.PCM != nil {
		return voice.Result{}, q.PCM([]byte{42, 0})
	}
	return voice.Result{Ready: true, Text: "heard you"}, nil
}

func TestVoiceHTTP(t *testing.T) {
	c := &voiceCore{Core: fakecore.New("desktop", fakecore.Options{})}
	h := New(nil, Config{Core: c}).Handler()
	request := func(method, route, media, site string, raw []byte, self bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/voice/"+route, bytes.NewReader(raw))
		if self {
			r.Header.Set("Sol-Self", "1")
		}
		r.Header.Set("Content-Type", media)
		r.Header.Set("Sec-Fetch-Site", site)
		r.Header.Set("X-Raygent-Voice-Binding", "runner-fixture")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := request(http.MethodGet, "status", "", "", nil, false); w.Code == 200 {
		t.Fatal("voice exposed to peers")
	}
	w := request(http.MethodGet, "status", "", "", nil, true)
	var st voice.Result
	if w.Code != 200 || json.NewDecoder(w.Body).Decode(&st) != nil || !st.Ready || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("GET status: %d %s", w.Code, w.Body)
	}
	raw := []byte(`{"text":"play this"}`)
	w = request(http.MethodPost, "speak", "application/json", "cross-site", raw, true)
	if w.Code != 403 {
		t.Fatalf("cross-site: %d", w.Code)
	}
	w = request(http.MethodPost, "speak", "application/json", "same-origin", raw, true)
	if w.Code != 200 || c.seen.Text != "play this" || c.seen.Binding != "runner-fixture" || w.Header().Get("Content-Type") != "application/vnd.raygent.pcm" || !w.Flushed || !bytes.Equal(w.Body.Bytes(), []byte{2, 0, 0, 0, 42, 0, 0, 0, 0, 0}) {
		t.Fatalf("speak: %d %s", w.Code, w.Body)
	}

	for _, old := range []string{"piper", "kokoro"} {
		w = request(http.MethodPost, "speak", "application/json", "same-origin", []byte(`{"text":"hello","engine":"`+old+`"}`), true)
		if w.Code != 200 || c.seen.Selection != phonon.Default() {
			t.Fatal(old, "did not migrate to Toby")
		}
	}
	for _, bad := range []string{
		`{"text":"hello","engine":"unavailable"}`,
		`{"text":"hello","engine":"piper","model":"31m-en","voice":"D6COLz20Hw7uh3UK"}`,
		`{"text":"hello","model":"40m-fr","voice":"dME3IWyZBvmh1n1q"}`,
		`{"text":"hello","voice":"../file"}`,
		`{"text":"hello"}{}`,
	} {
		if w := request(http.MethodPost, "speak", "application/json", "same-origin", []byte(bad), true); w.Code != 400 {
			t.Fatalf("invalid speech request %q: %d", bad, w.Code)
		}
	}
	b := make([]byte, 46)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	u := binary.LittleEndian
	u.PutUint32(b[4:], 38)
	u.PutUint32(b[16:], 16)
	u.PutUint16(b[20:], 1)
	u.PutUint16(b[22:], 1)
	u.PutUint32(b[24:], 16000)
	u.PutUint32(b[28:], 32000)
	u.PutUint16(b[32:], 2)
	u.PutUint16(b[34:], 16)
	u.PutUint32(b[40:], 2)
	w = request(http.MethodPost, "transcribe", "audio/wav", "same-origin", b, true)
	if w.Code != 200 || !bytes.Equal(c.seen.WAV, b) {
		t.Fatalf("transcribe: %d %s", w.Code, w.Body)
	}
	for _, size := range []int{44 + 30*32000, voice.MaxWAV, voice.MaxWAV + 2} {
		long := make([]byte, size)
		copy(long, b)
		u.PutUint32(long[4:], uint32(size-8))
		u.PutUint32(long[40:], uint32(size-44))
		w = request(http.MethodPost, "transcribe", "audio/wav", "same-origin", long, true)
		if (w.Code == 200) != (size <= voice.MaxWAV) {
			t.Fatalf("WAV size %d: %d", size, w.Code)
		}
	}
	b[20] = 3
	w = request(http.MethodPost, "transcribe", "audio/wav", "same-origin", b, true)
	if w.Code != 400 {
		t.Fatalf("invalid WAV: %d", w.Code)
	}
}

type namedSettings struct{ SettingsPanel }

func (namedSettings) Settings(context.Context) (map[string]any, error) {
	return map[string]any{"agent_name": "Jarvis"}, nil
}

// flakyCore is a voice provider that is offline, then stalls, then answers.
type flakyCore struct {
	*fakecore.Core
	calls int
	seen  []voice.Request
}

func (c *flakyCore) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	c.calls++
	c.seen = append(c.seen, q)
	switch c.calls {
	case 1:
		return voice.Result{Error: "The selected execution device is unavailable."}, nil
	case 2:
		return voice.Result{}, voice.ErrStalled
	}
	return voice.Result{Text: "How many folders are in my SolDrive?"}, nil
}

func TestVoiceTermsAndProviderRecovery(t *testing.T) {
	c := &flakyCore{Core: fakecore.New("desktop", fakecore.Options{})}
	h := New(nil, Config{Core: c, Settings: namedSettings{}}).Handler()
	post := func(preview bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/voice/transcribe", bytes.NewReader(okWAV()))
		r.Header.Set("Sol-Self", "1")
		r.Header.Set("Content-Type", "audio/wav")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		if preview {
			r.Header.Set("X-Raygent-Preview", "1")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	errorOf := func(w *httptest.ResponseRecorder) string {
		var out map[string]string
		_ = json.NewDecoder(w.Body).Decode(&out)
		return out["error"]
	}
	if w := post(false); w.Code != 503 || errorOf(w) != "The selected execution device is unavailable." {
		t.Fatalf("offline runner: %d", w.Code)
	}
	if w := post(true); w.Code != 503 || errorOf(w) != voice.ErrStalled.Error() {
		t.Fatalf("stalled provider: %d", w.Code)
	}
	w := post(false)
	if w.Code != 200 || errorOf(w) != "" {
		t.Fatalf("recovered: %d", w.Code)
	}
	if len(c.seen[0].Terms) != 1 || c.seen[0].Terms[0] != "Jarvis" || len(c.seen[1].Terms) != 0 || !c.seen[1].Preview {
		t.Fatalf("terms: final %q preview %q", c.seen[0].Terms, c.seen[1].Terms)
	}
}

func okWAV() []byte {
	b := make([]byte, 44+3200)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	u := binary.LittleEndian
	u.PutUint32(b[4:], uint32(len(b)-8))
	u.PutUint32(b[16:], 16)
	u.PutUint16(b[20:], 1)
	u.PutUint16(b[22:], 1)
	u.PutUint32(b[24:], 16000)
	u.PutUint32(b[28:], 32000)
	u.PutUint16(b[32:], 2)
	u.PutUint16(b[34:], 16)
	u.PutUint32(b[40:], 3200)
	return b
}
