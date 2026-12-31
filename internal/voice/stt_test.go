package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A test double for the line header and bounded binary body protocol.
func fakePayload(t *testing.T, body string) (Engine, string) {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"voice.onnx", "voice.onnx.json", "piper/piper"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	args := filepath.Join(dir, "args")
	script := "#!/bin/sh\nwhile read -r mode n names; do\nhead -c $n >/dev/null\necho \"$mode $n $names\" > '" + args + "'\n" + body + "\ndone\n"
	if err := os.WriteFile(filepath.Join(dir, "tinyasr"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return Engine{Dir: dir, PreviewTimeout: 2 * time.Second, FinalTimeout: 2 * time.Second, SlotWait: 3 * time.Second}, args
}

func testWAV(seconds float64) []byte {
	b := wavSamples(int(seconds * 16000))
	b[len(b)-2] = 1
	return b
}

func wavSamples(n int) []byte {
	b := make([]byte, 44+2*n)
	u := binary.LittleEndian
	copy(b, "RIFF")
	u.PutUint32(b[4:], uint32(36+2*n))
	copy(b[8:], "WAVEfmt ")
	u.PutUint32(b[16:], 16)
	u.PutUint16(b[20:], 1)
	u.PutUint16(b[22:], 1)
	u.PutUint32(b[24:], 16000)
	u.PutUint32(b[28:], 32000)
	u.PutUint16(b[32:], 2)
	u.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	u.PutUint32(b[40:], uint32(2*n))
	return b
}

func readArgs(t *testing.T, path string) []string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestEngineArgumentsAndCleanup(t *testing.T) {
	e, argsFile := fakePayload(t, `printf ', How many folders are in my Sol Drive? How many folders are in my Sol Drive?\n'`)
	ctx := context.Background()
	out, err := e.Voice(ctx, Request{Op: "transcribe", WAV: testWAV(2), Terms: []string{"Jarvis", "bad;term"}})
	if err != nil || out.Text != "How many folders are in my SolDrive?" {
		t.Fatalf("final: %q %v", out.Text, err)
	}
	args := readArgs(t, argsFile)
	joined := strings.Join(args, " ")
	if !strings.HasPrefix(joined, "F 64000 Jarvis, Raygent, SolDrive") || strings.Contains(joined, "bad;term") {
		t.Fatal(args)
	}
	q := Request{Op: "transcribe", Preview: true, Terms: []string{"Jarvis"}, WAV: testWAV(1)}
	for _, tc := range []struct {
		mode string
		pcm  []byte
	}{
		{"P 32000", q.WAV}, {"A 32000", append(append([]byte(nil), q.WAV...), make([]byte, 32000)...)}, {"P 96000", testWAV(3)},
	} {
		q.WAV = tc.pcm
		binary.LittleEndian.PutUint32(q.WAV[4:], uint32(len(q.WAV)-8))
		binary.LittleEndian.PutUint32(q.WAV[40:], uint32(len(q.WAV)-44))
		if _, err := e.Voice(ctx, q); err != nil {
			t.Fatal(err)
		}
		if got := readArgs(t, argsFile)[0]; got != tc.mode {
			t.Fatalf("got %q, want %s", got, tc.mode)
		}
	}
}

func TestEngineMissingProvider(t *testing.T) {
	e := Engine{Dir: t.TempDir()}
	st, err := e.Voice(context.Background(), Request{Op: "status"})
	if err != nil || st.Ready || st.Error != errMissing.Error() {
		t.Fatalf("status: %+v %v", st, err)
	}
	if _, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); !errors.Is(err, errMissing) {
		t.Fatalf("transcribe: %v", err)
	}
}

func TestEngineFailureFreesSlot(t *testing.T) {
	e, _ := fakePayload(t, `exit 3`)
	if _, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); err == nil || !strings.Contains(err.Error(), "TinyASR") {
		t.Fatalf("crash: %v", err)
	}
	// A failed run must not keep the host's slot.
	ok, _ := fakePayload(t, `echo hello`)
	if out, err := ok.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); err != nil || out.Text != "hello" {
		t.Fatalf("after crash: %q %v", out.Text, err)
	}
}

func TestEngineStallIsStopped(t *testing.T) {
	e, _ := fakePayload(t, `exec sleep 30`)
	e.PreviewTimeout = 300 * time.Millisecond
	start := time.Now()
	_, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1), Preview: true})
	if !errors.Is(err, ErrStalled) || time.Since(start) > 5*time.Second {
		t.Fatalf("stalled preview: %v after %s", err, time.Since(start))
	}
	e.FinalTimeout = 300 * time.Millisecond
	if _, err = e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); !errors.Is(err, ErrStalled) {
		t.Fatalf("stalled final: %v", err)
	}
	// Cancellation by the caller (hang-up, interruption) is not a stall.
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	e.FinalTimeout = 10 * time.Second
	if _, err = e.Voice(ctx, Request{Op: "transcribe", WAV: testWAV(1)}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}

func TestEngineSlotPreviewDropsFinalWaits(t *testing.T) {
	slow, _ := fakePayload(t, `sleep 0.6; echo first`)
	fast, _ := fakePayload(t, `echo final words`)
	done := make(chan error, 1)
	go func() {
		_, err := slow.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)})
		done <- err
	}()
	time.Sleep(150 * time.Millisecond)
	if _, err := fast.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1), Preview: true}); !errors.Is(err, ErrBusy) {
		t.Fatalf("preview while busy: %v", err)
	}
	out, err := fast.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)})
	if err != nil || out.Text != "final words" {
		t.Fatalf("final should wait for the slot: %q %v", out.Text, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// A final gives up with a clear error rather than queueing forever.
	go slow.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)})
	time.Sleep(100 * time.Millisecond)
	fast.SlotWait = 100 * time.Millisecond
	if _, err := fast.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); !errors.Is(err, ErrBusy) {
		t.Fatalf("bounded wait: %v", err)
	}
	time.Sleep(700 * time.Millisecond)
}

func TestEngineRejectsLoopAndNonSpeech(t *testing.T) {
	e, _ := fakePayload(t, `printf '[BLANK_AUDIO]\n'`)
	if out, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); err != nil || out.Text != "" {
		t.Fatalf("silence: %q %v", out.Text, err)
	}
	e, _ = fakePayload(t, `yes 4 | head -40 | tr '\n' ' '; echo`)
	if _, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)}); err == nil {
		t.Fatal("loop accepted")
	}
}

func TestDecoderThreads(t *testing.T) {
	cases := []struct {
		procs int
		load  float64
		want  int
	}{
		{1, 0, 1}, {2, 0, 2}, {4, 0, 3}, {4, 0.4, 3}, {4, 1.6, 2}, {4, 3, 1}, {4, 9, 1},
		{8, 0, 4}, {8, 3, 4}, {8, 5, 3}, {16, 0, 4}, {2, 1.2, 1},
	}
	for _, c := range cases {
		if got := decoderThreads(c.procs, c.load); got != c.want {
			t.Errorf("decoderThreads(%d, %.1f) = %d, want %d", c.procs, c.load, got, c.want)
		}
	}
}

// TestRealEngineSolDrive runs the extracted release payload end to end:
// Piper says APV's failing request, and the bundled TinyASR must hear
// "SolDrive" once, without the repeated sentence the old -nt flag caused.
//
//	RAYGENT_VOICE_PAYLOAD=/path/to/raygent-app/voice go test ./internal/voice -run RealEngine -v
func TestRealEngineSolDrive(t *testing.T) {
	dir := os.Getenv("RAYGENT_VOICE_PAYLOAD")
	if dir == "" {
		t.Skip("set RAYGENT_VOICE_PAYLOAD to an extracted voice payload")
	}
	e := Engine{Dir: dir}
	ctx := context.Background()
	spoken, err := e.Voice(ctx, Request{Op: "speak", Text: "How many folders are in my SolDrive?"})
	if err != nil {
		t.Fatal(err)
	}
	wav := resample16k(t, spoken.WAV)
	// Start a session on an actual prefix, then extend it through the same
	// production path used by browser snapshots.
	head := wavSamples((len(wav) - 44) / 4)
	copy(head[44:], wav[44:])
	if _, err := e.Voice(ctx, Request{Op: "transcribe", WAV: head, Preview: true}); err != nil {
		t.Fatal(err)
	}
	for _, preview := range []bool{true, false} {
		start := time.Now()
		out, err := e.Voice(ctx, Request{Op: "transcribe", WAV: wav, Preview: preview})
		t.Logf("preview=%v %q in %s", preview, out.Text, time.Since(start).Round(time.Millisecond))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(strings.ToLower(out.Text), "how many") != 1 {
			t.Fatalf("repeated or missing sentence: %q", out.Text)
		}
		if !preview && !strings.Contains(out.Text, "SolDrive") {
			t.Fatalf("final missed SolDrive: %q", out.Text)
		}
	}
}

// resample16k turns Piper's mono 16-bit WAV (22.05 kHz for the bundled
// voice) into the 16 kHz canonical WAV the engine accepts, padded with the
// browser's lead-in and quiet tail.
func resample16k(t *testing.T, b []byte) []byte {
	t.Helper()
	u := binary.LittleEndian
	rate, data := 0, []byte(nil)
	for rest := b[12:]; len(rest) >= 8; {
		n := int(u.Uint32(rest[4:8]))
		if n > len(rest)-8 {
			t.Fatal("bad WAV")
		}
		switch string(rest[:4]) {
		case "fmt ":
			rate = int(u.Uint32(rest[12:16]))
		case "data":
			data = rest[8 : 8+n]
		}
		rest = rest[8+n+n%2:]
	}
	if rate == 0 || data == nil {
		t.Fatal("no audio")
	}
	in := len(data) / 2
	count := in * 16000 / rate
	lead, tail := 16000*24/100, 16000*96/100
	out := wavSamples(lead + count + tail)
	for i := 0; i < count; i++ {
		v := u.Uint16(data[2*(i*rate/16000):])
		u.PutUint16(out[44+2*(lead+i):], v)
	}
	return out
}

func TestDigitalSilence(t *testing.T) {
	e, args := fakePayload(t, `echo heard`)
	q := Request{Op: "transcribe", WAV: wavSamples(48000)}
	for _, preview := range []bool{true, false} {
		q.Preview = preview
		if out, err := e.Voice(context.Background(), q); err != nil || out.Text != "" {
			t.Fatalf("silence: %+v %v", out, err)
		}
		if _, err := os.Stat(args); !os.IsNotExist(err) {
			t.Fatal("decoder ran on digital silence")
		}
	}
	q.WAV[len(q.WAV)-2] = 1
	if out, err := e.Voice(context.Background(), q); err != nil || out.Text != "heard" {
		t.Fatalf("quiet signal skipped: %+v %v", out, err)
	}
}

func TestLocalSTTSelection(t *testing.T) {
	for _, mode := range []string{"tiny", "auto", "", "unknown"} {
		t.Setenv("RAYGENT_STT", mode)
		e := localEngine()
		if e.Dir != "" || e.Threads != 0 {
			t.Fatalf("unexpected STT selection for %q", mode)
		}
	}
}

// Making the next sentence into sound must not delay hearing an interruption, or the reverse.
func TestHearingAndSpeakingDoNotWaitForEachOther(t *testing.T) {
	e, _ := fakePayload(t, `echo stop`)
	if err := os.WriteFile(filepath.Join(e.Dir, "piper", "piper"), []byte("#!/bin/sh\nOUT=\nwhile [ $# -gt 0 ]; do [ \"$1\" = --output_file ] && OUT=$2; shift; done\nsleep 1.5\nhead -c 100 /dev/zero | tr '\\000' 'x' > \"$OUT.x\"\nprintf 'RIFF0000WAVE' > \"$OUT\"\ncat \"$OUT.x\" >> \"$OUT\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	said := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := e.Voice(context.Background(), Request{Op: "speak", Text: "A long sentence."})
		said <- err
	}()
	time.Sleep(100 * time.Millisecond)
	out, err := e.Voice(context.Background(), Request{Op: "transcribe", WAV: testWAV(1)})
	if err != nil || out.Text != "stop" || time.Since(start) > 1200*time.Millisecond {
		t.Fatalf("hearing waited for speech: %q %v after %s", out.Text, err, time.Since(start))
	}
	if err := <-said; err != nil {
		t.Fatal(err)
	}
}

func TestLegacyPayloadAndBoundedOutput(t *testing.T) {
	e, _ := fakePayload(t, "head -c 9000 /dev/zero; echo")
	q := Request{Op: "transcribe", WAV: testWAV(1)}
	if _, err := e.Voice(t.Context(), q); err == nil {
		t.Fatal("accepted oversized output")
	}
	if err := os.Remove(filepath.Join(e.Dir, "tinyasr")); err != nil {
		t.Fatal(err)
	}
	old := filepath.Join(e.Dir, "ggml-tiny.en-q5_1.bin")
	if err := os.WriteFile(old, []byte("legacy"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_STT", "tiny")
	if _, err := e.Voice(t.Context(), q); !errors.Is(err, errMissing) {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(old); err != nil || string(b) != "legacy" {
		t.Fatal("legacy model changed")
	}
}
