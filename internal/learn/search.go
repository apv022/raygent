package learn

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type MemoryMatch struct {
	Subject  string `json:"subject"`
	Modified string `json:"modified"`
	Excerpt  string `json:"excerpt"`
}

// SearchMemory returns excerpts of current subjects. Modified is the file date.
func (l *Learner) SearchMemory(ctx context.Context, q string, allow func(string) bool) []MemoryMatch {
	dir := l.path("memory")
	hits := []MemoryMatch{}
	for i, n := range RecentMemoryNames(dir) {
		if i >= 256 || len(hits) == 3 || ctx.Err() != nil {
			break
		}
		p := filepath.Join(dir, n+".md")
		if allow != nil && !allow(p) {
			continue
		}
		st, err := os.Lstat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxMemoryFile {
			continue
		}
		b, err := os.ReadFile(p)
		if err != nil || l.sensitive(n+" "+string(b)) {
			continue
		}
		text := string(b)
		lower := strings.ToLower(text)
		pos := strings.Index(lower, q)
		if pos < 0 && !strings.Contains(strings.ToLower(n), q) {
			continue
		}
		runes := []rune(text)
		start := max(0, len([]rune(lower[:max(0, pos)]))-100)
		excerpt := string(runes[start:min(len(runes), start+320)])
		hits = append(hits, MemoryMatch{n, st.ModTime().UTC().Format(time.RFC3339), excerpt})
	}
	return hits
}
