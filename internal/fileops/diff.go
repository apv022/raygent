package fileops

import (
	"fmt"
	"strings"
)

// Diff is a unified diff of a and b with three lines of context; empty when they are the same.
func Diff(name, a, b string) string {
	if a == b {
		return ""
	}
	x, y := splitLines(a), splitLines(b)
	pre := 0
	for pre < len(x) && pre < len(y) && x[pre] == y[pre] {
		pre++
	}
	post := 0
	for post < len(x)-pre && post < len(y)-pre && x[len(x)-1-post] == y[len(y)-1-post] {
		post++
	}
	type op struct {
		kind byte
		line string
	}
	var ops []op
	mx, my := x[pre:len(x)-post], y[pre:len(y)-post]
	if len(mx)*len(my) <= 4<<20 {
		w := len(my) + 1
		t := make([]int32, (len(mx)+1)*w)
		for i := len(mx) - 1; i >= 0; i-- {
			for j := len(my) - 1; j >= 0; j-- {
				if mx[i] == my[j] {
					t[i*w+j] = t[(i+1)*w+j+1] + 1
				} else {
					t[i*w+j] = max(t[(i+1)*w+j], t[i*w+j+1])
				}
			}
		}
		i, j := 0, 0
		for i < len(mx) || j < len(my) {
			switch {
			case i < len(mx) && j < len(my) && mx[i] == my[j]:
				ops = append(ops, op{' ', mx[i]})
				i, j = i+1, j+1
			case i < len(mx) && (j == len(my) || t[(i+1)*w+j] >= t[i*w+j+1]):
				ops = append(ops, op{'-', mx[i]})
				i++
			default:
				ops = append(ops, op{'+', my[j]})
				j++
			}
		}
	} else {
		for _, l := range mx {
			ops = append(ops, op{'-', l})
		}
		for _, l := range my {
			ops = append(ops, op{'+', l})
		}
	}
	const around = 3
	lead := min(pre, around)
	all := make([]op, 0, len(ops)+2*around)
	for _, l := range x[pre-lead : pre] {
		all = append(all, op{' ', l})
	}
	all = append(all, ops...)
	for _, l := range x[len(x)-post : len(x)-post+min(post, around)] {
		all = append(all, op{' ', l})
	}
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", name, name)
	la, lb := pre-lead+1, pre-lead+1
	for i := 0; i < len(all); {
		// Skip to the next change, keeping the context before it.
		k := i
		for k < len(all) && all[k].kind == ' ' {
			k++
		}
		if k == len(all) {
			break
		}
		from := max(i, k-around)
		la, lb = la+from-i, lb+from-i
		end, same := k, 0
		for end < len(all) && same <= 2*around {
			if all[end].kind == ' ' {
				same++
			} else {
				same = 0
			}
			end++
		}
		end -= max(0, same-around)
		na, nb := 0, 0
		for _, o := range all[from:end] {
			if o.kind != '+' {
				na++
			}
			if o.kind != '-' {
				nb++
			}
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", la, na, lb, nb)
		for _, o := range all[from:end] {
			out.WriteByte(o.kind)
			out.WriteString(strings.TrimSuffix(ClipLine(strings.TrimSuffix(o.line, "\n"), 0), "\r"))
			out.WriteByte('\n')
			if !strings.HasSuffix(o.line, "\n") {
				out.WriteString("\\ No newline at end of file\n")
			}
		}
		la, lb, i = la+na, lb+nb, end
	}
	return out.String()
}

func splitLines(s string) []string {
	l := strings.SplitAfter(s, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}
