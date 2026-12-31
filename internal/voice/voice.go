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
	"time"
	"unicode/utf8"
)

const MaxWAV = 44 + 45*16000*2
const MaxText = 1800
const MaxOutput = 16 << 20

type Request struct {
	Binding string `json:"-"` // local UI only, never forwarded to another runner
	Engine  string `json:"engine,omitempty"`
	Preview bool   `json:"preview,omitempty"`
	Op      string `json:"op"`
	WAV     []byte `json:"wav,omitempty"`
	Text    string `json:"text,omitempty"`
	// Terms are extra names for recognition, normally the agent's display
	// name from the owner's settings. See CleanTerms for the bounds.
	Terms []string `json:"terms,omitempty"`
}
type Result struct {
	Binding       string `json:"binding,omitempty"`
	Kokoro        bool   `json:"kokoro,omitempty"`
	KokoroInstall bool   `json:"kokoro_install,omitempty"`
	MaxSeconds    int    `json:"max_seconds,omitempty"`
	Ready         bool   `json:"ready"`
	Error         string `json:"error,omitempty"`
	WAV           []byte `json:"wav,omitempty"`
	Text          string `json:"text,omitempty"`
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

	piper := filepath.Join(dir, "piper", "piper")
	voiceModel := filepath.Join(dir, "voice.onnx")
	for _, name := range []string{recognizer, piper, voiceModel, voiceModel + ".json"} {
		if st, e := os.Stat(name); e != nil || !st.Mode().IsRegular() || (name == recognizer && st.Mode().Perm()&0111 == 0) {
			if q.Op == "status" {
				return Result{Error: errMissing.Error()}, nil
			}
			return Result{}, errMissing
		}
	}
	if q.Op == "status" {
		return Result{Ready: true, Kokoro: pack() != "", KokoroInstall: canInstall(), MaxSeconds: (MaxWAV - 44) / 32000}, nil
	}
	if q.Engine != "" {
		if q.Engine == "kokoro" && q.Op == "speak" {
			return kokoro(ctx, q.Text)
		}
		return Result{}, errors.New("Unsupported speech engine.")
	}
	switch q.Op {
	case "transcribe":
		return e.transcribe(ctx, q, recognizer)
	case "speak":
		text := strings.TrimSpace(q.Text)
		if text == "" || len(text) > MaxText || !utf8.ValidString(text) {
			return Result{}, errors.New("Invalid speech text.")
		}
		release, err := e.acquire(ctx, speaking, false)
		if err != nil {
			return Result{}, err
		}
		defer release()
		ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
		defer cancel()
		temp, err := os.MkdirTemp("", "raygent-voice-")
		if err != nil {
			return Result{}, err
		}
		defer os.RemoveAll(temp)
		out := filepath.Join(temp, "speech.wav")
		cmd := exec.CommandContext(ctx, piper, "--model", voiceModel, "--sentence_silence", "0.08", "--length_scale", "0.94", "--output_file", out)
		cmd.Stdin = bytes.NewBufferString(strings.Join(strings.Fields(text), " ") + "\n")
		if err = cmd.Run(); err != nil {
			return Result{}, errors.New("Local speech playback synthesis failed.")
		}
		st, err := os.Stat(out)
		if err != nil || st.Size() < 44 || st.Size() > MaxOutput {
			return Result{}, errors.New("Local synthesis returned invalid audio.")
		}
		b, err := os.ReadFile(out)
		if err != nil || !bytes.HasPrefix(b, []byte("RIFF")) || string(b[8:12]) != "WAVE" {
			return Result{}, errors.New("Local synthesis returned invalid audio.")
		}
		return Result{WAV: b}, nil
	}
	return Result{}, errors.New("Unknown voice operation.")
}
