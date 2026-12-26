package proc

import (
	"strings"
	"unicode/utf8"
)

// screen is a small terminal: enough of xterm to show what a full-screen program (less, vim,
// git add -p, a menu) has on display. Colours are dropped.
type screen struct {
	w, h     int
	cell     [][]rune
	alt      [][]rune // the normal screen while the alternate one is up
	x, y     int
	sx, sy   int
	top, bot int
	wrap     bool // the cursor waits past the last column
}

func newScreen(w, h int) *screen {
	s := &screen{w: w, h: h, bot: h - 1}
	s.cell = s.blank()
	return s
}

func (s *screen) blank() [][]rune {
	c := make([][]rune, s.h)
	for i := range c {
		c[i] = s.row()
	}
	return c
}

func (s *screen) row() []rune {
	r := make([]rune, s.w)
	for i := range r {
		r[i] = ' '
	}
	return r
}

func (s *screen) scroll(from, n int) { // n rows up inside [from, bot], down when negative
	for ; n > 0; n-- {
		copy(s.cell[from:s.bot], s.cell[from+1:s.bot+1])
		s.cell[s.bot] = s.row()
	}
	for ; n < 0; n++ {
		copy(s.cell[from+1:s.bot+1], s.cell[from:s.bot])
		s.cell[from] = s.row()
	}
}

func (s *screen) down() {
	if s.y == s.bot {
		s.scroll(s.top, 1)
	} else if s.y < s.h-1 {
		s.y++
	}
}

func (s *screen) write(b []byte) {
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		switch {
		case r == 0x1b:
			n = s.escape(b)
		case r == '\n', r == '\v', r == '\f':
			s.down()
			s.wrap = false
		case r == '\r':
			s.x, s.wrap = 0, false
		case r == '\b':
			s.x, s.wrap = max(0, s.x-1), false
		case r == '\t':
			s.x = min(s.w-1, (s.x/8+1)*8)
		case r < ' ' || r == 0x7f || r >= 0x80 && r < 0xa0:
		default:
			if s.wrap {
				s.x, s.wrap = 0, false
				s.down()
			}
			s.cell[s.y][s.x] = r
			if wide(r) && s.x+1 < s.w {
				s.x++
				s.cell[s.y][s.x] = 0 // the second half
			}
			if s.x == s.w-1 {
				s.wrap = true
			} else {
				s.x++
			}
		}
		b = b[n:]
	}
}

func wide(r rune) bool {
	return r >= 0x1100 && r <= 0x115f || r >= 0x2e80 && r <= 0xa4cf || r >= 0xac00 && r <= 0xd7a3 || r >= 0xf900 && r <= 0xfaff ||
		r >= 0xfe30 && r <= 0xfe6f || r >= 0xff00 && r <= 0xff60 || r >= 0x1f300 && r <= 0x1faff || r >= 0x20000 && r <= 0x3fffd
}

func (s *screen) clear(y, from, to int) {
	for x := max(0, from); x < min(to, s.w); x++ {
		s.cell[y][x] = ' '
	}
}

func (s *screen) escape(b []byte) int {
	a, final, n := escape(b)
	arg := func(i, def int) int {
		if i < len(a) && a[i] > 0 {
			return min(a[i], 10000)
		}
		return def
	}
	clampY := func(y int) int { return min(max(y, 0), s.h-1) }
	clampX := func(x int) int { return min(max(x, 0), s.w-1) }
	if final != 0 {
		s.wrap = false
	}
	switch final {
	case 'A':
		s.y = clampY(s.y - arg(0, 1))
	case 'B', 'e':
		s.y = clampY(s.y + arg(0, 1))
	case 'C', 'a':
		s.x = clampX(s.x + arg(0, 1))
	case 'D':
		s.x = clampX(s.x - arg(0, 1))
	case 'E':
		s.x, s.y = 0, clampY(s.y+arg(0, 1))
	case 'F':
		s.x, s.y = 0, clampY(s.y-arg(0, 1))
	case 'G', '`':
		s.x = clampX(arg(0, 1) - 1)
	case 'd':
		s.y = clampY(arg(0, 1) - 1)
	case 'H', 'f':
		s.y, s.x = clampY(arg(0, 1)-1), clampX(arg(1, 1)-1)
	case 'J':
		switch arg(0, 0) {
		case 0:
			s.clear(s.y, s.x, s.w)
			for y := s.y + 1; y < s.h; y++ {
				s.clear(y, 0, s.w)
			}
		case 1:
			for y := range s.y {
				s.clear(y, 0, s.w)
			}
			s.clear(s.y, 0, s.x+1)
		default:
			s.cell = s.blank()
		}
	case 'K':
		switch arg(0, 0) {
		case 0:
			s.clear(s.y, s.x, s.w)
		case 1:
			s.clear(s.y, 0, s.x+1)
		default:
			s.clear(s.y, 0, s.w)
		}
	case 'L':
		if s.y >= s.top && s.y <= s.bot {
			s.scroll(s.y, -min(arg(0, 1), s.h))
		}
	case 'M':
		if s.y >= s.top && s.y <= s.bot {
			s.scroll(s.y, min(arg(0, 1), s.h))
		}
	case 'S':
		s.scroll(s.top, min(arg(0, 1), s.h))
	case 'T':
		s.scroll(s.top, -min(arg(0, 1), s.h))
	case 'P':
		k := min(arg(0, 1), s.w-s.x)
		row := s.cell[s.y]
		copy(row[s.x:], row[s.x+k:])
		s.clear(s.y, s.w-k, s.w)
	case '@':
		k := min(arg(0, 1), s.w-s.x)
		row := s.cell[s.y]
		copy(row[s.x+k:], row[s.x:s.w-k])
		s.clear(s.y, s.x, s.x+k)
	case 'X':
		s.clear(s.y, s.x, s.x+arg(0, 1))
	case 'r':
		s.top, s.bot = clampY(arg(0, 1)-1), clampY(arg(1, s.h)-1)
		if s.top >= s.bot {
			s.top, s.bot = 0, s.h-1
		}
		s.x, s.y = 0, 0
	case 's':
		s.sx, s.sy = s.x, s.y
	case 'u':
		s.x, s.y = s.sx, s.sy
	case 0:
		seq := string(b[:n])
		switch {
		case seq == "\x1b7":
			s.sx, s.sy = s.x, s.y
		case seq == "\x1b8":
			s.x, s.y = s.sx, s.sy
		case seq == "\x1bD":
			s.down()
		case seq == "\x1bE":
			s.x = 0
			s.down()
		case seq == "\x1bM":
			if s.y == s.top {
				s.scroll(s.top, -1)
			} else {
				s.y = clampY(s.y - 1)
			}
		case seq == "\x1bc":
			*s = *newScreen(s.w, s.h)
		case strings.HasPrefix(seq, "\x1b[?") && (strings.Contains(seq, "1049") || strings.Contains(seq, "?47") || strings.Contains(seq, "1047")):
			if strings.HasSuffix(seq, "h") && s.alt == nil {
				s.alt, s.cell = s.cell, s.blank()
				s.sx, s.sy = s.x, s.y
				s.x, s.y = 0, 0
			} else if strings.HasSuffix(seq, "l") && s.alt != nil {
				s.cell, s.alt = s.alt, nil
				s.x, s.y = s.sx, s.sy
			}
		}
	}
	return n
}

func (s *screen) String() string {
	rows := make([]string, s.h)
	last := -1
	for y, r := range s.cell {
		var b strings.Builder
		for _, c := range r {
			if c != 0 {
				b.WriteRune(c)
			}
		}
		if rows[y] = strings.TrimRight(b.String(), " "); rows[y] != "" {
			last = y
		}
	}
	last = max(last, s.y)
	return strings.Join(rows[:last+1], "\n")
}

// Screen renders the terminal of a PTY process as it looks now, and where the cursor is (from 1).
func Screen(l *Log, cols, rows int) (text string, row, col int) {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	s := newScreen(cols, rows)
	to := l.Size()
	raw, _ := l.Range(max(0, to-2<<20), to) // what came before has long scrolled away
	s.write(raw)
	return s.String(), s.y + 1, s.x + 1
}
