package voice

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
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

func TestSpeechModel(t *testing.T) {
	dir := t.TempDir()
	q := Request{Op: "transcribe", WAV: make([]byte, 44+8*32000)}
	tiny := filepath.Join(dir, "ggml-tiny.en-q5_1.bin")
	base := filepath.Join(dir, "ggml-base.en-q5_1.bin")
	if SpeechModel(dir, true, q, 2) != tiny {
		t.Fatal("older package must use Tiny")
	}
	if err := os.WriteFile(base, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if SpeechModel(dir, false, q, 4) != tiny || SpeechModel(dir, true, q, 2) != base {
		t.Fatal("short command")
	}
	q.Preview = true
	if SpeechModel(dir, true, q, 2) != tiny {
		t.Fatal("preview")
	}
	q.Preview = false
	q.WAV = append(q.WAV, 0, 0)
	if SpeechModel(dir, true, q, 2) != tiny {
		t.Fatal("long utterance")
	}
	q.WAV = testWAV(11)
	if SpeechModel(dir, true, q, 4) != base || SpeechModel(dir, true, q, 3) != tiny || SpeechModel(dir, false, q, 4) != tiny {
		t.Fatal("only accelerated finals with a full pool should extend to 11 seconds")
	}
	q.Preview = true
	if SpeechModel(dir, true, q, 4) != tiny {
		t.Fatal("extended preview")
	}
	q.Preview = false
	q.WAV = append(q.WAV, 0, 0)
	if SpeechModel(dir, true, q, 4) != tiny {
		t.Fatal("beyond the measured window")
	}
}
