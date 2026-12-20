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
	if _, err := h.Voice(t.Context(), voice.Request{Op: "transcribe", Binding: original, WAV: []byte("fixture")}); !errors.Is(err, voice.ErrRunnerChanged) || calls != 1 {
		t.Fatalf("rerouted audio: %v %d", err, calls)
	}
}
