package solapp

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/voice"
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
	return voice.Result{Ready: true, Text: "heard you", WAV: []byte("fake playback")}, nil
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
	if w.Code != 200 || c.seen.Text != "play this" || w.Header().Get("Content-Type") != "audio/wav" {
		t.Fatalf("speak: %d %s", w.Code, w.Body)
	}
	w = request(http.MethodPost, "speak", "application/json", "same-origin", []byte(`{"text":"hello","engine":"kokoro"}`), true)
	if w.Code != 200 || c.seen.Engine != "kokoro" {
		t.Fatal("lost selected engine")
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
