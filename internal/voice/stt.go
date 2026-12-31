package voice

import (
	"bufio"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Engine transcribes with the selected runner’s bundled TinyASR helper. One
// active request at a time. See docs/VOICE-BENCH.md for the synthetic measurement procedure.
type Engine struct {
	Dir     string // the payload directory, normally beside the executable
	Threads int    // 0: decoderThreads()

	// PreviewTimeout bounds a display-only partial; FinalTimeout bounds a
	// final transcript; SlotWait is how long a final waits for a busy host.
	PreviewTimeout, FinalTimeout, SlotWait time.Duration

	// Measure, if set, receives each decode's cost. Benchmarks only.
	Measure func(Measurement)
}

// Measurement records wall time including worker startup when applicable.
type Measurement struct {
	Preview bool
	Model   string
	Wall    time.Duration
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

func (e Engine) transcribe(ctx context.Context, q Request, bin string) (Result, error) {
	if !ValidWAV(q.WAV) {
		return Result{}, errors.New("Expected up to 45 seconds of mono 16 kHz PCM WAV.")
	}
	// A muted input can submit an entirely zero-filled recording. Never gate quiet speech by an amplitude threshold.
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
	start := time.Now()
	if e.Measure != nil {
		defer func() { e.Measure(Measurement{Preview: q.Preview, Model: "tinyasr-en", Wall: time.Since(start)}) }()
	}
	return recognize(ctx, bin, e.Threads, q)
}

// All access, including expiry, is serialized by hearing. The worker keeps
// one live preview and no per-caller cache. Finals always use a fresh file
// decoder. Only an exact extension of previous PCM may reuse session state.
var activeSTT *recognizer

type recognizer struct {
	cmd    *exec.Cmd
	in     io.WriteCloser
	out    *bufio.Reader
	idle   *time.Timer
	prefix [32]byte
	n      int
}

func (r *recognizer) close() {
	if r.idle != nil {
		r.idle.Stop()
	}
	r.cmd.Process.Kill()
	r.in.Close()
	r.cmd.Wait()
	activeSTT = nil
}

func startSTT(bin string, threads int) (*recognizer, error) {
	cmd := exec.Command(bin, strconv.Itoa(max(1, min(threads, 4))))
	// No environment-based SIMD overrides or user data in child arguments.
	cmd.Env = []string{}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		in.Close()
		out.Close()
		return nil, err
	}
	return &recognizer{cmd: cmd, in: in, out: bufio.NewReaderSize(out, 8193)}, nil
}

func (r *recognizer) exchange(q Request) (string, error) {
	pcm := q.WAV[44:]
	mode, prompt := "F", ""
	if q.Preview {
		mode = "P"
		skip := 0
		if r.n > 0 && len(pcm) > r.n && sha256.Sum256(pcm[:r.n]) == r.prefix {
			mode = "A"
			skip = r.n
		}
		r.n = len(pcm)
		r.prefix = sha256.Sum256(pcm)
		pcm = pcm[skip:]
	} else {
		r.n = 0
		r.prefix = [32]byte{}
		prompt = Prompt(q.Terms)
	}
	if _, err := fmt.Fprintf(r.in, "%s %d %s\n", mode, len(pcm), prompt); err != nil {
		return "", err
	}
	if _, err := r.in.Write(pcm); err != nil {
		return "", err
	}
	b, err := r.out.ReadSlice('\n')
	if err != nil || len(b) > 8193 || !utf8.Valid(b) {
		return "", errors.New("invalid TinyASR response")
	}
	return string(b[:len(b)-1]), nil
}

func recognize(ctx context.Context, bin string, threads int, q Request) (Result, error) {
	r := activeSTT
	if r != nil && (r.cmd.Path != bin || !r.idle.Stop()) {
		r.close()
		r = nil
	}
	if r == nil {
		var err error
		r, err = startSTT(bin, threads)
		if err != nil {
			return Result{}, errors.New("Cannot start TinyASR. Reinstall the voice package on the selected runner.")
		}
		activeSTT = r
	}
	done := make(chan struct{})
	var text string
	var err error
	go func() { defer close(done); text, err = r.exchange(q) }()
	select {
	case <-ctx.Done():
		r.cmd.Process.Kill()
		<-done
	case <-done:
	}
	if ctx.Err() != nil || err != nil {
		r.close()
		if ctx.Err() == context.DeadlineExceeded {
			return Result{}, ErrStalled
		}
		if ctx.Err() != nil {
			return Result{}, ctx.Err()
		}
		return Result{}, errors.New("TinyASR transcription failed. Check the runner’s voice package.")
	}
	// A stale callback must never reap a replacement or a newly active worker.
	r.idle = time.AfterFunc(30*time.Second, func() {
		hearing <- struct{}{}
		defer func() { <-hearing }()
		if activeSTT == r {
			r.close()
		}
	})
	text, err = Clean(text)
	return Result{Text: text}, err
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
