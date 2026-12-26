package proc

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
)

// Log is a capped record of one output stream, addressed by absolute byte offset. The head is
// kept for ever and the tail always: in between, whole segments are dropped once the log passes
// its cap, so the last lines are never lost. It survives a restart of the process writing it.
type Log struct {
	mu   sync.Mutex
	base string // path prefix; segment i is base.i
	head int64  // size of segment 0
	seg  int64  // size of every later segment
	keep int    // how many later segments are kept
	size int64
	idx  logIndex
	w    *os.File // the open last segment
	wseg int
}

type logIndex struct {
	Head int64 `json:"head"`
	Seg  int64 `json:"seg"`
	// Lines counts the newlines of every full segment, kept ones and dropped ones.
	Lines []int64 `json:"lines,omitempty"`
	// Gaps are ranges that never arrived.
	Gaps [][2]int64 `json:"gaps,omitempty"`
	// First is the lowest kept segment after the head.
	First int `json:"first,omitempty"`
}

func openLog(base string, head, seg int64, keep int) (*Log, error) {
	l := &Log{base: base, head: head, seg: seg, keep: keep, wseg: -1}
	if b, err := os.ReadFile(base + ".idx"); err == nil && json.Unmarshal(b, &l.idx) == nil && l.idx.Head > 0 && l.idx.Seg > 0 {
		l.head, l.seg = l.idx.Head, l.idx.Seg
	}
	l.idx.Head, l.idx.Seg = l.head, l.seg
	last := len(l.idx.Lines)
	for ; ; last++ {
		st, err := os.Stat(l.file(last + 1))
		if err != nil || st.Size() == 0 {
			break
		}
	}
	if st, err := os.Stat(l.file(last)); err == nil {
		l.size = l.start(last) + st.Size()
	} else if last > 0 {
		l.size = l.start(last)
	}
	for len(l.idx.Lines) < last { // the index was not written yet: count again
		i := len(l.idx.Lines)
		b, _ := os.ReadFile(l.file(i))
		l.idx.Lines = append(l.idx.Lines, int64(bytes.Count(b, []byte{'\n'})))
	}
	return l, nil
}

func (l *Log) file(i int) string { return fmt.Sprintf("%s.%d", l.base, i) }
func (l *Log) start(i int) int64 {
	if i == 0 {
		return 0
	}
	return l.head + int64(i-1)*l.seg
}
func (l *Log) segOf(off int64) int {
	if off < l.head {
		return 0
	}
	return 1 + int((off-l.head)/l.seg)
}

// Size is the number of bytes the stream has produced.
func (l *Log) Size() int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.size
}

// Write appends to the log.
func (l *Log) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := len(p)
	for len(p) > 0 {
		i := l.segOf(l.size)
		if err := l.openSeg(i); err != nil {
			return n - len(p), err
		}
		room := l.start(i+1) - l.size
		k := min(int64(len(p)), room)
		if _, err := l.w.WriteAt(p[:k], l.size-l.start(i)); err != nil {
			return n - len(p), err
		}
		l.size += k
		p = p[k:]
	}
	return n, nil
}

// Skip records that the bytes up to off never arrived.
func (l *Log) Skip(off int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if off <= l.size {
		return
	}
	l.idx.Gaps = append(l.idx.Gaps, [2]int64{l.size, off})
	for l.segOf(l.size) < l.segOf(off) {
		i := l.segOf(l.size)
		if l.openSeg(i) != nil {
			break
		}
		_ = l.w.Truncate(l.start(i+1) - l.start(i))
		l.size = l.start(i + 1)
	}
	if l.openSeg(l.segOf(off)) == nil {
		_ = l.w.Truncate(off - l.start(l.segOf(off)))
	}
	l.size = off
	l.saveIndex()
}

// openSeg makes segment i the one written to, closing and counting the one before.
func (l *Log) openSeg(i int) error {
	if l.w != nil && l.wseg == i {
		return nil
	}
	if l.w != nil {
		l.w.Close()
		l.w = nil
	}
	rotated := false
	for len(l.idx.Lines) < i {
		n := len(l.idx.Lines)
		b, _ := os.ReadFile(l.file(n))
		l.idx.Lines = append(l.idx.Lines, int64(bytes.Count(b, []byte{'\n'})))
		rotated = true
	}
	f, err := os.OpenFile(l.file(i), os.O_RDWR|os.O_CREATE|oNoFollow, 0o600)
	if err != nil {
		return err
	}
	l.w, l.wseg = f, i
	if rotated {
		if first := i - l.keep + 1; first > max(l.idx.First, 1) {
			for n := max(l.idx.First, 1); n < first; n++ {
				_ = os.Remove(l.file(n))
			}
			l.idx.First = first
		}
		l.saveIndex()
	}
	return nil
}

func (l *Log) saveIndex() {
	b, _ := json.Marshal(l.idx)
	tmp := l.base + ".idx.tmp"
	if os.WriteFile(tmp, b, 0o600) == nil {
		_ = os.Rename(tmp, l.base+".idx")
	}
}

// Close releases the open file. The log stays readable.
func (l *Log) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.w != nil {
		l.w.Close()
		l.w, l.wseg = nil, -1
	}
}

// Next returns the first offset at or after off that is still kept.
func (l *Log) Next(off int64) int64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.next(off)
}

func (l *Log) next(off int64) int64 {
	off = max(off, 0)
	for {
		was := off
		if i := l.segOf(off); i >= 1 && i < l.idx.First {
			off = l.start(l.idx.First)
		}
		for _, g := range l.idx.Gaps {
			if off >= g[0] && off < g[1] {
				off = g[1]
			}
		}
		if off == was {
			return min(off, l.size)
		}
	}
}

// ReadAt reads up to len(p) bytes from off, within one kept range. It returns the offset the
// bytes really start at, which is later than off when off was dropped.
func (l *Log) ReadAt(p []byte, off int64) (int, int64, error) {
	l.mu.Lock()
	off = l.next(off)
	size, i := l.size, l.segOf(off)
	end := min(size, l.start(i+1))
	for _, g := range l.idx.Gaps {
		if g[0] >= off {
			end = min(end, g[0])
		}
	}
	l.mu.Unlock()
	if off >= size {
		return 0, off, io.EOF
	}
	f, err := os.Open(l.file(i))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) { // dropped a moment ago
			return 0, off, nil
		}
		return 0, off, err
	}
	defer f.Close()
	n, err := f.ReadAt(p[:min(int64(len(p)), end-off)], off-l.start(i))
	if n > 0 {
		err = nil
	}
	return n, off, err
}

// Range reads [from, to), leaving out what was dropped. cut is how much that was.
func (l *Log) Range(from, to int64) (b []byte, cut int64) {
	to = min(to, l.Size())
	buf := make([]byte, 256<<10)
	for from < to {
		n, at, err := l.ReadAt(buf[:min(int64(len(buf)), to-from)], from)
		if at >= to {
			cut += to - from
			break
		}
		cut += at - from
		if n == 0 && (err != nil || at == from) {
			break
		}
		if int64(n) > to-at {
			n = int(to - at)
		}
		b = append(b, buf[:n]...)
		from = at + int64(n)
	}
	return b, cut
}

// Lines counts the lines produced so far, dropped ones included. An unfinished last line counts.
func (l *Log) Lines() int64 {
	return l.LineAt(l.Size())
}

// LineAt is the number of lines that start before off.
func (l *Log) LineAt(off int64) int64 {
	if off <= 0 {
		return 0
	}
	l.mu.Lock()
	last := l.segOf(off - 1)
	var n int64
	for i := 0; i < last && i < len(l.idx.Lines); i++ {
		n += l.idx.Lines[i]
	}
	from := l.start(last)
	l.mu.Unlock()
	buf, end := make([]byte, 256<<10), byte('\n')
	for from < off {
		k, at, err := l.ReadAt(buf[:min(int64(len(buf)), off-from)], from)
		if k == 0 && err != nil || at >= off {
			break
		}
		k = int(min(int64(k), off-at))
		n += int64(bytes.Count(buf[:k], []byte{'\n'}))
		if k > 0 {
			end = buf[k-1]
		}
		from = at + int64(k)
	}
	if end != '\n' {
		n++
	}
	return n
}

// Offset is where line n (from 1) starts; past the end it is Size. exact is false when the line
// itself was dropped and the next kept line is returned.
func (l *Log) Offset(n int64) (off int64, exact bool) {
	if n <= 1 {
		return 0, true
	}
	l.mu.Lock()
	skip, i := n-1, 0
	for i < len(l.idx.Lines) && skip > l.idx.Lines[i] {
		skip -= l.idx.Lines[i]
		i++
	}
	from, size, dropped := l.start(i), l.size, i >= 1 && i < l.idx.First
	l.mu.Unlock()
	if dropped {
		return l.Next(from), false
	}
	buf := make([]byte, 256<<10)
	for from < size {
		k, at, err := l.ReadAt(buf, from)
		if k == 0 && err != nil {
			break
		}
		b := buf[:k]
		for {
			j := bytes.IndexByte(b, '\n')
			if j < 0 {
				break
			}
			b = b[j+1:]
			if skip--; skip == 0 {
				return at + int64(k-len(b)), true
			}
		}
		from = at + int64(k)
	}
	return size, true
}

// patchAt overwrites bytes already written, for masking a secret found across two writes.
func (l *Log) patchAt(p []byte, off int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for len(p) > 0 && off < l.size {
		i := l.segOf(off)
		k := min(int64(len(p)), l.start(i+1)-off)
		if f, err := os.OpenFile(l.file(i), os.O_WRONLY|oNoFollow, 0); err == nil {
			_, _ = f.WriteAt(p[:k], off-l.start(i))
			f.Close()
		}
		p, off = p[k:], off+k
	}
}

func removeLog(base string) {
	files, _ := filepath.Glob(base + ".*")
	for _, f := range files {
		_ = os.Remove(f)
	}
}
