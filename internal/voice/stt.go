package voice

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/cpu"
)

// Engine transcribes with the bundled whisper.cpp CLI, one process per
// request. See docs/VOICE-BENCH.md for the synthetic measurement procedure.
type Engine struct {
	Dir      string // the payload directory, normally beside the executable
	TinyOnly bool   // keep the accelerated binary but skip Base even on short finals
	Portable bool   // ignore whisper-avx2 and the Base model
	Threads  int    // 0: decoderThreads()

	// PreviewTimeout bounds a display-only partial; FinalTimeout bounds a
	// final transcript; SlotWait is how long a final waits for a busy host.
	PreviewTimeout, FinalTimeout, SlotWait time.Duration

	// Measure, if set, receives each decode's cost. Benchmarks only.
	Measure func(Measurement)
}

// Measurement is the cost of one whisper.cpp run. Peak memory is not
// included: the child's rusage high-water mark also counts the parent's
// memory at the moment of exec, so it is measured separately.
type Measurement struct {
	Preview bool
	Model   string
	Wall    time.Duration
	CPU     time.Duration
}

// ErrBusy is returned for a preview while the host's speech slot is taken.
var ErrBusy = errors.New("Speech is busy. Try again in a moment.")

// ErrStalled is returned when the recognizer does not finish in time.
var ErrStalled = errors.New("Local transcription took too long and was stopped. Please try again.")

func (e Engine) dir() string {
	if e.Dir != "" {
		return e.Dir
	}
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), "voice")
}

// whisper returns the CLI to run and whether it is the AVX2 build.
func (e Engine) whisper(dir string) (string, bool) {
	if !e.Portable && cpu.X86.HasAVX && cpu.X86.HasAVX2 && cpu.X86.HasSSE42 && cpu.X86.HasFMA && cpu.X86.HasF16C {
		fast := filepath.Join(dir, "whisper", "whisper-avx2")
		if st, err := os.Stat(fast); err == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 {
			return fast, true
		}
	}
	return filepath.Join(dir, "whisper", "whisper-cli"), false
}

// SpeechModel uses Base for short AVX2 finals. Extend its window only
// with a full decoder pool. Tiny keeps previews and longer turns responsive.
func SpeechModel(dir string, accelerated bool, q Request, threads int) string {
	seconds := 8
	if threads >= 4 {
		seconds = 11
	}
	if accelerated && !q.Preview && len(q.WAV) <= 44+seconds*32000 && q.Op == "transcribe" {
		base := filepath.Join(dir, "ggml-base.en-q5_1.bin")
		if st, err := os.Stat(base); err == nil && st.Mode().IsRegular() {
			return base
		}
	}
	return filepath.Join(dir, "ggml-tiny.en-q5_1.bin")
}

// WhisperArgs are the decoding options, without input and output files.
//
// Timestamps stay on: with -nt and an audio context sized to the clip,
// Tiny and Base repeat the whole sentence into the padding ("How many
// folders are in my salt drive? How many folders ..."). Timestamp tokens
// let the decoder end at the speech. Previews use greedy decoding and no
// prompt; finals keep beam search and the fixed vocabulary prompt.
func WhisperArgs(model string, q Request, threads int) []string {
	args := []string{"-m", model, "-t", strconv.Itoa(threads), "-np"}
	// Match audio context to the WAV plus padding (50 steps/s) instead
	// of encoding 30 seconds for every short command.
	steps := min(1500, max(256, (len(q.WAV)-44+639)/640+128))
	args = append(args, "-ac", strconv.Itoa(steps))
	if q.Preview {
		return append(args, "-bs", "1", "-bo", "1", "-nf")
	}
	return append(args, "--prompt", Prompt(q.Terms))
}

func (e Engine) transcribe(ctx context.Context, q Request, whisper, model string) (Result, error) {
	if !ValidWAV(q.WAV) {
		return Result{}, errors.New("Expected up to 45 seconds of mono 16 kHz PCM WAV.")
	}
	// A muted input can submit an entirely zero-filled recording. Whisper
	// may loop on it. Never gate quiet speech by an amplitude threshold.
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if digitalSilence(q.WAV[44:]) {
		return Result{}, nil
	}
	release, err := e.acquire(ctx, hearing, q.Preview)
	if err != nil {
		return Result{}, err
	}
	defer release()
	limit := orDefault(e.FinalTimeout, 55*time.Second)
	if q.Preview {
		limit = orDefault(e.PreviewTimeout, 12*time.Second)
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	temp, err := os.MkdirTemp("", "raygent-voice-")
	if err != nil {
		return Result{}, err
	}
	defer os.RemoveAll(temp)
	input := filepath.Join(temp, "input.wav")
	out := filepath.Join(temp, "transcript")
	if err = os.WriteFile(input, q.WAV, 0600); err != nil {
		return Result{}, err
	}
	args := append(WhisperArgs(model, q, e.Threads), "-f", input, "-otxt", "-of", out)
	cmd := exec.CommandContext(ctx, whisper, args...)
	cmd.WaitDelay = time.Second
	start := time.Now()
	err = cmd.Run()
	if e.Measure != nil && cmd.ProcessState != nil {
		e.Measure(Measurement{Preview: q.Preview, Model: filepath.Base(model), Wall: time.Since(start),
			CPU: cmd.ProcessState.UserTime() + cmd.ProcessState.SystemTime()})
	}
	if ctx.Err() == context.DeadlineExceeded {
		return Result{}, ErrStalled
	}
	if ctx.Err() != nil {
		return Result{}, ctx.Err()
	}
	if err != nil {
		return Result{}, errors.New("Local transcription failed.")
	}
	b, err := os.ReadFile(out + ".txt")
	if err != nil || len(b) > 8192 {
		return Result{}, errors.New("Local transcription returned invalid text.")
	}
	text, err := Clean(strings.ReplaceAll(string(b), "\n", " "))
	if err != nil {
		return Result{}, err
	}
	return Result{Text: text}, nil
}

func digitalSilence(pcm []byte) bool {
	for _, v := range pcm {
		if v != 0 {
			return false
		}
	}
	return true
}

// Leave a core for concurrent work and reduce the spinning decoder pool under load.
func decoderThreads(procs int, load float64) int {
	n := procs
	if procs >= 3 {
		n = procs - 1
	}
	n = min(n, procs-int(math.Round(load)))
	return max(1, min(4, n))
}

// loadAverage is the one-minute load average, or 0 where it is unknown.
var loadAverage = func() float64 {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return 0
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return 0
	}
	v, err := strconv.ParseFloat(f[0], 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// acquire takes the host's slot for hearing or for speaking. A preview never waits: it is
// disposable and the next one is a second away. A final waits for a running preview, and a
// spoken reply for the one before it, instead of failing the turn.
func (e Engine) acquire(ctx context.Context, slot chan struct{}, preview bool) (func(), error) {
	release := func() { <-slot }
	select {
	case slot <- struct{}{}:
		return release, nil
	default:
	}
	if preview {
		return nil, ErrBusy
	}
	t := time.NewTimer(orDefault(e.SlotWait, 15*time.Second))
	defer t.Stop()
	select {
	case slot <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-t.C:
		return nil, ErrBusy
	}
}

func orDefault(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}
