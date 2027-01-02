package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"path/filepath"
	"runtime"

	"github.com/apv022/raygent/internal/voice/phonon"
)

const MaxWAV = 44 + 45*16000*2
const MaxText = 1800
const MaxOutput = 16 << 20

type Request struct {
	Binding   string           `json:"-"` // local UI only, never forwarded to another runner
	Selection phonon.Selection `json:"selection,omitempty"`
	Fallback  bool             `json:"fallback,omitempty"` // only for a stale device preference
	PCM       PCM              `json:"-"`
	Preview   bool             `json:"preview,omitempty"`
	Op        string           `json:"op"`
	WAV       []byte           `json:"wav,omitempty"`
	Text      string           `json:"text,omitempty"`
	// Terms are extra names for recognition, normally the agent's display
	// name from the owner's settings. See CleanTerms for the bounds.
	Terms []string `json:"terms,omitempty"`
}

const Playback = "pcm16le-24000-v1"

type Result struct {
	Playback   string           `json:"playback,omitempty"`
	Binding    string           `json:"binding,omitempty"`
	Packs      []phonon.Pack    `json:"packs,omitempty"`
	Selection  phonon.Selection `json:"selection"`
	MaxSeconds int              `json:"max_seconds,omitempty"`
	Ready      bool             `json:"ready"`
	Error      string           `json:"error,omitempty"`
	Text       string           `json:"text,omitempty"`
}
type Service interface {
	Voice(context.Context, Request) (Result, error)
}

// Hearing and speaking each take one job at a time and never wait for each other: making the
// next sentence into sound must not delay understanding what the owner just said.
var (
	hearing  = make(chan struct{}, 1)
	speaking = make(chan struct{}, 1)
)

func ValidWAV(b []byte) bool {
	if len(b) < 46 || len(b) > MaxWAV || len(b)%2 != 0 {
		return false
	}
	u := binary.LittleEndian
	return string(b[:4]) == "RIFF" && int(u.Uint32(b[4:8])) == len(b)-8 &&
		string(b[8:16]) == "WAVEfmt " && u.Uint32(b[16:20]) == 16 && u.Uint16(b[20:22]) == 1 &&
		u.Uint16(b[22:24]) == 1 && u.Uint32(b[24:28]) == 16000 && u.Uint32(b[28:32]) == 32000 &&
		u.Uint16(b[32:34]) == 2 && u.Uint16(b[34:36]) == 16 && string(b[36:40]) == "data" &&
		int(u.Uint32(b[40:44])) == len(b)-44
}

var ErrRunnerChanged = errors.New("The voice runner changed. End the call and start a new one.")

var errMissing = errors.New("Local speech tools aren’t installed on the execution device.")

// Local serves a voice request with the speech payload beside the executable.
func Local(ctx context.Context, q Request) (Result, error) {
	return localEngine().Voice(ctx, q)
}

// Only the execution host selects the model. Unknown settings use automatic selection.
func localEngine() Engine {
	return Engine{} // Legacy RAYGENT_STT values intentionally converge on TinyASR.
}

// Voice implements Service for this host.
func (e Engine) Voice(ctx context.Context, q Request) (Result, error) {
	dir := e.dir()
	recognizer := filepath.Join(dir, "tinyasr")
	if q.Op == "transcribe" && e.Threads <= 0 {
		e.Threads = decoderThreads(runtime.GOMAXPROCS(0), loadAverage())
	}

	switch q.Op {
	case "transcribe":
		if !executable(recognizer) {
			return Result{}, errMissing
		}
		return e.transcribe(ctx, q, recognizer)
	case "status":
		packs := phonon.Packs(dir)
		if _, _, err := phonon.Resolve(packs, phonon.Default(), false); err != nil || !executable(recognizer) || !executable(filepath.Join(dir, "phonon")) {
			return Result{Error: errMissing.Error()}, nil
		}
		return Result{Ready: true, Playback: Playback, MaxSeconds: (MaxWAV - 44) / 32000, Packs: packs, Selection: phonon.Default()}, nil
	case "validate":
		if !q.Selection.Known() || q.Fallback {
			return Result{}, phonon.ErrSelection
		}
		if err := e.synthesize(ctx, q); err != nil {
			return Result{}, err
		}
		return Result{Ready: true, Playback: Playback, Selection: q.Selection}, nil
	case "speak":
		return Result{}, e.synthesize(ctx, q)
	}
	return Result{}, errors.New("Unknown voice operation.")
}
