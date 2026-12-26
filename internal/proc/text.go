package proc

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// What the model reads of an output at once. It stays under the core's own cap.
const (
	ExcerptLines = 1900
	ExcerptBytes = 46 << 10
	maxLineShown = 2000
)

// CleanLine renders one raw output line the way a terminal would leave it: colours and other
// escape codes gone, a progress bar shown as it ended, backspaces applied.
func CleanLine(b []byte) string {
	b = bytes.TrimSuffix(b, []byte{'\n'})
	b = bytes.TrimRight(b, "\r")
	if bytes.IndexFunc(b, func(r rune) bool {
		return r < ' ' && r != '\t' || r == 0x7f || r == utf8.RuneError || r >= 0x80 && r < 0xa0
	}) < 0 {
		return string(b)
	}
	var line []rune
	col := 0
	put := func(r rune) {
		for len(line) < col {
			line = append(line, ' ')
		}
		if col < len(line) {
			line[col] = r
		} else {
			line = append(line, r)
		}
		col++
	}
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == 0x1b:
			p, final, used := escape(b)
			n = used
			arg := func(def int) int {
				v := def
				if len(p) > 0 && p[0] > 0 {
					v = p[0]
				}
				return min(v, 1000)
			}
			switch final {
			case 'K':
				if len(p) == 0 || p[0] == 0 {
					line = line[:min(col, len(line))]
				} else if p[0] == 2 {
					line = line[:0]
				}
			case 'G':
				col = arg(1) - 1
			case 'C':
				col = min(col+arg(1), 1000)
			case 'D':
				col = max(0, col-arg(1))
			}
		case r == '\r':
			col = 0
		case r == '\b':
			col = max(0, col-1)
		case r == '\t':
			put(r)
		case r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0:
		default:
			put(r)
		}
		b = b[n:]
	}
	return strings.TrimRight(string(line), " ")
}

// escape parses the escape sequence b starts with: its number arguments, final byte (0 when it
// is not a control sequence) and length.
func escape(b []byte) (args []int, final byte, n int) {
	if len(b) < 2 {
		return nil, 0, len(b)
	}
	switch b[1] {
	case '[':
		v, have := 0, false
		for i := 2; i < len(b); i++ {
			c := b[i]
			switch {
			case c >= '0' && c <= '9':
				v, have = min(v*10+int(c-'0'), 1<<20), true
			case c == ';' || c == ':':
				args, v, have = append(args, v), 0, true
			case c >= 0x40 && c <= 0x7e:
				if have {
					args = append(args, v)
				}
				if b[2] >= '<' && b[2] <= '?' {
					return args, 0, i + 1 // private: modes, not movement
				}
				return args, c, i + 1
			}
		}
		return nil, 0, len(b)
	case ']', 'P', 'X', '^', '_': // a string, ended by BEL or ESC \
		for i := 2; i < len(b); i++ {
			if b[i] == 7 {
				return nil, 0, i + 1
			}
			if b[i] == 0x1b && i+1 < len(b) && b[i+1] == '\\' {
				return nil, 0, i + 2
			}
		}
		return nil, 0, len(b)
	case '(', ')', '*', '+', '#', '%', ' ':
		return nil, 0, min(3, len(b))
	}
	return nil, 0, 2
}

// Plain is a piece of output without escape codes, for showing it as it comes.
func Plain(b []byte) string {
	end := bytes.HasSuffix(b, []byte{'\n'})
	lines := bytes.Split(bytes.TrimSuffix(b, []byte{'\n'}), []byte{'\n'})
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = CleanLine(l)
	}
	s := strings.Join(out, "\n")
	if end {
		s += "\n"
	}
	return s
}

// Draws reports whether output places text on the screen instead of printing lines.
func Draws(b []byte) bool {
	for {
		i := bytes.IndexByte(b, 0x1b)
		if i < 0 {
			return false
		}
		_, final, n := escape(b[i:])
		switch final {
		case 'H', 'f', 'J', 'A', 'd':
			return true
		}
		b = b[i+max(n, 1):]
	}
}

func clip(s string) string {
	if len(s) <= maxLineShown {
		return s
	}
	cut := maxLineShown
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return fmt.Sprintf("%s [line cut, %d bytes more]", s[:cut], len(s)-cut)
}

func cleanLines(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{'\n'})
	if len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = clip(CleanLine(p))
	}
	return out
}

// Excerpt is output [from, to) for the model: whole when it fits, else its beginning and end with
// a note of what is missing. id names the process whose log holds the rest.
func Excerpt(l *Log, id string, from, to int64, maxBytes, maxLines int) string {
	to = min(to, l.Size())
	from = max(from, 0)
	if from >= to {
		return ""
	}
	if maxBytes <= 0 || maxBytes > ExcerptBytes {
		maxBytes = ExcerptBytes
	}
	if maxLines <= 0 || maxLines > ExcerptLines {
		maxLines = ExcerptLines
	}
	const slack = 4 // escape codes and overwritten bars take room that is not shown
	if to-from <= int64(maxBytes*slack) {
		raw, cut := l.Range(from, to)
		if lines := cleanLines(raw); cut == 0 && len(lines) <= maxLines && size(lines) <= maxBytes {
			return strings.Join(lines, "\n")
		}
	}
	first := l.LineAt(from) + 1
	if from > 0 { // from may be inside a line
		if b, _ := l.Range(from-1, from); len(b) == 1 && b[0] != '\n' {
			first--
		}
	}
	total := l.LineAt(to)
	// The beginning.
	raw, _ := l.Range(from, min(to, from+int64(maxBytes*slack/2)))
	head := cleanLines(raw)
	if end := from + int64(len(raw)); len(head) > 1 && end < to && raw[len(raw)-1] != '\n' {
		head = head[:len(head)-1] // cut inside a line
	}
	n, used := 0, 0
	for n < len(head) && n < maxLines/2 && used+len(head[n])+1 <= maxBytes/2 {
		used += len(head[n]) + 1
		n++
	}
	head = head[:n]
	// The end.
	tfrom := max(from, to-int64(maxBytes*slack/2))
	raw, _ = l.Range(tfrom, to)
	tail := cleanLines(raw)
	if tfrom > from && len(tail) > 1 {
		tail = tail[1:]
	}
	n, used = len(tail), 0
	for n > 0 && len(tail)-n < maxLines/2 && used+len(tail[n-1])+1 <= maxBytes/2 {
		used += len(tail[n-1]) + 1
		n--
	}
	tail = tail[n:]
	hEnd, tStart := first+int64(len(head))-1, total-int64(len(tail))+1
	if tStart <= hEnd { // they met after cleaning
		tail = tail[min(int64(len(tail)), hEnd-tStart+1):]
		return strings.Join(append(head, tail...), "\n")
	}
	note := fmt.Sprintf("[lines %d to %d of %d are not shown (%s in all). Read them with process: action log, id %s, from, lines or grep]", hEnd+1, tStart-1, total, Size(to-from), id)
	return strings.Join(append(append(head, note), tail...), "\n")
}

func size(ls []string) int {
	n := 0
	for _, l := range ls {
		n += len(l) + 1
	}
	return n
}

// Size writes a byte count for people.
func Size(n int64) string {
	switch {
	case n >= 10<<20:
		return fmt.Sprintf("%d MB", n>>20)
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d bytes", n)
}

// LogLines returns count lines from line from (1 is the first; negative counts from the end),
// numbered.
func LogLines(l *Log, from, count int64) string {
	total := l.Lines()
	if total == 0 {
		return "(no output)"
	}
	if count <= 0 || count > ExcerptLines {
		count = 200
	}
	if from < 0 {
		from = max(1, total+from+1)
	}
	from = max(from, 1)
	if from > total {
		return fmt.Sprintf("(the log has %d lines)", total)
	}
	off, exact := l.Offset(from)
	var b strings.Builder
	if !exact {
		at := l.LineAt(off) + 1
		fmt.Fprintf(&b, "[lines %d to %d were dropped: the log passed its size limit]\n", from, at-1)
		from = at
	}
	shown := int64(0)
	l.eachLine(off, func(raw []byte) bool {
		s := clip(CleanLine(raw))
		if shown == count || shown > 0 && b.Len()+len(s)+12 > ExcerptBytes {
			return false
		}
		fmt.Fprintf(&b, "%d: %s\n", from+shown, s)
		shown++
		return true
	})
	fmt.Fprintf(&b, "[lines %d to %d of %d]", from, from+shown-1, total)
	return b.String()
}

// Grep returns the lines of the log that match, numbered, with around lines of context.
func Grep(l *Log, pattern string, around, limit int) (string, error) {
	re, err := regexp.Compile(pattern)
	if err != nil {
		if re, err = regexp.Compile(regexp.QuoteMeta(pattern)); err != nil {
			return "", err
		}
	}
	if limit <= 0 || limit > ExcerptLines {
		limit = 100
	}
	around = min(max(around, 0), 20)
	var b strings.Builder
	var before []string
	n, hits, after, last := int64(0), 0, 0, int64(0)
	full := false
	line := func(num int64, mark, s string) { fmt.Fprintf(&b, "%d%s %s\n", num, mark, s); last = num }
	l.eachLine(0, func(raw []byte) bool {
		n++
		s := CleanLine(raw)
		if re.MatchString(s) {
			if hits == limit || b.Len() > ExcerptBytes-4096 {
				full = true
				return false
			}
			if around > 0 && last > 0 && n-int64(len(before)) > last+1 {
				b.WriteString("--\n")
			}
			for i, p := range before {
				line(n-int64(len(before)-i), "-", p)
			}
			before = before[:0]
			line(n, ":", clip(s))
			hits++
			after = around
		} else if after > 0 {
			after--
			line(n, "-", clip(s))
		} else if around > 0 {
			if before = append(before, clip(s)); len(before) > around {
				before = before[1:]
			}
		}
		return true
	})
	if hits == 0 {
		return "no line of the output matches", nil
	}
	if full {
		fmt.Fprintf(&b, "[stopped after %d matches; there are more]", hits)
	}
	return strings.TrimRight(b.String(), "\n"), nil
}

// eachLine calls f with every kept raw line from off on, until f returns false.
func (l *Log) eachLine(off int64, f func([]byte) bool) {
	const most = 1 << 20 // of one line; more of it is not worth looking at
	buf := make([]byte, 256<<10)
	var part []byte
	for {
		n, at, err := l.ReadAt(buf, off)
		if n == 0 {
			if err == nil && at > off {
				off = at
				continue
			}
			break
		}
		b := buf[:n]
		off = at + int64(n)
		for {
			i := bytes.IndexByte(b, '\n')
			if i < 0 {
				if len(part) < most {
					part = append(part, b...)
				}
				break
			}
			line := b[:i]
			if len(part) > 0 {
				part = append(part, line...)
				line = part
			}
			if !f(line) {
				return
			}
			part = part[:0]
			b = b[i+1:]
		}
	}
	if len(part) > 0 {
		f(part)
	}
}

// Keys turns named keys into what a terminal sends for them: "enter", "ctrl-c", "up", "f1",
// "alt-x"; single characters stand for themselves.
func Keys(names []string) ([]byte, error) {
	var out []byte
	for _, raw := range names {
		k := strings.ToLower(strings.TrimSpace(raw))
		k = strings.NewReplacer("control-", "ctrl-", "ctrl+", "ctrl-", "alt+", "alt-", "shift+", "shift-", "^", "ctrl-", "return", "enter", "escape", "esc").Replace(k)
		if utf8.RuneCountInString(raw) == 1 {
			out = append(out, raw...)
			continue
		}
		if rest, ok := strings.CutPrefix(k, "alt-"); ok {
			b, err := Keys([]string{rest})
			if err != nil {
				return nil, err
			}
			out = append(append(out, 0x1b), b...)
			continue
		}
		if rest, ok := strings.CutPrefix(k, "ctrl-"); ok && len(rest) == 1 {
			c := rest[0]
			switch {
			case c >= 'a' && c <= 'z':
				out = append(out, c-'a'+1)
				continue
			case c == '[' || c == '\\' || c == ']' || c == '^' || c == '_' || c == '@':
				out = append(out, c&0x1f)
				continue
			case c == '?':
				out = append(out, 0x7f)
				continue
			}
		}
		s, ok := keyCodes[k]
		if !ok {
			return nil, errors.New("unknown key " + fmt.Sprintf("%q", raw) + ". Use names like enter, tab, esc, up, down, left, right, home, end, pageup, pagedown, backspace, delete, space, f1 to f12, ctrl-c, alt-x, or a single character")
		}
		out = append(out, s...)
	}
	return out, nil
}

var keyCodes = map[string]string{
	"enter": "\r", "tab": "\t", "shift-tab": "\x1b[Z", "esc": "\x1b", "space": " ", "backspace": "\x7f", "delete": "\x1b[3~", "insert": "\x1b[2~",
	"up": "\x1b[A", "down": "\x1b[B", "right": "\x1b[C", "left": "\x1b[D", "home": "\x1b[H", "end": "\x1b[F", "pageup": "\x1b[5~", "pagedown": "\x1b[6~",
	"ctrl-space": "\x00", "ctrl-left": "\x1b[1;5D", "ctrl-right": "\x1b[1;5C", "ctrl-up": "\x1b[1;5A", "ctrl-down": "\x1b[1;5B",
	"f1": "\x1bOP", "f2": "\x1bOQ", "f3": "\x1bOR", "f4": "\x1bOS", "f5": "\x1b[15~", "f6": "\x1b[17~", "f7": "\x1b[18~", "f8": "\x1b[19~",
	"f9": "\x1b[20~", "f10": "\x1b[21~", "f11": "\x1b[23~", "f12": "\x1b[24~",
}
