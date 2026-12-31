package voice

import (
	"bytes"
	"context"
	"os"

	"strings"
	"testing"
)

// Run the compiled test from beside the packaged CLI with a short 16 kHz fixture.
func TestPackagedVoiceRoundTrip(t *testing.T) {
	file := os.Getenv("RAYGENT_VOICE_TEST_WAV")
	if file == "" {
		t.Skip("set RAYGENT_VOICE_TEST_WAV and run from the packaged app")
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidWAV(b) {
		t.Fatal("fixture must be canonical mono 16 kHz PCM WAV")
	}
	ctx := context.Background()
	st, err := Local(ctx, Request{Op: "status"})
	if err != nil || !st.Ready {
		t.Fatalf("package not ready: %+v %v", st, err)
	}
	trans, err := Local(ctx, Request{Op: "transcribe", WAV: b})
	if err != nil || !strings.Contains(strings.ToLower(trans.Text), "fellow americans") {
		t.Fatalf("unexpected transcription: %q %v", trans.Text, err)
	}
	spoken, err := Local(ctx, Request{Op: "speak", Text: "Raygent speech checks both microphones and speakers."})
	if err != nil || len(spoken.WAV) < 10000 || !bytes.HasPrefix(spoken.WAV, []byte("RIFF")) {
		t.Fatalf("invalid synthesis: %d bytes %v", len(spoken.WAV), err)
	}
	if out := os.Getenv("RAYGENT_VOICE_TEST_OUT"); out != "" {
		if err := os.WriteFile(out, spoken.WAV, 0600); err != nil {
			t.Fatal(err)
		}
	}
}
