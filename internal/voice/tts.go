package voice

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/apv022/raygent/internal/voice/phonon"
)

const (
	SampleRate = 24000
	MaxFrame   = 1920 * 2 // mono PCM16LE, one 80 ms codec frame
	speechIdle = 3 * time.Minute
)

var errSpeech = errors.New("Local synthesis failed. Check the Phonon payload on the runner.")

// PCM consumes a borrowed frame synchronously. Return an error to stop;
// copy before handing it to another goroutine. There is no WAV or temp file.
type PCM func([]byte) error

// WriteFrame and ReadPCM use the same framing at the worker, Sol and HTTP
// boundaries. Only a zero length after audio is success. A closed transport
// in the middle of an utterance must never trigger a replay.
func WriteFrame(w io.Writer, pcm []byte) error {
	if len(pcm) > MaxFrame || len(pcm)%2 != 0 {
		return errSpeech
	}
	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], uint32(len(pcm)))
	if n, err := w.Write(header[:]); err != nil {
		return err
	} else if n != len(header) {
		return io.ErrShortWrite
	}
	if len(pcm) == 0 {
		return nil
	}
	n, err := w.Write(pcm)
	if n != len(pcm) && err == nil {
		return io.ErrShortWrite
	}
	return err
}

func ReadPCM(r io.Reader, sink PCM) error {
	return readPCM(context.Background(), r, sink)
}
func readPCM(ctx context.Context, r io.Reader, sink PCM) error {
	if sink == nil {
		return errSpeech
	}
	total := 0
	var frame [MaxFrame]byte
	for {
		if _, err := io.ReadFull(r, frame[:4]); err != nil {
			return errSpeech
		}
		n := binary.LittleEndian.Uint32(frame[:4])
		if n == 0 {
			if total == 0 && ctx.Err() == nil {
				return errSpeech
			}
			return nil
		}
		if n > MaxFrame || n%2 != 0 || total+int(n) > MaxOutput {
			return errSpeech
		}
		total += int(n)
		if _, err := io.ReadFull(r, frame[:n]); err != nil {
			return errSpeech
		}
		if err := sink(frame[:n]); err != nil {
			return err
		}
	}
}

// speaking owns the child, its pipes, cancellation handshake and idle timer.
// A concurrent job waits for this slot, never for the TinyASR slot.
var resident *synthesizer

type synthesizer struct {
	cmd     *exec.Cmd
	in      io.WriteCloser
	out     io.ReadCloser
	timer   *time.Timer
	expires time.Time
}

func closeTTS() {
	if w := resident; w != nil {
		resident = nil
		if w.timer != nil {
			w.timer.Stop()
		}
		w.in.Close()
		_ = w.cmd.Process.Kill()
		_ = w.cmd.Wait()
	}
}

func (w *synthesizer) idle() {
	w.expires = time.Now().Add(speechIdle)
	if w.timer != nil {
		w.timer.Stop()
	}
	w.timer = time.AfterFunc(speechIdle, func() {
		speaking <- struct{}{}
		defer func() { <-speaking }()
		if resident == w && !time.Now().Before(w.expires) {
			closeTTS()
		}
	})
}

func executable(path string) bool {
	f, err := os.Lstat(path)
	return err == nil && f.Mode().IsRegular() && f.Size() > 0 && f.Mode().Perm()&0111 != 0
}

func startTTS(dir string, pack phonon.Pack) (*synthesizer, error) {
	bin := filepath.Join(dir, "phonon")
	stat, err := os.Lstat(bin)
	if err != nil || !executable(bin) || stat.Size() > 32<<20 {
		return nil, errMissing
	}
	if st, err := os.Lstat(bin + ".sha256"); err != nil || !st.Mode().IsRegular() || st.Size() != 64+int64(len("  phonon\n")) {
		return nil, errSpeech
	}
	digest, err := os.ReadFile(bin + ".sha256")
	if err != nil || len(digest) != 64+len("  phonon\n") || string(digest[64:]) != "  phonon\n" {
		return nil, errSpeech
	}
	if err = (phonon.File{Path: "phonon", Size: stat.Size(), Digest: string(digest[:64])}).Verify(dir); err != nil {
		return nil, errSpeech
	}
	for _, file := range pack.Files {
		if file.Verify(pack.Dir) != nil {
			return nil, errSpeech
		}
	}
	cmd := exec.Command(bin, pack.Language)
	cmd.Dir = pack.Dir
	cmd.Env = []string{} // Fixed two-thread CPU pool. Never inherit credentials or host settings.
	input, err := cmd.StdinPipe()
	if err != nil {
		return nil, errSpeech
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return nil, errSpeech
	}
	if cmd.Start() != nil {
		input.Close()
		output.Close()
		return nil, errSpeech
	}
	return &synthesizer{cmd: cmd, in: input, out: output}, nil
}

func (w *synthesizer) generate(ctx context.Context, id, text string, sink PCM) error {
	data := make([]byte, 4, 4+len(id)+len(text))
	binary.LittleEndian.PutUint32(data, uint32(len(id)+len(text)))
	data = append(data, id...)
	data = append(data, text...)
	if _, err := w.in.Write(data); err != nil {
		return errSpeech
	}
	// The parent sends one cancel and drains to the final zero. Wait for
	// that write before giving another request the slot. A wedged decoder
	// cannot keep the slot forever, even if it never sends another frame.
	done, drained := make(chan struct{}), make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		kill := time.AfterFunc(750*time.Millisecond, func() { _ = w.cmd.Process.Kill() })
		if _, err := w.in.Write([]byte{0, 0, 0, 0}); err != nil {
			_ = w.cmd.Process.Kill()
		}
		<-drained
		kill.Stop()
	})
	var err error
	if len(text) == 0 {
		// Validate the model and voice projection without generating audio.
		var ack [4]byte
		if _, e := io.ReadFull(w.out, ack[:]); e != nil || ack != [4]byte{} {
			err = errSpeech
		}
	} else {
		err = readPCM(ctx, w.out, func(p []byte) error {
			if ctx.Err() != nil {
				return nil
			}
			return sink(p)
		})
	}
	if !stop() {
		close(drained)
		<-done
	}
	return err
}

func (e Engine) synthesize(ctx context.Context, q Request) error {
	if q.Op == "speak" && (q.PCM == nil || !ValidText(q.Text)) {
		return errors.New("Invalid speech request.")
	}
	if q.Op == "validate" {
		q.Text = ""
	}
	release, err := e.acquire(ctx, speaking, false)
	if err != nil {
		return err
	}
	defer release()
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	dir, err := filepath.Abs(e.dir())
	if err != nil {
		return errMissing
	}
	pack, v, err := phonon.Resolve(phonon.Packs(dir), q.Selection, q.Fallback)
	if err != nil {
		return err
	}
	if v.File().Verify(pack.Dir) != nil {
		return errSpeech
	}
	if resident != nil && resident.cmd.Dir != pack.Dir {
		closeTTS()
	}
	// A resident may have exited between jobs. Retry only a broken pipe
	// before the first byte, never a partly played reply.
	delivered := false
	for attempt := 0; attempt < 2; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		warm := resident != nil
		if resident == nil {
			resident, err = startTTS(dir, pack)
			if err != nil {
				return err
			}
		}
		// A playback error is cancellation, not a decoder fault. Drain its
		// completion marker before reusing the same model for the next job.
		run, interrupt := context.WithCancel(ctx)
		var playback error
		err = resident.generate(run, v.ID, q.Text, func(p []byte) error {
			delivered = true
			if playback = q.PCM(p); playback != nil {
				interrupt()
			}
			return nil
		})
		interrupt()
		if err != nil {
			closeTTS()
		} else {
			resident.idle()
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if playback != nil {
			return playback
		}
		if err == nil || delivered || !warm {
			return err
		}
	}
	return err
}

func ValidText(text string) bool {
	return len(text) <= MaxText && utf8.ValidString(text) && !strings.ContainsRune(text, 0) && strings.TrimSpace(text) != ""
}
