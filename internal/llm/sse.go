package llm

import (
	"bufio"
	"errors"
	"io"
	"strings"
)

// ErrStreamDone is returned by a ReadSSE callback to stop reading: the last event arrived.
var ErrStreamDone = errors.New("stream done")

// maxSSEEvent bounds one event, so a broken server cannot fill the memory.
const maxSSEEvent = 32 << 20

// ReadSSE reads server-sent events and calls fn with each event's name and data (data lines
// joined with newlines). Comments and events without data are skipped. It returns nil at the end
// of the stream or when fn returns ErrStreamDone, otherwise the first error.
func ReadSSE(r io.Reader, fn func(event, data string) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var (
		name string
		data []string
		size int
	)
	flush := func() error {
		if len(data) == 0 {
			name = ""
			return nil
		}
		n, d := name, strings.Join(data, "\n")
		name, data, size = "", data[:0], 0
		return fn(n, d)
	}
	done := func(err error) error {
		if errors.Is(err, ErrStreamDone) {
			return nil
		}
		return err
	}
	for {
		line, err := readLine(br, maxSSEEvent-size)
		if err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		end := err != nil
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if err := flush(); err != nil {
				return done(err)
			}
		case strings.HasPrefix(line, ":"):
			// A comment, used by some servers as a keep-alive.
		default:
			field, value, _ := strings.Cut(line, ":")
			value = strings.TrimPrefix(value, " ")
			switch field {
			case "event":
				name = value
			case "data":
				data = append(data, value)
				size += len(value) + 1
			}
		}
		if end {
			return done(flush())
		}
	}
}

// readLine reads one line of at most limit bytes.
func readLine(br *bufio.Reader, limit int) (string, error) {
	var b []byte
	for {
		part, err := br.ReadSlice('\n')
		if len(b)+len(part) > limit {
			return "", errors.New("the model sent an event that is too large")
		}
		b = append(b, part...)
		if !errors.Is(err, bufio.ErrBufferFull) {
			return string(b), err
		}
	}
}
