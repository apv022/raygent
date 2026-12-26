package solapp

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type fixturePhone struct {
	core.Core
	t             *testing.T
	revoked       atomic.Bool
	mu            sync.Mutex
	keys          []string
	played, heard int
	blocking      chan struct{}
	paired        core.Core
}

// Speech is a local PCM fixture. The rest crosses the real paired Chat protocol.
type pairedSpeech struct {
	core.Core
	voice.Service
}

func (p *fixturePhone) PhoneRunner(_ context.Context, host string) (core.Core, func() bool) {
	if host != "anchor" {
		return nil, nil
	}
	return pairedSpeech{p.paired, p}, func() bool { return !p.revoked.Load() }
}

func fixtureWAV(rate int) []byte {
	b := make([]byte, 44+rate/5)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	u := binary.LittleEndian
	for i, v := range map[int]int{4: len(b) - 8, 16: 16, 24: rate, 28: 2 * rate, 40: len(b) - 44} {
		u.PutUint32(b[i:], uint32(v))
	}
	b[20], b[22], b[32], b[34] = 1, 1, 2, 16
	b[44] = 42
	return b
}

func (p *fixturePhone) Voice(ctx context.Context, q voice.Request) (voice.Result, error) {
	switch q.Op {
	case "status":
		return voice.Result{Ready: true}, nil
	case "transcribe":
		if !voice.ValidWAV(q.WAV) || bytes.Count(q.WAV[44:], []byte{0}) == len(q.WAV)-44 {
			p.t.Error("expected nonzero PCM")
		}
		p.mu.Lock()
		p.heard++
		blocking := p.blocking
		p.mu.Unlock()
		if blocking != nil {
			close(blocking)
			<-ctx.Done()
			return voice.Result{}, ctx.Err()
		}
		return voice.Result{Text: "same words"}, nil
	case "speak":
		if q.Text != "synthetic answer" {
			p.t.Error("response not from provider")
		}
		p.mu.Lock()
		p.played++
		p.mu.Unlock()
		return voice.Result{WAV: fixtureWAV(22050)}, nil
	}
	panic("unexpected speech op")
}

func (p *fixturePhone) Start(ctx context.Context, s core.NewSession) (core.SessionInfo, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paired != nil && core.Zone(ctx) != "America/Vancouver" {
		p.t.Error("missing start zone")
	}
	if len(p.keys) != 0 || s.Mode != core.ModeChat || s.Prompt != "same words\n\n(Spoken on a voice call.)" || len(s.RequestID) != 32 {
		p.t.Error("invalid start")
	}
	p.keys = append(p.keys, s.RequestID)
	return core.SessionInfo{ID: "fixture-chat", Mode: core.ModeChat}, nil
}
func (p *fixturePhone) Prompt(ctx context.Context, id core.SessionID, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.paired != nil && core.Zone(ctx) != "America/Vancouver" {
		p.t.Error("missing prompt zone")
	}
	key := core.RequestID(ctx)
	if id != "fixture-chat" || len(p.keys) != 1 || key == p.keys[0] || len(key) != 32 || !strings.HasPrefix(text, "same words") {
		p.t.Error("wrong follow-up")
	}
	p.keys = append(p.keys, key)
	return nil
}
func (p *fixturePhone) Wait(ctx context.Context, id core.SessionID) (string, error) {
	if id != "fixture-chat" {
		p.t.Error("wrong session")
	}
	return "synthetic answer", nil
}

func TestPhonePCMWithJava(t *testing.T) {
	classes := os.Getenv("RAYGENT_PHONE_CLASSES")
	if classes == "" {
		t.Skip("run android/test.sh to compile the native Java client")
	}
	p := &fixturePhone{t: t, Core: fakecore.New("phone", fakecore.Options{})}
	owner := memsol.New().AddPerson("owner")
	phone := owner.AddDevice("phone", false)
	owner.OnDial("raygent", func(conn net.Conn, caller sol.Caller, _ string) { remote.ServeConn(t.Context(), p, conn, caller) })
	p.paired = remote.NewClient(remote.Dialer(phone.Client("raygent"), owner.ID, owner.Devices[0].ID), "anchor")
	a := New(nil, Config{Core: p, Settings: voiceControlSettings{}})
	a.dev = "phone"
	s := httptest.NewUnstartedServer(nil)
	s.Config.Handler = a.AndroidExternalHandler(s.Listener.Addr().String(), "fixture", "native-fixture")
	s.Start()
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Getenv("RAYGENT_TEST_JAVA"), "-Duser.timezone=America/Vancouver", "-Dsun.net.http.allowRestrictedHeaders=true", "-cp", classes, "app.raygent.PhoneConversationTest", s.URL)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v %s", err, out)
	}
	t.Log(string(out))
	p.mu.Lock()
	p.blocking = make(chan struct{})
	p.mu.Unlock()
	cmd = exec.CommandContext(ctx, os.Getenv("RAYGENT_TEST_JAVA"), "-Duser.timezone=America/Vancouver", "-Dsun.net.http.allowRestrictedHeaders=true", "-cp", classes, "app.raygent.PhoneConversationTest", s.URL, "stop")
	signal, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		defer signal.Close()
		select {
		case <-ctx.Done():
		case <-p.blocking:
			_, _ = signal.Write([]byte{1})
		}
	}()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("stop: %v %s", err, out)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.keys) != 2 || p.played != 2 || p.heard != 3 {
		t.Fatalf("prompts %d playback %d transcriptions %d", len(p.keys), p.played, p.heard)
	}
}

func TestPhoneTurnStopAndReplay(t *testing.T) {
	for _, block := range []bool{false, true} {
		p := &fixturePhone{t: t}
		if block {
			p.blocking = make(chan struct{})
		}
		ctx, cancel := context.WithCancel(t.Context())
		c := &androidVoiceControl{phone: &phoneCall{ctx: ctx, id: "exact", next: 1, target: p, speech: p, current: func() bool { return !p.revoked.Load() }}}
		send := func(id, seq string) int {
			r := httptest.NewRequest("POST", "/turn", bytes.NewReader(fixtureWAV(16000)))
			r.Header.Set("X-Raygent-Call", id)
			r.Header.Set("X-Raygent-Turn", seq)
			w := httptest.NewRecorder()
			c.turn(w, r)
			res := w.Result()
			defer res.Body.Close()
			if res.StatusCode == 200 {
				b, _ := io.ReadAll(res.Body)
				if len(b) != 3200 {
					t.Error("bad resample")
				}
			}
			return res.StatusCode
		}
		if send("stale", "1") != 409 || send("exact", "2") != 409 {
			t.Fatal("wrong generation or skip accepted")
		}
		result := make(chan int, 1)
		go func() { result <- send("exact", "1") }()
		if block {
			select {
			case <-p.blocking:
			case <-time.After(2 * time.Second):
				t.Fatal("no audio")
			}
			if send("exact", "2") != 409 {
				t.Fatal("concurrent audio admitted")
			}
			cancel()
			if <-result != 503 || len(p.keys) != 0 {
				t.Fatal("Stop allowed a late prompt")
			}
		} else {
			if <-result != http.StatusOK || send("exact", "1") != 409 {
				t.Fatal("replayed turn")
			}
			p.revoked.Store(true)
			if send("exact", "2") != 409 || len(p.keys) != 1 {
				t.Fatal("runner changed")
			}
		}
		cancel()
	}
}
