package voice

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/apv022/raygent/internal/voice/phonon"
)

func TestPCMFraming(t *testing.T) {
	var data bytes.Buffer
	want := []byte{42, 0, 11, 22}
	for _, p := range [][]byte{want[:2], want[2:], nil} {
		if err := WriteFrame(&data, p); err != nil {
			t.Fatal(err)
		}
	}
	var got []byte
	if err := ReadPCM(iotest.OneByteReader(bytes.NewReader(data.Bytes())), func(b []byte) error {
		got = append(got, b...)
		return nil
	}); err != nil || !bytes.Equal(got, want) {
		t.Fatal(got, err)
	}
	bad := [][]byte{nil, {0, 0, 0, 0}, {1, 0, 0, 0, 1}, {2, 15, 0, 0}, {2, 0, 0, 0, 42}, data.Bytes()[:data.Len()-1]}
	for _, b := range bad {
		if err := ReadPCM(bytes.NewReader(b), func([]byte) error { return nil }); err == nil {
			t.Fatal("accepted broken stream", b)
		}
	}
	if err := ReadPCM(&data, func([]byte) error { return io.ErrClosedPipe }); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if WriteFrame(io.Discard, []byte{1}) == nil || WriteFrame(io.Discard, make([]byte, MaxFrame+2)) == nil {
		t.Fatal("invalid frame")
	}
	for _, text := range []string{"", " \n ", "a\x00b", "\x80", string(bytes.Repeat([]byte{'a'}, MaxText+1))} {
		if ValidText(text) {
			t.Fatal("invalid text accepted")
		}
	}
}

// These helpers run only from the release builder or a local packaged test.
func realVoice(t *testing.T) Engine {
	t.Helper()
	dir := os.Getenv("RAYGENT_VOICE_PAYLOAD")
	if dir == "" {
		t.Skip("requires a built voice payload")
	}
	e := Engine{Dir: dir}
	t.Cleanup(func() {
		speaking <- struct{}{}
		defer func() { <-speaking }()
		closeTTS()
	})
	return e
}

func TestRealPhonon(t *testing.T) {
	e := realVoice(t)
	st, err := e.Voice(t.Context(), Request{Op: "status"})
	if err != nil || !st.Ready || st.Playback != Playback || st.Selection != phonon.Default() || len(st.Packs) == 0 || len(st.Packs[0].Voices) != 42 {
		t.Fatal("incomplete payload", err)
	}
	speak := func(s phonon.Selection) []byte {
		t.Helper()
		var out []byte
		frames := 0
		_, err := e.Voice(t.Context(), Request{Op: "speak", Selection: s, Text: "Wait, really?", PCM: func(p []byte) error {
			if len(p) == 0 || len(p) > MaxFrame || len(p)%2 != 0 {
				t.Fatalf("frame length %d", len(p))
			}
			frames++
			out = append(out, p...)
			return nil
		}})
		if err != nil || frames < 2 || len(out) < 12000 || digitalSilence(out) {
			t.Fatalf("frames=%d len=%d err=%v", frames, len(out), err)
		}
		return out
	}
	first := speak(phonon.Default())
	worker := resident
	// Check actual model and speaker projection for every packaged embedding.
	for _, v := range st.Packs[0].Voices {
		_, err := e.Voice(t.Context(), Request{Op: "validate", Selection: phonon.Selection{Model: phonon.English, Voice: v.ID}})
		if err != nil || resident != worker {
			t.Fatalf("loading %s: %v", v.Name, err)
		}
	}
	american := phonon.Selection{Model: phonon.English, Voice: "D6COLz20Hw7uh3UK"}
	second := speak(american)
	if resident != worker || bytes.Equal(first, second) {
		t.Fatal("voice change must change PCM without replacing the child")
	}
	t.Logf("24 kHz mono PCM, Toby %x, Brooklyn %x, same PID %d", sha256.Sum256(first), sha256.Sum256(second), worker.cmd.Process.Pid)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	sent := 0
	_, err = e.Voice(ctx, Request{Op: "speak", Text: "This reply should be interrupted while it is still being synthesized.", PCM: func([]byte) error {
		sent++
		cancel()
		return nil
	}})
	if sent != 1 || !errors.Is(err, context.Canceled) || resident != worker {
		t.Fatalf("late frames or failed cancel %d %v", sent, err)
	}
	_, err = e.Voice(t.Context(), Request{Op: "speak", Text: "The player went away.", PCM: func([]byte) error { return io.ErrClosedPipe }})
	if !errors.Is(err, io.ErrClosedPipe) || resident != worker {
		t.Fatalf("playback cancellation lost the worker: %v", err)
	}
	speak(american)
	if err := worker.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	speak(phonon.Default())
	if resident == worker {
		t.Fatal("did not restart a dead worker")
	}

	// Failure after the first frame cannot replay the beginning of a reply.
	worker = resident
	sent = 0
	_, err = e.Voice(t.Context(), Request{Op: "speak", Text: "The runner stopped halfway through this sentence. There is more speech to make.", PCM: func([]byte) error {
		sent++
		if sent == 1 {
			return worker.cmd.Process.Kill()
		}
		return nil
	}})
	if err == nil || sent == 0 || resident != nil {
		t.Fatalf("lost mid-stream failure, frames=%d err=%v", sent, err)
	}
	speak(phonon.Default())
}

func TestRealPhononConcurrent(t *testing.T) {
	e := realVoice(t)
	ctx, stop := context.WithTimeout(t.Context(), 45*time.Second)
	defer stop()
	var mic []byte
	_, err := e.Voice(ctx, Request{Op: "speak", Text: "How many folders are in my SolDrive?", PCM: func(p []byte) error { mic = append(mic, p...); return nil }})
	if err != nil {
		t.Fatal(err)
	}
	wav := resample16k(t, mic)
	held, unblock := make(chan struct{}), make(chan struct{})
	jobs := make(chan error, 2)
	var once sync.Once
	go func() {
		_, err := e.Voice(ctx, Request{Op: "speak", Text: "First reply.", PCM: func([]byte) error {
			once.Do(func() {
				close(held)
				select {
				case <-unblock:
				case <-ctx.Done():
				}
			})
			return nil
		}})
		jobs <- err
	}()
	select {
	case <-held:
	case err := <-jobs:
		t.Fatalf("first request: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	waiting, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	_, err = e.Voice(waiting, Request{Op: "speak", Text: "Cancelled while queued.", PCM: func([]byte) error { t.Fatal("played a cancelled request"); return nil }})
	cancel()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiting job: %v", err)
	}
	// Keep the real speech callback blocked until the other resident
	// worker has completed a final recognition of an interruption.
	heard, err := e.Voice(ctx, Request{Op: "transcribe", WAV: wav})
	if err != nil || !strings.Contains(heard.Text, "SolDrive") {
		t.Fatal("recognition during playback", heard.Text, err)
	}
	go func() {
		n := 0
		_, err := e.Voice(ctx, Request{Op: "speak", Text: "Second reply.", PCM: func(b []byte) error { n += len(b); return nil }})
		if err == nil && n < 12000 {
			err = io.ErrUnexpectedEOF
		}
		jobs <- err
	}()
	close(unblock)
	for range 2 {
		if err := <-jobs; err != nil {
			t.Fatal(err)
		}
	}
}

func TestRejectDamagedHelper(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "phonon"), []byte("corrupt"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := startTTS(dir, phonon.Pack{}); !errors.Is(err, errSpeech) {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "phonon.sha256"), append(bytes.Repeat([]byte{'0'}, 64), []byte("  phonon\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := startTTS(dir, phonon.Pack{}); !errors.Is(err, errSpeech) {
		t.Fatal(err)
	}
}

// A decoder stalled before its first frame cannot consume the next job
// or retain the speaker slot after its owner disconnects.
func TestSpeechStalledChild(t *testing.T) {
	if os.Getenv("RAYGENT_STALLED_CHILD") == "1" {
		var request [4]byte
		if _, err := io.ReadFull(os.Stdin, request[:]); err != nil {
			os.Exit(1)
		}
		// Keep both pipes open but do not consume CANCEL or write any PCM.
		time.Sleep(30 * time.Second)
		os.Exit(2)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSpeechStalledChild$")
	cmd.Env = append(os.Environ(), "RAYGENT_STALLED_CHILD=1")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	worker := &synthesizer{cmd: cmd, in: in, out: out}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	started := time.Now()
	err = worker.generate(ctx, phonon.Toby, "Please stop.", func([]byte) error { t.Fatal("late audio"); return nil })
	if ctx.Err() == nil || err == nil || time.Since(started) > 5*time.Second {
		t.Fatal("stalled cancellation", time.Since(started), err, ctx.Err())
	}
}
