package remote

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/voice"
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
	if err != nil || !status.Kokoro {
		t.Fatal("missing paired pack", err)
	}
	<-closed
	req := voice.Request{Op: "speak", Text: "An interrupted sentence must not play after cancellation.", Engine: "kokoro"}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	r, err := client.Voice(ctx, req)
	if err == nil || len(r.WAV) != 0 {
		t.Fatal("did not cancel")
	}
	select {
	case <-closed:
		t.Log("runner closed after", time.Since(start))
	case <-time.After(time.Second):
		t.Fatal("runner did not stop")
	}
	req.Text = "Here is the new reply."
	r, err = client.Voice(t.Context(), req)
	if err != nil || len(r.WAV) < 46 || string(r.WAV[:4]) != "RIFF" {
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
