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
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/cpu"
)

const MaxWAV = 44 + 45*16000*2
const MaxText = 1800
const MaxOutput = 16 << 20

type Request struct {
	Engine  string `json:"engine,omitempty"`
	Preview bool   `json:"preview,omitempty"`
	Op      string `json:"op"`
	WAV     []byte `json:"wav,omitempty"`
	Text    string `json:"text,omitempty"`
}
type Result struct {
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

var slot = make(chan struct{}, 1)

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

// The bundled Base model is more accurate on short task commands. Longer
// clips and live previews favor Tiny to keep the single host slot responsive.
func speechModel(dir string, accelerated bool, q Request) string {
	if accelerated && !q.Preview && len(q.WAV) <= 44+8*32000 && q.Op == "transcribe" {
		base := filepath.Join(dir, "ggml-base.en-q5_1.bin")
		if st, err := os.Stat(base); err == nil && st.Mode().IsRegular() {
			return base
		}
	}
	return filepath.Join(dir, "ggml-tiny.en-q5_1.bin")
}

// A partial ending in a clipped word can put Whisper into a repetition
// loop. Reject the whole hypothesis, never turn a truncated prefix into a
// command. Preview errors are disposable and final errors are shown.
func transcript(b []byte) (Result, error) {
	text := strings.TrimSpace(string(b))
	previous, run := "", 0
	for word := range strings.FieldsSeq(text) {
		if word != previous {
			previous, run = word, 0
		}
		run++
		if run >= 12 {
			return Result{}, errors.New("Speech recognition got stuck repeating a word. Please try again.")
		}
	}
	return Result{Text: text}, nil
}

func Local(ctx context.Context, q Request) (Result, error) {
	exe, err := os.Executable()
	if err != nil {
		return Result{}, err
	}
	dir := filepath.Join(filepath.Dir(exe), "voice")
	whisper := filepath.Join(dir, "whisper", "whisper-cli")
	accelerated := false
	if cpu.X86.HasAVX && cpu.X86.HasAVX2 && cpu.X86.HasSSE42 && cpu.X86.HasFMA && cpu.X86.HasF16C {
		fast := filepath.Join(dir, "whisper", "whisper-avx2")
		if st, err := os.Stat(fast); err == nil && st.Mode().IsRegular() && st.Mode()&0111 != 0 {
			whisper = fast
			accelerated = true
		}
	}
	model := speechModel(dir, accelerated, q)
	piper := filepath.Join(dir, "piper", "piper")
	voiceModel := filepath.Join(dir, "voice.onnx")
	for _, name := range []string{whisper, model, piper, voiceModel, voiceModel + ".json"} {
		if st, e := os.Stat(name); e != nil || !st.Mode().IsRegular() {
			msg := "Local speech tools aren’t installed on the execution device."
			if q.Op == "status" {
				return Result{Error: msg}, nil
			}
			return Result{}, errors.New(msg)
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
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	default:
		return Result{}, errors.New("Speech is busy. Try again in a moment.")
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	temp, e := os.MkdirTemp("", "raygent-voice-")
	if e != nil {
		return Result{}, e
	}
	defer os.RemoveAll(temp)
	switch q.Op {
	case "transcribe":
		if !ValidWAV(q.WAV) {
			return Result{}, errors.New("Expected up to 45 seconds of mono 16 kHz PCM WAV.")
		}
		input := filepath.Join(temp, "input.wav")
		out := filepath.Join(temp, "transcript")
		if e = os.WriteFile(input, q.WAV, 0600); e != nil {
			return Result{}, e
		}
		args := []string{"-m", model, "-f", input, "-t", strconv.Itoa(min(4, runtime.GOMAXPROCS(0))), "-nt", "-otxt", "-of", out}
		// Match audio context to the WAV plus padding (50 steps/s) instead
		// of encoding 30 seconds for every short command. Keep full final search.
		steps := min(1500, max(256, (len(q.WAV)-44+639)/640+128))
		args = append(args, "-ac", strconv.Itoa(steps))
		if q.Preview {
			args = append(args, "-bs", "1", "-bo", "1", "-nf")
		}
		cmd := exec.CommandContext(ctx, whisper, args...)
		if e = cmd.Run(); e != nil {
			return Result{}, errors.New("Local transcription failed.")
		}
		b, e := os.ReadFile(out + ".txt")
		if e != nil || len(b) > 8192 {
			return Result{}, errors.New("Local transcription returned invalid text.")
		}
		return transcript(b)
	case "speak":
		text := strings.TrimSpace(q.Text)
		if text == "" || len(text) > MaxText || !utf8.ValidString(text) {
			return Result{}, errors.New("Invalid speech text.")
		}
		out := filepath.Join(temp, "speech.wav")
		cmd := exec.CommandContext(ctx, piper, "--model", voiceModel, "--sentence_silence", "0.08", "--length_scale", "0.94", "--output_file", out)
		cmd.Stdin = bytes.NewBufferString(strings.Join(strings.Fields(text), " ") + "\n")
		if e = cmd.Run(); e != nil {
			return Result{}, errors.New("Local speech playback synthesis failed.")
		}
		st, e := os.Stat(out)
		if e != nil || st.Size() < 44 || st.Size() > MaxOutput {
			return Result{}, errors.New("Local synthesis returned invalid audio.")
		}
		b, e := os.ReadFile(out)
		if e != nil || !bytes.HasPrefix(b, []byte("RIFF")) || string(b[8:12]) != "WAVE" {
			return Result{}, errors.New("Local synthesis returned invalid audio.")
		}
		return Result{WAV: b}, nil
	}
	return Result{}, errors.New("Unknown voice operation.")
}
