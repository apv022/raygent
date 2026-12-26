package fileops

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"unicode"
)

// The patch format is the one of Codex's apply_patch: whole files added or deleted, and hunks of
// context, removed and added lines found by their text, not by line numbers.

type hunk struct {
	kind   byte // a add, d delete, u update
	path   string
	to     string
	add    string
	chunks []chunk
}

type chunk struct {
	at   []string // @@ anchors
	ops  []string // each line with its mark: space, - or +
	eof  bool
	line int // where in the patch it starts
}

func (c chunk) old() []string {
	var out []string
	for _, o := range c.ops {
		if o[0] != '+' {
			out = append(out, o[1:])
		}
	}
	return out
}

// PatchPaths lists the files a patch names, for the caller's checks.
func PatchPaths(text string) ([]string, error) {
	hs, err := parsePatch(text)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, h := range hs {
		out = append(out, h.path)
		if h.to != "" {
			out = append(out, h.to)
		}
	}
	return out, nil
}

func parsePatch(text string) ([]hunk, error) {
	text = strings.ReplaceAll(strings.TrimSpace(text), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	// Tolerate a here-document or a code fence around the patch.
	for len(lines) > 0 && !strings.HasPrefix(lines[0], "*** ") {
		if t := strings.TrimSpace(lines[0]); t == "" || strings.HasPrefix(t, "```") || strings.Contains(t, "<<") || t == "apply_patch" {
			lines = lines[1:]
			continue
		}
		return nil, errors.New("a patch starts with the line *** Begin Patch")
	}
	base := strings.Count(text, "\n") + 1 - len(lines)
	if len(lines) == 0 {
		return nil, errors.New("the patch is empty")
	}
	if strings.TrimSpace(lines[0]) == "*** Begin Patch" {
		lines = lines[1:]
		base++
	}
	var out []hunk
	i := 0
	header := func(l string) bool {
		for _, p := range []string{"*** Add File: ", "*** Delete File: ", "*** Update File: ", "*** End Patch", "*** Begin Patch"} {
			if strings.HasPrefix(l, p) {
				return true
			}
		}
		return false
	}
	for i < len(lines) {
		l := strings.TrimRight(lines[i], " \t")
		switch {
		case l == "*** End Patch":
			if len(out) == 0 {
				return nil, errors.New("the patch changes nothing")
			}
			return out, nil
		case l == "":
			i++
		case strings.HasPrefix(l, "*** Add File: "):
			h := hunk{kind: 'a', path: strings.TrimSpace(l[len("*** Add File: "):])}
			var b strings.Builder
			for i++; i < len(lines) && !header(lines[i]); i++ {
				if !strings.HasPrefix(lines[i], "+") {
					if strings.TrimSpace(lines[i]) == "" {
						b.WriteByte('\n')
						continue
					}
					return nil, fmt.Errorf("patch line %d: every line of the new file %s starts with +", base+i+1, h.path)
				}
				b.WriteString(lines[i][1:] + "\n")
			}
			h.add = b.String()
			out = append(out, h)
		case strings.HasPrefix(l, "*** Delete File: "):
			out = append(out, hunk{kind: 'd', path: strings.TrimSpace(l[len("*** Delete File: "):])})
			i++
		case strings.HasPrefix(l, "*** Update File: "):
			h := hunk{kind: 'u', path: strings.TrimSpace(l[len("*** Update File: "):])}
			i++
			if i < len(lines) && strings.HasPrefix(lines[i], "*** Move to: ") {
				h.to = strings.TrimSpace(lines[i][len("*** Move to: "):])
				i++
			}
			var c *chunk
			open := func() {
				h.chunks = append(h.chunks, chunk{line: base + i + 1})
				c = &h.chunks[len(h.chunks)-1]
			}
			for ; i < len(lines) && !header(lines[i]); i++ {
				l := lines[i]
				switch {
				case strings.HasPrefix(l, "@@"):
					if c == nil || len(c.ops) > 0 {
						open()
					}
					a := strings.TrimSpace(strings.TrimPrefix(l, "@@"))
					if j := strings.Index(a, "@@"); j >= 0 && strings.HasPrefix(a, "-") { // a git hunk header
						a = strings.TrimSpace(a[j+2:])
					} else {
						a = strings.TrimSpace(strings.TrimSuffix(a, "@@"))
					}
					if a != "" {
						c.at = append(c.at, a)
					}
				case strings.TrimRight(l, " \t") == "*** End of File":
					if c == nil {
						open()
					}
					c.eof = true
				case l == "":
					if c == nil {
						open()
					}
					c.ops = append(c.ops, " ")
				case l[0] == ' ' || l[0] == '-' || l[0] == '+':
					if c == nil {
						open()
					}
					c.ops = append(c.ops, l)
				case strings.HasPrefix(l, `\ No newline`):
				default:
					return nil, fmt.Errorf("patch line %d: in %s a line starts with a space, - or +, not %q", base+i+1, h.path, ClipLine(l, 0))
				}
			}
			if len(h.chunks) == 0 && h.to == "" {
				return nil, fmt.Errorf("the update of %s has no changes", h.path)
			}
			out = append(out, h)
		default:
			return nil, fmt.Errorf("patch line %d: expected *** Add File, *** Update File, *** Delete File or *** End Patch, not %q", base+i+1, ClipLine(l, 0))
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the patch changes nothing")
	}
	return out, nil // a missing *** End Patch is forgiven
}

// planned is one file's change, worked out before anything is written.
type planned struct {
	f       file
	name    string
	data    string
	remove  bool
	change  Change
	written bool
}

func patch(q Request) Result {
	hs, err := parsePatch(q.Patch)
	if err != nil {
		return failf("The patch was not applied. %v", err)
	}
	resolve := func(p string) (string, error) {
		if p == "" || strings.ContainsRune(p, 0) {
			return "", errors.New("a file name is missing")
		}
		p = q.abs(p)
		if q.Check != nil {
			return q.Check(p)
		}
		return p, nil
	}
	var paths []string
	for i := range hs {
		for _, p := range []*string{&hs[i].path, &hs[i].to} {
			if *p == "" && p == &hs[i].to {
				continue
			}
			if *p, err = resolve(*p); err != nil {
				return failf("The patch was not applied. %v", err)
			}
			paths = append(paths, *p)
		}
	}
	defer lock(paths...)()
	var plan []*planned
	byPath := map[string]*planned{}
	get := func(p string) (*planned, error) {
		if x := byPath[p]; x != nil {
			return x, nil
		}
		f, err := load(p, q.NoFollow)
		if err != nil {
			return nil, fmt.Errorf("%s: %v", q.show(p), err)
		}
		x := &planned{f: f, name: p, data: string(f.data), remove: !f.exists}
		byPath[p] = x
		plan = append(plan, x)
		return x, nil
	}
	bad := func(i int, err error) Result {
		return failf("Nothing was changed. Part %d of %d of the patch failed: %v", i+1, len(hs), err)
	}
	for i, h := range hs {
		x, err := get(h.path)
		if err != nil {
			return bad(i, err)
		}
		switch h.kind {
		case 'a':
			if !x.remove {
				return bad(i, fmt.Errorf("%s already exists. Use *** Update File, or delete it first", q.show(h.path)))
			}
			x.data, x.remove, x.change = h.add, false, Change{Path: h.path, Kind: "added"}
		case 'd':
			if x.remove {
				return bad(i, fmt.Errorf("%s does not exist, so it cannot be deleted", q.show(h.path)))
			}
			x.data, x.remove, x.change = "", true, Change{Path: h.path, Kind: "deleted"}
		case 'u':
			if x.remove {
				return bad(i, fmt.Errorf("%s does not exist.%s", q.show(h.path), q.similar(h.path)))
			}
			data := x.data
			if len(h.chunks) > 0 {
				if data, err = applyChunks(x.data, h.chunks); err != nil {
					return bad(i, fmt.Errorf("%s: %v", q.show(h.path), err))
				}
			}
			if h.to == "" || h.to == h.path {
				x.data = data
				if x.change.Kind == "" {
					x.change = Change{Path: h.path, Kind: "updated"}
				}
				break
			}
			y, err := get(h.to)
			if err != nil {
				return bad(i, err)
			}
			if !y.remove {
				return bad(i, fmt.Errorf("%s already exists, so %s cannot move there", q.show(h.to), q.show(h.path)))
			}
			y.data, y.remove, y.f.mode = data, false, x.f.mode
			y.change = Change{Path: h.path, To: h.to, Kind: "moved"}
			x.data, x.remove, x.change = "", true, Change{}
		}
	}
	undo := func() string {
		left := ""
		for _, x := range slices.Backward(plan) {
			if !x.written {
				continue
			}
			var err error
			if x.f.exists {
				if err = x.f.store(x.f.data); err == nil {
					err = os.Chmod(x.f.path, x.f.mode)
				}
			} else {
				err = os.Remove(x.f.path)
			}
			if err != nil {
				left += fmt.Sprintf(" %s could not be put back: %v.", q.show(x.name), err)
			}
		}
		if left == "" {
			return "Everything was put back."
		}
		return strings.TrimSpace(left)
	}
	for _, x := range plan {
		if x.remove == !x.f.exists && x.data == string(x.f.data) {
			continue
		}
		var err error
		if x.remove {
			if x.f.exists {
				err = os.Remove(x.name)
			}
		} else {
			if err = x.f.store([]byte(x.data)); err == nil && !x.f.exists && x.f.mode != 0o644 {
				err = os.Chmod(x.f.path, x.f.mode)
			}
		}
		if err != nil {
			return failf("The patch failed while writing %s: %v. %s", q.show(x.name), err, undo())
		}
		x.written = true
	}
	var out, diffs strings.Builder
	r := Result{}
	for _, x := range plan {
		c := x.change
		switch c.Kind {
		case "":
			continue
		case "moved":
			fmt.Fprintf(&out, "moved %s to %s\n", q.show(c.Path), q.show(c.To))
			if old := byPath[c.Path]; old != nil {
				diffs.WriteString(Diff(q.show(c.To), string(old.f.data), x.data))
			}
		case "updated":
			fmt.Fprintf(&out, "updated %s\n", q.show(c.Path))
			diffs.WriteString(Diff(q.show(c.Path), string(x.f.data), x.data))
		case "added":
			fmt.Fprintf(&out, "added %s (%d lines)\n", q.show(c.Path), strings.Count(x.data, "\n"))
		default:
			fmt.Fprintf(&out, "%s %s\n", c.Kind, q.show(c.Path))
		}
		r.Changes = append(r.Changes, c)
	}
	r.Text = out.String() + clipDiff(diffs.String())
	r.Text = strings.TrimRight(r.Text, "\n")
	return r
}

func trimEnd(s string) string { return strings.TrimRightFunc(s, unicode.IsSpace) }

// find looks for want in lines from start on, in looser and looser ways. The first way that hits
// anything decides, and must hit once unless anchored says where to look.
func find(lines, want []string, start int, eof, anchored bool) (int, error) {
	ways := []func(string) string{
		func(s string) string { return s }, trimEnd, strings.TrimSpace, func(s string) string { return plainText(strings.TrimSpace(s)) },
	}
	for _, way := range ways {
		var hits []int
		for i := start; i+len(want) <= len(lines); i++ {
			ok := true
			for j, w := range want {
				if way(lines[i+j]) != way(w) {
					ok = false
					break
				}
			}
			if ok {
				hits = append(hits, i)
			}
		}
		if len(hits) == 0 {
			continue
		}
		if eof {
			if last := hits[len(hits)-1]; last+len(want) == len(lines) {
				return last, nil
			}
		}
		if len(hits) > 1 && !anchored {
			var at []string
			for _, h := range hits[:min(5, len(hits))] {
				at = append(at, fmt.Sprint(h+1))
			}
			return -1, fmt.Errorf("its lines match %d places (lines %s). Add lines around it, or an @@ line with the function or section it is in", len(hits), strings.Join(at, ", "))
		}
		return hits[0], nil
	}
	return -1, nil
}

func applyChunks(src string, chunks []chunk) (string, error) {
	v := newView(src)
	lines := strings.Split(v.text, "\n")
	// The piece after the last newline is not a line, unless the file ends without one.
	endNL := strings.HasSuffix(v.text, "\n") || v.text == ""
	if endNL {
		lines = lines[:len(lines)-1]
	}
	type edit struct {
		at, n int
		new   []string
	}
	var edits []edit
	cur := 0
	for _, c := range chunks {
		where := fmt.Sprintf("the change at patch line %d ", c.line)
		for _, a := range c.at {
			at, err := find(lines, []string{a}, cur, false, true)
			if err != nil || at < 0 {
				// The anchor may be only part of a line, such as a function's name.
				at = -1
				for i := cur; i < len(lines); i++ {
					if strings.Contains(plainText(lines[i]), plainText(a)) {
						at = i
						break
					}
				}
			}
			if at < 0 {
				return "", fmt.Errorf("%sstarts after %q, which is not in the file (after line %d)", where, a, cur)
			}
			cur = at + 1
		}
		old, ops := c.old(), c.ops
		if len(old) == 0 { // only additions: after the anchor, else at the end
			at := len(lines)
			if len(c.at) > 0 && !c.eof {
				at = cur
			}
			var add []string
			for _, o := range ops {
				add = append(add, o[1:])
			}
			edits = append(edits, edit{at, 0, add})
			continue
		}
		anchored := len(c.at) > 0
		at, err := find(lines, old, cur, c.eof, anchored)
		if at < 0 && err == nil && anchored && cur > 0 {
			at, err = find(lines, old, cur-1, c.eof, true) // the anchor line itself is in the hunk
		}
		if at < 0 && err == nil && len(old) > 1 && ops[len(ops)-1] == " " {
			old, ops = old[:len(old)-1], ops[:len(ops)-1] // a blank line that only ended the patch
			at, err = find(lines, old, cur, c.eof, anchored)
		}
		if err != nil {
			return "", fmt.Errorf("%sis not clear: %v", where, err)
		}
		if at < 0 {
			if early, _ := find(lines, old, 0, c.eof, true); early >= 0 && early < cur {
				return "", fmt.Errorf("%smatches line %d, which is before the one applied last. Put the changes in the order of the file", where, early+1)
			}
			return "", fmt.Errorf("%sdid not match the file. Expected:\n%s%s", where, strings.Join(clipLines(old), "\n"), missHint(v.text, strings.Join(old, "\n"), ""))
		}
		// Lines that stay keep their bytes from the file, whatever the patch wrote.
		var put []string
		i := at
		for _, o := range ops {
			switch o[0] {
			case ' ':
				put = append(put, lines[i])
				i++
			case '-':
				i++
			default:
				put = append(put, o[1:])
			}
		}
		edits = append(edits, edit{at, len(old), put})
		cur = at + len(old)
	}
	nl := "\n"
	if len(v.cr)*2 > strings.Count(v.text, "\n") {
		nl = "\r\n"
	}
	// Untouched lines keep their own endings: take them from the source, whole.
	raw := strings.SplitAfter(src, "\n")
	if raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	slices.SortStableFunc(edits, func(a, b edit) int { return a.at - b.at })
	var b strings.Builder
	at := 0
	for _, e := range edits {
		if e.at < at {
			return "", errors.New("two changes overlap")
		}
		for ; at < e.at; at++ {
			b.WriteString(raw[at])
			if at == len(raw)-1 && !strings.HasSuffix(raw[at], "\n") && len(e.new) > 0 {
				b.WriteString(nl)
			}
		}
		for _, l := range e.new {
			b.WriteString(l + nl)
		}
		at += e.n
	}
	for ; at < len(raw); at++ {
		b.WriteString(raw[at])
	}
	out := b.String()
	if !endNL && len(edits) > 0 && edits[len(edits)-1].at+edits[len(edits)-1].n == len(lines) {
		out = strings.TrimSuffix(out, nl) // the file had no newline at its end: keep it so
	}
	return out, nil
}

func clipLines(ls []string) []string {
	var out []string
	for i, l := range ls {
		if i == 12 {
			return append(out, "...")
		}
		out = append(out, ClipLine(l, 0))
	}
	return out
}
