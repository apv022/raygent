package fileops

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// span is a match in the text, as byte offsets.
type span struct{ start, end int }

// plainText turns typographic quotes, dashes and spaces into ASCII, as models write them.
func plainText(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case '‘', '’', '‚', '‛':
			return '\''
		case '“', '”', '„', '‟':
			return '"'
		case '‐', '‑', '‒', '–', '—', '―', '−':
			return '-'
		case '\u00A0', '\u202F', '\u205F', '\u3000':
			return ' '
		}
		if r >= '\u2002' && r <= '\u200A' {
			return ' '
		}
		return r
	}, s)
}

// lfView is text with every CRLF read as LF, and where each removed CR was.
type lfView struct {
	src, text string
	cr        []int // offsets in text before which a CR was dropped
}

func newView(src string) lfView {
	v := lfView{src: src, text: src}
	if !strings.Contains(src, "\r\n") {
		return v
	}
	var b strings.Builder
	for i := 0; i < len(src); i++ {
		if src[i] == '\r' && i+1 < len(src) && src[i+1] == '\n' {
			v.cr = append(v.cr, b.Len())
			continue
		}
		b.WriteByte(src[i])
	}
	v.text = b.String()
	return v
}

// at maps an offset in text back to the source. A CR belongs to the newline after it.
func (v lfView) at(off int) int {
	n, _ := slices.BinarySearch(v.cr, off)
	return off + n
}

// endings writes repl with the line endings of the region it replaces.
func (v lfView) endings(s span, repl string) string {
	if len(v.cr) == 0 || !strings.Contains(repl, "\n") {
		return repl
	}
	region := v.src[v.at(s.start):v.at(s.end)]
	if !strings.Contains(region, "\n") {
		region = v.src
	}
	if crlf := strings.Count(region, "\r\n"); crlf*2 > strings.Count(region, "\n") {
		return strings.ReplaceAll(repl, "\n", "\r\n")
	}
	return repl
}

var numbered = regexp.MustCompile(`^\d+: ?`)

// Replace swaps old for new in src. It tries the exact text first and then, only for what
// differs in ways nobody means, typographic characters, spaces at line ends and indentation.
// Each way must find one place unless all is set. how says which looser way matched.
func Replace(src, old, new string, all bool) (out string, n int, how string, err error) {
	if old == "" {
		return "", 0, "", errors.New("the old text is empty. Use write to create or replace a whole file")
	}
	if old == new {
		return "", 0, "", errors.New("the old and new text are the same")
	}
	v := newView(src)
	old, repl := strings.ReplaceAll(old, "\r\n", "\n"), strings.ReplaceAll(new, "\r\n", "\n")
	found, reindent := exact(v.text, old), func(_ span, r string) string { return r }
	if len(found) == 0 {
		if found = looseText(v.text, old); len(found) > 0 {
			how = "after ignoring typographic quotes, dashes and spaces"
		}
	}
	if len(found) == 0 {
		same := func(a, b string) bool {
			return plainText(strings.TrimRightFunc(a, unicode.IsSpace)) == plainText(strings.TrimRightFunc(b, unicode.IsSpace))
		}
		if found = wholeLines(v.text, old, same); len(found) > 0 {
			how = "after ignoring spaces at line ends"
			reindent = keepLastNewline(old)
		}
	}
	if len(found) == 0 {
		same := func(a, b string) bool { return plainText(strings.TrimSpace(a)) == plainText(strings.TrimSpace(b)) }
		var fit []span
		shifts := map[span]func(string) string{}
		for _, s := range wholeLines(v.text, old, same) {
			if shift, ok := indentShift(v.text[s.start:s.end], old); ok {
				fit = append(fit, s)
				shifts[s] = shift
			}
		}
		if found = fit; len(found) > 0 {
			how = "after ignoring indentation, which was kept as in the file"
			last := keepLastNewline(old)
			reindent = func(s span, r string) string { return last(s, shifts[s](r)) }
		}
	}
	if len(found) == 0 {
		lines := strings.Split(old, "\n")
		if every := !slices.ContainsFunc(lines, func(l string) bool { return l != "" && !numbered.MatchString(l) }); every {
			strip := func(s string) string {
				ls := strings.Split(s, "\n")
				for i := range ls {
					ls[i] = numbered.ReplaceAllString(ls[i], "")
				}
				return strings.Join(ls, "\n")
			}
			if o, k, h, e := Replace(src, strip(old), strip(new), all); e == nil {
				if h == "" {
					h = "after removing the line numbers from the old text"
				}
				return o, k, h, nil
			}
		}
		return "", 0, "", errors.New("The old text was not found." + missHint(v.text, old, repl))
	}
	if len(found) > 1 && !all {
		var at []string
		for _, s := range found[:min(5, len(found))] {
			at = append(at, fmt.Sprint(1+strings.Count(v.text[:s.start], "\n")))
		}
		return "", 0, "", fmt.Errorf("The old text is in %d places (lines %s). Include more lines around it so it is unique, or set all to true", len(found), strings.Join(at, ", "))
	}
	var b strings.Builder
	last := 0
	for _, s := range found {
		b.WriteString(src[last:v.at(s.start)])
		b.WriteString(v.endings(s, reindent(s, repl)))
		last = v.at(s.end)
	}
	b.WriteString(src[last:])
	return b.String(), len(found), how, nil
}

// keepLastNewline: a line match covers its lines without the last newline unless old ends in one.
func keepLastNewline(string) func(span, string) string {
	return func(_ span, r string) string { return r }
}

func exact(text, old string) []span {
	var out []span
	for off := 0; ; {
		i := strings.Index(text[off:], old)
		if i < 0 {
			return out
		}
		out = append(out, span{off + i, off + i + len(old)})
		off += i + len(old)
	}
}

// looseText finds old in text comparing plainText, and maps the hits back rune by rune.
func looseText(text, old string) []span {
	p, o := plainText(text), plainText(old)
	hits := exact(p, o)
	if len(hits) == 0 {
		return nil
	}
	// Offsets differ because the plain characters are shorter: walk both once.
	pos := map[int]int{}
	need := map[int]bool{}
	for _, h := range hits {
		need[h.start], need[h.end] = true, true
	}
	at := 0
	for i, r := range text {
		if need[at] {
			if _, ok := pos[at]; !ok {
				pos[at] = i
			}
		}
		at += len(plainText(string(r)))
	}
	pos[at] = len(text)
	out := make([]span, len(hits))
	for i, h := range hits {
		out[i] = span{pos[h.start], pos[h.end]}
	}
	return out
}

// wholeLines finds runs of lines equal to old's lines under same.
func wholeLines(text, old string, same func(a, b string) bool) []span {
	want := strings.Split(old, "\n")
	trailing := strings.HasSuffix(old, "\n")
	if trailing {
		want = want[:len(want)-1]
	}
	blank := !slices.ContainsFunc(want, func(l string) bool { return strings.TrimSpace(l) != "" })
	if blank {
		return nil
	}
	var out []span
	lines := strings.SplitAfter(text, "\n")
	starts := make([]int, len(lines)+1)
	for i, l := range lines {
		starts[i+1] = starts[i] + len(l)
	}
	for i := 0; i+len(want) <= len(lines); i++ {
		ok := true
		for j, w := range want {
			if !same(strings.TrimSuffix(lines[i+j], "\n"), w) {
				ok = false
				break
			}
		}
		end := starts[i+len(want)]
		if !ok || trailing && !strings.HasSuffix(lines[i+len(want)-1], "\n") {
			continue
		}
		if !trailing && strings.HasSuffix(lines[i+len(want)-1], "\n") {
			end--
		}
		out = append(out, span{starts[i], end})
		i += len(want) - 1
	}
	return out
}

func indentOf(l string) string { return l[:len(l)-len(strings.TrimLeft(l, " \t"))] }

// indentShift finds the one change of indentation that turns old into the file's region, and
// returns how to apply it to the replacement. ok is false when lines moved by different amounts.
func indentShift(region, old string) (func(string) string, bool) {
	a, b := strings.Split(region, "\n"), strings.Split(old, "\n")
	add, cut, set := "", "", false
	for i := range min(len(a), len(b)) {
		if strings.TrimSpace(b[i]) == "" {
			continue
		}
		have, gave := indentOf(a[i]), indentOf(b[i])
		var x, y string
		switch {
		case strings.HasSuffix(have, gave):
			x = have[:len(have)-len(gave)]
		case strings.HasSuffix(gave, have):
			y = gave[:len(gave)-len(have)]
		default:
			return nil, false
		}
		if set && (x != add || y != cut) {
			return nil, false
		}
		add, cut, set = x, y, true
	}
	return func(s string) string {
		ls := strings.Split(s, "\n")
		for i, l := range ls {
			if strings.TrimSpace(l) == "" {
				continue
			}
			ls[i] = add + strings.TrimPrefix(l, cut)
		}
		return strings.Join(ls, "\n")
	}, true
}

// missHint helps the next try: the change may be there already, or these are the closest lines.
func missHint(text, old, new string) string {
	if n := strings.TrimSpace(new); len(n) >= 20 && strings.Contains(plainText(text), plainText(n)) {
		return " The new text is already in the file, so this change may have been made before."
	}
	key := func(l string) string { return strings.Join(strings.Fields(plainText(l)), " ") }
	word := func(l string) bool {
		return strings.ContainsFunc(l, func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) })
	}
	lines, want := strings.Split(text, "\n"), strings.Split(old, "\n")
	where := map[string][]int{}
	for i, l := range lines {
		if k := key(l); word(k) {
			where[k] = append(where[k], i)
		}
	}
	votes, wanted := map[int]int{}, 0
	for j, l := range want {
		k := key(l)
		if !word(k) {
			continue
		}
		wanted++
		for _, i := range where[k] {
			votes[i-j]++
		}
	}
	best, count := 0, 0
	for at, n := range votes {
		if n > count || n == count && at < best {
			best, count = at, n
		}
	}
	if count == 0 || count*3 < wanted {
		// Nothing lines up whole: look for the line most like the first one with words.
		for _, l := range want {
			k := key(l)
			if !word(k) || len(k) < 6 {
				continue
			}
			d, at := len(k)/3+1, -1
			for i, have := range lines {
				h := key(have)
				if len(h)-len(k) > d || len(k)-len(h) > d {
					continue
				}
				if x := distance(k, h); x < d {
					d, at = x, i
				}
			}
			if at >= 0 {
				return "\nThe closest line in the file:\n" + fmt.Sprintf("%d: %s", at+1, ClipLine(lines[at], 0))
			}
			break
		}
		return " Read the file again and copy the text exactly."
	}
	var b strings.Builder
	b.WriteString("\nThe closest lines in the file:")
	from, to := max(0, best), min(len(lines), best+len(want), max(0, best)+16)
	for i := from; i < to; i++ {
		fmt.Fprintf(&b, "\n%d: %s", i+1, ClipLine(lines[i], 0))
	}
	return b.String()
}
