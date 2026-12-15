package voice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const MaxWAV = 44 + 16*16000*2
const MaxText = 1800
const MaxOutput = 16 << 20

type Request struct {
	Op   string `json:"op"`
	WAV  []byte `json:"wav,omitempty"`
	Text string `json:"text,omitempty"`
}
type Result struct {
	Ready bool   `json:"ready"`
	Error string `json:"error,omitempty"`
	WAV   []byte `json:"wav,omitempty"`
	Text  string `json:"text,omitempty"`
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

func Local(ctx context.Context, q Request) (Result, error) {
	exe, err := os.Executable()
	if err != nil {
		return Result{}, err
	}
	dir := filepath.Join(filepath.Dir(exe), "voice")
	whisper := filepath.Join(dir, "whisper", "whisper-cli")
	model := filepath.Join(dir, "ggml-tiny.en-q5_1.bin")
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
		return Result{Ready: true}, nil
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
			return Result{}, errors.New("Expected up to 16 seconds of mono 16 kHz PCM WAV.")
		}
		input := filepath.Join(temp, "input.wav")
		out := filepath.Join(temp, "transcript")
		if e = os.WriteFile(input, q.WAV, 0600); e != nil {
			return Result{}, e
		}
		cmd := exec.CommandContext(ctx, whisper, "-m", model, "-f", input, "-t", "4", "-nt", "-otxt", "-of", out)
		if e = cmd.Run(); e != nil {
			return Result{}, errors.New("Local transcription failed.")
		}
		b, e := os.ReadFile(out + ".txt")
		if e != nil || len(b) > 8192 {
			return Result{}, errors.New("Local transcription returned invalid text.")
		}
		return Result{Text: strings.TrimSpace(string(b))}, nil
	case "speak":
		text := strings.TrimSpace(q.Text)
		if text == "" || len(text) > MaxText || !utf8.ValidString(text) {
			return Result{}, errors.New("Invalid speech text.")
		}
		out := filepath.Join(temp, "speech.wav")
		cmd := exec.CommandContext(ctx, piper, "--model", voiceModel, "--output_file", out)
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
