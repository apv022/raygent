package appcore

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/solapp"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type phononRunner struct{ *fakecore.Core }

func (r phononRunner) Hello(context.Context) remote.Info { return remote.Info{ModelConfigured: true} }
func (r phononRunner) Start(context.Context, core.NewSession) (core.SessionInfo, error) {
	return core.SessionInfo{ID: "test-chat", Mode: core.ModeChat}, nil
}
func (r phononRunner) Events(ctx context.Context, _ core.SessionID, _ int64) (<-chan core.Event, error) {
	ch := make(chan core.Event, 1)
	// Never deliver Done. Audio must arrive before generation ends.
	ch <- core.Event{Seq: 1, Session: "test-chat", Type: core.EvText, Text: "Wait, really? "}
	context.AfterFunc(ctx, func() { close(ch) })
	return ch, nil
}

type phoneSettings struct{ solapp.SettingsPanel }

func (phoneSettings) Settings(context.Context) (map[string]any, error) {
	return map[string]any{"host": "studio", "host_auto": false}, nil
}

// Observe only the first request header in this synthetic, in-memory test.
// Assert the actual preset sent to the runner independently of UI labels.
type presetProbe struct {
	net.Conn
	line []byte
	seen chan<- phonon.Selection
}

func (p *presetProbe) Read(b []byte) (int, error) {
	n, err := p.Conn.Read(b)
	if p.seen != nil && n > 0 {
		p.line = append(p.line, b[:min(n, 2048)]...)
		if i := bytes.IndexByte(p.line, '\n'); i >= 0 || len(p.line) >= 2048 {
			var in struct {
				Voice *voice.Request `json:"voice"`
			}
			if i >= 0 && json.Unmarshal(p.line[:i], &in) == nil && in.Voice != nil && in.Voice.Op == "speak" {
				p.seen <- in.Voice.Selection
			}
			p.line = nil
			p.seen = nil
		}
	}
	return n, err
}

// Run the test binary beside the packaged CLI. Only Sol, the chat model and
// the audio devices are simulated. Both native speech helpers are real.
func TestPairedPhononChoice(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_SPEECH") != "1" {
		t.Skip("requires the packaged helpers")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	owner := memsol.New().AddPerson("owner")
	device := owner.AddDevice("phone", false)
	api := device.Client("raygent")
	runner := phononRunner{fakecore.New("studio", fakecore.Options{})}
	seen := make(chan phonon.Selection, 8)
	owner.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) {
		remote.ServeConn(ctx, runner, &presetProbe{Conn: conn, seen: seen}, caller)
	})
	h := &hotCore{c: remote.NewClient(remote.Dialer(api, owner.ID, owner.Devices[0].ID), "studio"), remoteOn: "studio", phoneHost: "studio", paths: config.Paths{ConfigDir: t.TempDir(), Node: "test"}}
	app := solapp.New(api, solapp.Config{Core: h, Settings: phoneSettings{}})
	if err := app.Start(ctx); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewUnstartedServer(nil)
	s.Config.Handler = app.AndroidExternalHandler(s.Listener.Addr().String(), "fixture", "native-fixture")
	s.Start()
	defer s.Close()
	defer cancel()
	var binding, id string
	call := func(path string, body []byte, code int) *http.Response {
		t.Helper()
		method := http.MethodPost
		if body == nil {
			method = http.MethodGet
		}
		r, err := http.NewRequestWithContext(ctx, method, s.URL+"/api/"+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.AddCookie(&http.Cookie{Name: solapp.UICookie, Value: "fixture"})
		r.Header.Set("Origin", s.URL)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Raygent-Voice-Binding", binding)
		if path == "voice/select" {
			r.Header.Set("X-Raygent-Settings", "model")
		}
		if strings.HasPrefix(path, "android/") {
			r.Header.Set("X-Raygent-Native-Voice", "native-fixture")
		}
		if strings.HasSuffix(path, "/turn") {
			r.Header.Set("X-Raygent-Call", id)
			r.Header.Set("X-Raygent-Turn", "1")
			r.Header.Set("Content-Type", "audio/wav")
		}
		resp, err := s.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != code {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
			resp.Body.Close()
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		return resp
	}
	status := func() phonon.Selection {
		resp := call("voice/status", nil, 200)
		defer resp.Body.Close()
		var st voice.Result
		if err := json.NewDecoder(resp.Body).Decode(&st); err != nil || !st.Ready || st.Binding == "" {
			t.Fatal("missing ready status", err, st.Error)
		}
		binding = st.Binding
		return st.Selection
	}
	if status() != phonon.Default() {
		t.Fatal("did not start on Toby")
	}
	brooklyn := phonon.Selection{Model: phonon.English, Voice: "D6COLz20Hw7uh3UK"}
	sample := call("voice/speak", []byte(`{"model":"31m-en","voice":"D6COLz20Hw7uh3UK","text":"Wait, really?"}`), 200)
	var preview []byte
	err := voice.ReadPCM(sample.Body, func(b []byte) error { preview = append(preview, b...); return nil })
	n := len(preview)
	sample.Body.Close()
	if err != nil || n < 12000 || len(seen) != 1 || <-seen != brooklyn || status() != phonon.Default() {
		t.Fatal("preview was missing, substituted or changed preferences", n, err)
	}
	choice, _ := json.Marshal(brooklyn)
	valid := binding
	binding = "stale"
	call("voice/select", choice, 409).Body.Close()
	binding = valid
	call("voice/select", []byte(`{"model":"40m-fr","voice":"D6COLz20Hw7uh3UK"}`), 400).Body.Close()
	if status() != phonon.Default() {
		t.Fatal("stale binding changed the selection")
	}
	call("voice/select", choice, 200).Body.Close()
	if status() != brooklyn || phonon.Load(h.paths.ConfigDir) != brooklyn {
		t.Fatal("choice did not persist")
	}
	const native = "android/voice-control/"
	ticket := call(native+"ticket", []byte("{}"), 200)
	ticket.Body.Close()
	hold := call(native+"hold", []byte(`{"runner":"studio","audio":true,"ticket":"`+ticket.Header.Get("X-Raygent-Ticket")+`"}`), 200)
	defer hold.Body.Close()
	id = hold.Header.Get("X-Raygent-Call")
	if _, err := hex.DecodeString(id); err != nil || len(id) != 32 || hold.Header.Get("X-Raygent-Playback-Rate") != "24000" {
		t.Fatal("invalid native stream")
	}

	var pcm []byte
	_, err = voice.Local(ctx, voice.Request{Op: "speak", Text: "How many folders are in my SolDrive?", PCM: func(p []byte) error { pcm = append(pcm, p...); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	// Synthetic microphone at the phone's native 16 kHz.
	wav := make([]byte, 44+2*(len(pcm)/3+16000))
	copy(wav, "RIFF")
	copy(wav[8:], "WAVEfmt ")
	copy(wav[36:], "data")
	for i, v := range map[int]int{4: len(wav) - 8, 16: 16, 24: 16000, 28: 32000, 40: len(wav) - 44} {
		binary.LittleEndian.PutUint32(wav[i:], uint32(v))
	}
	wav[20], wav[22], wav[32], wav[34] = 1, 1, 2, 16
	for i := 0; i < len(pcm)/3; i++ {
		copy(wav[44+6400+2*i:], pcm[2*(3*i/2):2*(3*i/2)+2])
	}
	call(native+"turn", wav, 200).Body.Close()
	cut := false
	var spoken []byte
	for {
		var kind [1]byte
		if _, err := io.ReadFull(hold.Body, kind[:]); err != nil {
			t.Fatal(err)
		}
		switch kind[0] {
		case 1, 4:
		case 3:
			if _, err := io.ReadFull(hold.Body, kind[:]); err != nil {
				t.Fatal(err)
			}
			if _, err := io.CopyN(io.Discard, hold.Body, int64(kind[0])); err != nil {
				t.Fatal(err)
			}
		case 2:
			var size uint32
			if binary.Read(hold.Body, binary.BigEndian, &size) != nil || size == 0 || size > voice.MaxFrame || size%2 != 0 {
				t.Fatal("invalid PCM")
			}
			block := make([]byte, size)
			if _, err := io.ReadFull(hold.Body, block); err != nil {
				t.Fatal(err)
			}
			if !cut {
				spoken = append(spoken, block...)
				if len(spoken) < 3*voice.MaxFrame {
					continue
				}
				if len(spoken) > len(preview) || !bytes.Equal(spoken, preview[:len(spoken)]) || bytes.Equal(spoken, make([]byte, len(spoken))) {
					t.Fatal("hands-free PCM did not match the native voice preview")
				}
				if len(seen) != 1 || <-seen != brooklyn {
					t.Fatal("hands-free call did not send Brooklyn")
				}
				call(native+"interrupt", []byte(`{"id":"`+id+`"}`), 204).Body.Close()
				cut = true
			}
		case 6:
			if !cut {
				t.Fatal("unexpected cut")
			}
			call(native+"stop", []byte(`{"id":"`+id+`"}`), 204).Body.Close()
			t.Logf("Brooklyn preview %d bytes, saved locally, matched %d native PCM bytes before chat completion, interrupted and ended", n, len(spoken))
			return
		default:
			t.Fatal("invalid native control")
		}
	}
}
