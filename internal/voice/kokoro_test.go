package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestOptionalPack(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if pack() != "" {
		t.Fatal("unexpected pack")
	}
	for _, text := range []string{"test", "\x00", " ", strings.Repeat("a", MaxText+1)} {
		if _, e := kokoro(t.Context(), text); e == nil {
			t.Fatal("accepted invalid input or missing pack")
		}
	}
}

// Run the compiled test next to the bundled voice directory. The optional
// load fixture is a mono 16 kHz WAV. Compare one-chunk lookahead, excluding
// transport and output-device latency.
func TestSpeechPack(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_SPEECH") != "1" {
		t.Skip("requires speech pack")
	}
	defer stopWorker()
	exe, _ := os.Executable()
	dir := filepath.Join(filepath.Dir(exe), "voice")
	if wav := os.Getenv("RAYGENT_WHISPER_LOAD"); wav != "" {
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		defer func() { cancel(); <-done }()
		go func() {
			defer close(done)
			for ctx.Err() == nil {
				cmd := exec.CommandContext(ctx, filepath.Join(dir, "whisper", "whisper-avx2"), "-m", filepath.Join(dir, "ggml-tiny.en-q5_1.bin"), "-f", wav, "-nt", "-t", "2")
				if e := cmd.Run(); e != nil && ctx.Err() == nil {
					t.Error(e)
					return
				}
			}
		}()
	}
	for _, engine := range []string{"", "kokoro"} {
		for _, parts := range [][]string{{"The meeting starts at ten."}, {"The meeting starts at ten.", "Your notes are ready for review.", "We can go over the schedule together.", "The room is available until noon."}} {
			stopWorker()
			for round := 0; round < 3; round++ {
				var play, elapsed, start, total, gap, lead float64
				for i, text := range parts {
					before := time.Now()
					res, e := Local(t.Context(), Request{Engine: engine, Op: "speak", Text: text})
					d := time.Since(before).Seconds()
					if e != nil {
						t.Fatal(e)
					}
					b := res.WAV
					rate := float64(binary.LittleEndian.Uint32(b[24:]))
					duration := float64(len(b)-44) / 2 / rate
					if i == 0 {
						for j := 44; j+1 < len(b); j += 2 {
							v := int16(binary.LittleEndian.Uint16(b[j:]))
							if v > 327 || v < -327 {
								lead = float64(j-44) / 2 / rate
								start = d + lead
								break
							}
						}
						if start == 0 {
							t.Fatal("silence")
						}
					} else {
						gap += max(0, d-play)
					}
					play = duration
					elapsed += d
					total += duration
				}
				t.Logf("%q chunks=%d round=%d onset=%.3f lead=%.3f RTF=%.3f gap=%.3f", engine, len(parts), round, start, lead, elapsed/total, gap)
			}
		}
		for _, cold := range []bool{false, true} {
			if cold {
				stopWorker()
			}
			ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
			before := time.Now()
			r, e := Local(ctx, Request{Engine: engine, Op: "speak", Text: "The room is available until noon."})
			cancel()
			if e == nil || len(r.WAV) > 0 || !errors.Is(ctx.Err(), context.DeadlineExceeded) || warm != nil {
				t.Fatal("cancel failed", e)
			}
			t.Logf("%q cold=%v cancellation overhead %v", engine, cold, time.Since(before)-100*time.Millisecond)
		}
	}
}

// Exercise the warm-worker protocol on CI without the optional model.
func TestWorkerProtocol(t *testing.T) {
	if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		t.Skip("Linux x64 worker")
	}
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "raygent", "kokoro-v1")
	for _, name := range []string{"model.onnx", "tokens.txt", "voices.bin", "lib/libsherpa-onnx-c-api.so", "lib/libonnxruntime.so", "espeak-ng-data/phontab", "worker"} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		data := "fixture"
		if name == "worker" {
			data = `#!/bin/sh
while IFS= read -r line; do
 case "$line" in
    'two words') printf '\002\000\000\000\001\000\002\000' ;;
    stop) read -r ignored ;;
    *) printf '\377\377\377\377' ;;
 esac
done
`
		}
		if err := os.WriteFile(file, []byte(data), 0700); err != nil {
			t.Fatal(err)
		}
	}
	defer stopWorker()
	var first *worker
	for i := 0; i < 2; i++ {
		r, e := kokoro(t.Context(), "two\nwords")
		if e != nil || len(r.WAV) != 48 || binary.LittleEndian.Uint32(r.WAV[24:]) != 24000 || r.WAV[46] != 2 {
			t.Fatal(e)
		}
		if i == 1 && warm != first {
			t.Fatal("worker restarted")
		}
		first = warm
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if _, e := kokoro(ctx, "stop"); !errors.Is(e, context.DeadlineExceeded) || warm != nil {
		t.Fatal("worker survived cancellation", e)
	}
	if _, e := kokoro(t.Context(), "bad"); e == nil || warm != nil {
		t.Fatal("oversize accepted")
	}
	if _, e := kokoro(t.Context(), "two words"); e != nil {
		t.Fatal(e)
	}
}

func TestKokoroWAVPadding(t *testing.T) {
	for _, tc := range []struct{ zeros, drop int }{{0, 0}, {240, 0}, {480, 0}, {4800, 4320}, {6000, 0}} {
		pcm := make([]byte, tc.zeros*2)
		// A one-bit signal, an internal pause and a negative sample must all survive.
		pcm = append(pcm, 1, 0, 0, 0, 0, 0, 255, 255)
		wav := kokoroWAV(append(make([]byte, 44), pcm...))
		le := binary.LittleEndian
		if !bytes.Equal(wav[44:], pcm[2*tc.drop:]) {
			t.Fatalf("changed samples for %d leading samples", tc.zeros)
		}
		if string(wav[:4]) != "RIFF" || int(le.Uint32(wav[4:])) != len(wav)-8 ||
			int(le.Uint32(wav[40:])) != len(wav)-44 || le.Uint32(wav[24:]) != 24000 {
			t.Fatalf("bad output for %d leading samples", tc.zeros)
		}
	}
}
