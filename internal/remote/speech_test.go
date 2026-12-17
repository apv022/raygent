package remote

import (
	"context"
	"net"
	"os"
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
