package desktop

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"
)

// MaxText bounds the text read from one capture.
const MaxText = 12000

// TextReader reads the visible text of a capture on this computer. Raygent's Chat models take
// text, so this is how a shared window becomes something they can explain.
type TextReader interface {
	Name() string
	Read(ctx context.Context, img []byte) (string, error)
}

// Tesseract runs the tesseract CLI (Apache-2.0, packaged as tesseract-ocr) on stdin. No network.
type Tesseract struct {
	Path string // "tesseract" from PATH when empty
	Lang string // "eng" when empty
}

// ErrNoReader means no local text reader is installed.
var ErrNoReader = errors.New("no local text reader (install tesseract-ocr)")

func (t Tesseract) bin() string {
	if t.Path != "" {
		return t.Path
	}
	return "tesseract"
}

// Name says where the text is read, for the surface.
func (t Tesseract) Name() string { return "Tesseract on this computer" }

// Available reports whether the binary can be found.
func (t Tesseract) Available() bool {
	_, err := exec.LookPath(t.bin())
	return err == nil
}

// Read returns the text, cleaned and bounded to MaxText.
func (t Tesseract) Read(ctx context.Context, img []byte) (string, error) {
	if !t.Available() {
		return "", ErrNoReader
	}
	lang := t.Lang
	if lang == "" {
		lang = "eng"
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, t.bin(), "stdin", "stdout", "-l", lang)
	c.Stdin = bytes.NewReader(img)
	var out bytes.Buffer
	c.Stdout = &limited{w: &out, n: 4 * MaxText}
	if err := c.Run(); err != nil {
		return "", err
	}
	return CleanText(out.String()), nil
}

type limited struct {
	w *bytes.Buffer
	n int
}

func (l *limited) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}

// CleanText drops control characters and blank runs and bounds the result.
func CleanText(s string) string {
	var lines []string
	blank := false
	for _, line := range strings.Split(strings.ToValidUTF8(s, ""), "\n") {
		line = strings.Map(func(r rune) rune {
			if r == '\t' {
				return ' '
			}
			if r < 0x20 || r == 0x7f {
				return -1
			}
			return r
		}, line)
		line = strings.TrimSpace(strings.Join(strings.Fields(line), " "))
		if line == "" {
			if !blank && len(lines) > 0 {
				lines = append(lines, "")
			}
			blank = true
			continue
		}
		blank = false
		lines = append(lines, line)
	}
	out := strings.TrimSpace(strings.Join(lines, "\n"))
	if len(out) > MaxText {
		out = out[:MaxText]
		for !utf8.ValidString(out) {
			out = out[:len(out)-1]
		}
	}
	return out
}

// Preview returns a PNG no wider than maxW for showing the capture back to the person. It never
// leaves the process except to the page that asked for the capture.
func Preview(img []byte, maxW int) ([]byte, int, int, error) {
	src, _, err := image.Decode(bytes.NewReader(img))
	if err != nil {
		return nil, 0, 0, err
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w > maxW {
		h = h * maxW / w
		w = maxW
	}
	if h < 1 {
		h = 1
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		sy := b.Min.Y + y*b.Dy()/h
		for x := 0; x < w; x++ {
			sx := b.Min.X + x*b.Dx()/w
			dst.Set(x, y, color.NRGBAModel.Convert(src.At(sx, sy)))
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return nil, 0, 0, err
	}
	return out.Bytes(), w, h, nil
}
