package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// One process per runner. The slot also serializes idle expiry. Whisper
// uses its own slot so a long synthesis cannot block microphone previews.
var kokoroSlot = make(chan struct{}, 1)
var warm *worker

type worker struct {
	cmd     *exec.Cmd
	input   io.WriteCloser
	output  io.ReadCloser
	expires time.Time
}

func pack() string {
	base, err := os.UserConfigDir()
	if err != nil || runtime.GOOS != "linux" || runtime.GOARCH != "amd64" {
		return ""
	}
	dir := filepath.Join(base, "raygent", "kokoro-v1")
	return checkPack(dir)
}

func checkPack(dir string) string {
	for _, f := range []string{"worker", "model.onnx", "tokens.txt", "voices.bin", "lib/libsherpa-onnx-c-api.so", "lib/libonnxruntime.so", "espeak-ng-data/phontab"} {
		st, e := os.Lstat(filepath.Join(dir, f))
		if e != nil || !st.Mode().IsRegular() || st.Size() == 0 || f == "worker" && st.Mode()&0100 == 0 {
			return ""
		}
	}
	return dir
}

func stopWorker() {
	if warm == nil {
		return
	}
	warm.stop()
	warm = nil
}

func (w *worker) stop() {
	_ = w.cmd.Process.Kill()
	w.input.Close()
	w.cmd.Wait()
}
func startWorker(dir string) error {
	var err error
	warm, err = openWorker(dir)
	return err
}
func openWorker(dir string) (*worker, error) {
	cmd := exec.Command(filepath.Join(dir, "worker"))
	cmd.Dir = dir
	cmd.Env = []string{"LANG=C.UTF-8", "LD_LIBRARY_PATH=" + filepath.Join(dir, "lib")}
	in, e := cmd.StdinPipe()
	if e != nil {
		return nil, e
	}
	out, e := cmd.StdoutPipe()
	if e != nil {
		in.Close()
		return nil, e
	}
	if e = cmd.Start(); e != nil {
		in.Close()
		out.Close()
		return nil, e
	}
	return &worker{cmd: cmd, input: in, output: out}, nil
}

func (w *worker) generate(text string) []byte {
	if _, err := io.WriteString(w.input, text+"\n"); err != nil {
		return nil
	}
	le := binary.LittleEndian
	var samples uint32
	if binary.Read(w.output, le, &samples) != nil || samples == 0 || samples > (MaxOutput-44)/2 {
		return nil
	}
	b := make([]byte, 44+samples*2)
	if _, err := io.ReadFull(w.output, b[44:]); err != nil {
		return nil
	}
	return kokoroWAV(b)
}

// kokoroWAV receives 44 reserved bytes followed by 24 kHz mono PCM16.
// The pinned voice starts with roughly 200 ms of digital silence. Keep
// 20 ms of lead-in and every nonzero sample. Slide the header forward
// instead of copying the audio. Leave unusually long silent runs alone.
func kokoroWAV(b []byte) []byte {
	const lead = 24000 * 20 / 1000
	const scan = 24000 * 220 / 1000
	le := binary.LittleEndian
	for i := 0; i < min(scan, (len(b)-44)/2); i++ {
		if le.Uint16(b[44+i*2:]) != 0 {
			b = b[2*max(0, i-lead):]
			break
		}
	}
	samples := uint32((len(b) - 44) / 2)
	copy(b, "RIFF")
	le.PutUint32(b[4:], 36+samples*2)
	copy(b[8:], "WAVEfmt ")
	le.PutUint32(b[16:], 16)
	le.PutUint16(b[20:], 1)
	le.PutUint16(b[22:], 1)
	le.PutUint32(b[24:], 24000)
	le.PutUint32(b[28:], 48000)
	le.PutUint16(b[32:], 2)
	le.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	le.PutUint32(b[40:], samples*2)
	return b
}

func kokoro(ctx context.Context, text string) (Result, error) {
	if len(text) > MaxText || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return Result{}, errors.New("Invalid speech text.")
	}
	text = strings.Join(strings.Fields(text), " ")
	if text == "" {
		return Result{}, errors.New("Empty speech text.")
	}
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	select {
	case kokoroSlot <- struct{}{}:
		defer func() { <-kokoroSlot }()
	case <-ctx.Done():
		return Result{}, ctx.Err()
	}
	dir := pack()
	if dir == "" {
		return Result{}, errors.New("Install Kokoro on the runner or select Piper in Settings.")
	}
	if warm != nil && warm.cmd.Dir != dir {
		stopWorker()
	}
	if warm == nil && startWorker(dir) != nil {
		return Result{}, errors.New("Cannot start the Kokoro worker. Check the runner installation.")
	}
	w := warm
	result := make(chan []byte, 1)
	go func() { result <- w.generate(text) }()
	select {
	case <-ctx.Done():
		stopWorker()
		<-result
		return Result{}, ctx.Err()
	case b := <-result:
		if b == nil {
			stopWorker()
			return Result{}, errors.New("Kokoro synthesis failed. Check the runner installation.")
		}
		const idle = 3 * time.Minute
		w.expires = time.Now().Add(idle)
		time.AfterFunc(idle, func() {
			kokoroSlot <- struct{}{}
			defer func() { <-kokoroSlot }()
			if warm == w && !time.Now().Before(w.expires) {
				stopWorker()
			}
		})
		return Result{WAV: b}, ctx.Err()
	}
}
