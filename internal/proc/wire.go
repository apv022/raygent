package proc

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"sync"
)

// conn frames messages over one byte stream: type (1), length (4), payload. Output data has its
// own frame, so it is never base64: stream (1), id length (1), id, offset (8), bytes.
type conn struct {
	rwc io.ReadWriteCloser
	r   *bufio.Reader
	wmu sync.Mutex
}

func newConn(rwc io.ReadWriteCloser) *conn {
	return &conn{rwc: rwc, r: bufio.NewReaderSize(rwc, 64<<10)}
}

func (c *conn) write(typ byte, parts ...[]byte) error {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	if n > maxFrame {
		return errors.New("message too large")
	}
	b := make([]byte, 5, 5+n)
	b[0] = typ
	binary.BigEndian.PutUint32(b[1:], uint32(n))
	for _, p := range parts {
		b = append(b, p...)
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_, err := c.rwc.Write(b)
	return err
}

func (c *conn) json(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return c.write(frameJSON, b)
}

func (c *conn) data(stream byte, proc string, off int64, p []byte) error {
	h := make([]byte, 0, 10+len(proc))
	h = append(h, stream, byte(len(proc)))
	h = append(h, proc...)
	h = binary.BigEndian.AppendUint64(h, uint64(off))
	return c.write(frameData, h, p)
}

func (c *conn) read() (byte, []byte, error) {
	var h [5]byte
	if _, err := io.ReadFull(c.r, h[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(h[1:])
	if n > maxFrame {
		return 0, nil, errors.New("bad frame")
	}
	b := make([]byte, n)
	_, err := io.ReadFull(c.r, b)
	return h[0], b, err
}

func splitData(b []byte) (stream byte, proc string, off int64, p []byte, ok bool) {
	if len(b) < 2 || len(b) < 10+int(b[1]) {
		return 0, "", 0, nil, false
	}
	n := int(b[1])
	off = int64(binary.BigEndian.Uint64(b[2+n:]))
	return b[0], string(b[2 : 2+n]), off, b[10+n:], off >= 0
}
