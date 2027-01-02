package remote

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/voice"
	"github.com/apv022/raygent/internal/voice/phonon"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

func TestPairedSpeechPack(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_SPEECH") != "1" {
		t.Skip("requires local pack")
	}
	n := memsol.New()
	me := n.AddPerson("owner")
	phone := me.AddDevice("phone", false)
	closed := make(chan struct{}, 1)
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		ServeConn(t.Context(), nil, conn, caller)
		closed <- struct{}{}
	})
	client := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "runner")
	status, err := client.Voice(t.Context(), voice.Request{Op: "status"})
	if err != nil || !status.Ready || len(status.Packs) == 0 {
		t.Fatal("missing paired pack", err)
	}
	<-closed
	var bytes int
	req := voice.Request{Op: "speak", Text: "An interrupted sentence must not play after cancellation.", PCM: func(b []byte) error { bytes += len(b); return nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	_, err = client.Voice(ctx, req)
	if !errors.Is(err, context.Canceled) {
		t.Fatal("did not cancel")
	}
	select {
	case <-closed:
		t.Log("runner closed after", time.Since(start))
	case <-time.After(time.Second):
		t.Fatal("runner did not stop")
	}
	req.Text = "Here is the new reply."
	bytes = 0
	_, err = client.Voice(t.Context(), req)
	if err != nil || bytes < 10000 {
		t.Fatal("fresh synthesis failed", err)
	}
	<-closed
}

// A runner that drops the connection mid-request fails that one request
// with a clear host error; the next request dials again and is answered.
// Each voice request is its own connection, so nothing is replayed.
func TestSpeechReconnectAfterDrop(t *testing.T) {
	n := memsol.New()
	me := n.AddPerson("owner")
	phone := me.AddDevice("phone", false)
	dials := 0
	me.OnDial("raygent", func(conn net.Conn, caller sol.Caller, path string) {
		dials++
		if dials == 1 {
			conn.Close() // the runner went away before answering
			return
		}
		ServeConn(t.Context(), nil, conn, caller)
	})
	client := NewClient(Dialer(phone.Client("raygent"), me.ID, me.Devices[0].ID), "runner")
	_, err := client.Voice(t.Context(), voice.Request{Op: "transcribe", WAV: make([]byte, 46)})
	var he *HostError
	if !errors.As(err, &he) || he.Kind != KindUnavailable || !strings.Contains(err.Error(), "runner") {
		t.Fatalf("dropped request: %v", err)
	}
	// The test binary has no speech payload, so a healthy runner reports
	// the missing provider as a status, not as a transport failure.
	st, err := client.Voice(t.Context(), voice.Request{Op: "status"})
	if err != nil || st.Ready || !strings.Contains(st.Error, "speech tools") {
		t.Fatalf("after reconnect: %+v %v", st, err)
	}
	if dials != 2 {
		t.Fatalf("dials %d", dials)
	}
}

// Old runners used {ready:true} for a WAV-only engine. Pairing one must
// never offer a choice that would actually play a different voice.
func TestSpeechRequiresStreamingRunner(t *testing.T) {
	for _, body := range []string{
		`{"ready":true,"kokoro":true}`,
		`{"ready":true,"playback":"pcm16le-24000-v1"}`,
		`{"ready":true,"playback":"other","packs":[{"id":"31m-en"}]}`,
	} {
		client := NewClient(func(context.Context) (net.Conn, error) {
			a, b := net.Pipe()
			go func() {
				defer b.Close()
				_, _ = readRequest(bufio.NewReader(b))
				_ = writeLine(b, answer{R: json.RawMessage(body)})
			}()
			return a, nil
		}, "old runner")
		r, err := client.Voice(t.Context(), voice.Request{Op: "status"})
		if err != nil || r.Ready || len(r.Packs) != 0 || !strings.Contains(r.Error, "Update Raygent") {
			t.Fatalf("%s: %+v %v", body, r, err)
		}
	}
}

func TestSpeechMidstreamLossIsNotReplayed(t *testing.T) {
	var n atomic.Int32
	client := NewClient(func(context.Context) (net.Conn, error) {
		attempt := n.Add(1)
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			data, err := readRequest(bufio.NewReader(b))
			var req request
			if err != nil || json.Unmarshal(data, &req) != nil || req.M != streamSpeech || req.Voice == nil || req.Voice.Op != "speak" {
				return
			}
			_ = voice.WriteFrame(b, []byte{byte(attempt), 0})
			if attempt != 1 {
				_ = voice.WriteFrame(b, nil)
			}
		}()
		return a, nil
	}, "test runner")
	var samples []byte
	req := voice.Request{Op: "speak", Text: "Hello.", PCM: func(b []byte) error { samples = append(samples, b[0]); return nil }}
	_, err := client.Voice(t.Context(), req)
	var he *HostError
	if !errors.As(err, &he) || he.Kind != KindUnavailable || n.Load() != 1 || string(samples) != "\x01" {
		t.Fatalf("frames %v, dials %d, error %v", samples, n.Load(), err)
	}
	if _, err = client.Voice(t.Context(), req); err != nil || string(samples) != "\x01\x02" {
		t.Fatal(samples, err)
	}
	req.PCM = func([]byte) error { return io.ErrClosedPipe }
	if _, err = client.Voice(t.Context(), req); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
}

func TestTerminalVoiceScope(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	peer := NewClient(func(context.Context) (net.Conn, error) {
		a, b := net.Pipe()
		go ServeConn(ctx, nil, b, sol.Caller{Self: true})
		return a, nil
	}, "runner")
	if _, err := peer.TerminalVoice(ctx, voice.Request{Op: "status"}); err == nil || !strings.Contains(err.Error(), "terminal voice unavailable") {
		t.Fatal("peer could use a private operation", err)
	}
	for _, q := range []voice.Request{
		{Op: "select", Selection: phonon.Default()},
		{Op: "speak", Selection: phonon.Default(), Text: "Hello"},
		{Op: "status", Terms: []string{"x"}},
		{Op: "validate"}, {Op: "transcribe"}, {Op: "status", Preview: true},
	} {
		if validTerminalVoice(&q, "") {
			t.Fatalf("accepted an unbound or unsupported request: %+v", q)
		}
	}
}
