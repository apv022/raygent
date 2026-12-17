package learn

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

// Correction is a compare-and-swap of one existing memory file. No file
// creation, deletion, rule change, or skill modification is supported.
type Correction struct {
	Device string `json:"device"`
	Name   string `json:"name"`
	Before string `json:"before"`
	After  string `json:"after"`
}

func (l *Learner) Correct(c Correction) error {
	if c.Name == "" || slug(c.Name) != c.Name || len(c.Before) > maxMemoryFile || !utf8.ValidString(c.After) || strings.ContainsRune(c.After, 0) {
		return errors.New("invalid memory")
	}
	header, _, _ := strings.Cut(c.Before, "\n")
	text := strings.TrimSpace(c.After)
	if !strings.HasPrefix(header, "# ") || !strings.HasPrefix(text, header+"\n\n") || len(text) >= maxMemoryFile {
		return errors.New("keep the original heading and a nonempty memory")
	}
	if l.sensitive(c.Name + " " + c.Before + " " + text) {
		return ErrSecret
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.path("memory"))
	if err != nil {
		return err
	}
	defer unlock()
	file := l.path("memory", c.Name+".md")
	st, err := os.Lstat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxMemoryFile {
		return errors.New("memory unavailable")
	}
	old, err := os.ReadFile(file)
	if err != nil || string(old) != c.Before {
		return errors.New("stale memory")
	}
	return writeFile(file, text+"\n")
}

// Recently changed subjects get the first share of every bounded snapshot.
// Stable names break ties when a sync operation restores identical timestamps.
func RecentMemoryNames(dir string) []string {
	ns := names(dir)
	times := map[string]time.Time{}
	for _, n := range ns {
		if fi, err := os.Lstat(filepath.Join(dir, n+".md")); err == nil {
			times[n] = fi.ModTime()
		}
	}
	sort.SliceStable(ns, func(i, j int) bool { return times[ns[i]].After(times[ns[j]]) })
	return ns
}
