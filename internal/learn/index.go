package learn

import (
	"fmt"
	"slices"
	"strings"
)

// Index contains only durable facts and active skill descriptions.
// No provider configuration, operational rules, tools or execution grants.
type Index struct {
	Memories []Memory
	Skills   []Hit
}

func (l *Learner) Index() Index {
	_, mem := l.List()
	// Preserve both always-on subjects even when newer notes fill the Anchor budget.
	slices.SortStableFunc(mem, func(a, b Memory) int {
		rank := func(m Memory) int {
			if m.Name == "identity" || m.Name == "preferences" {
				return 0
			}
			return 1
		}
		return rank(a) - rank(b)
	})
	var idx Index
	left := 32 << 10
	for _, m := range mem {
		left -= len(m.Name) + len(m.Text)
		if left < 0 {
			break
		}
		m.Facts = nil
		idx.Memories = append(idx.Memories, m)
	}
	idx.Skills = l.Find("", 128)
	for i := range idx.Skills {
		idx.Skills[i].Tools = ""
	}
	return idx
}

func (i Index) Summary() string {
	var b strings.Builder
	for _, m := range i.Memories {
		fmt.Fprintf(&b, "Memory · %s\n%s\n", m.Name, m.Text)
	}
	for _, s := range i.Skills {
		fmt.Fprintf(&b, "Skill · %s — %s\n", s.Name, s.Description)
	}
	return b.String()
}
