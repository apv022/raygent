package appcore

import (
	"context"
	"errors"
	"net"
	"testing"

	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/voice"
)

func TestVoiceRetryCannotSwitchRunner(t *testing.T) {
	calls := 0
	dial := func(context.Context) (net.Conn, error) { calls++; return nil, errors.New("offline") }
	h := &hotCore{c: remote.NewClient(dial, "desk"), remoteOn: "desk"}
	_, _ = h.Voice(t.Context(), voice.Request{Op: "status"})
	if calls != 1 || h.voiceBinding == "" {
		t.Fatal("missing binding")
	}
	original := h.voiceBinding
	// Even two devices with the same display name have distinct clients.
	h.c = remote.NewClient(dial, "desk")
	for _, req := range []voice.Request{{Op: "transcribe", Binding: original, WAV: []byte("fixture")}, {Op: "speak", Binding: original, Text: "private reply"}} {
		if _, err := h.Voice(t.Context(), req); !errors.Is(err, voice.ErrRunnerChanged) || calls != 1 {
			t.Fatalf("rerouted speech %s: %v %d", req.Op, err, calls)
		}
	}
}
