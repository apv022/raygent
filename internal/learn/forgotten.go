package learn

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"sort"
	"strings"
)

// What the owner had forgotten must not come back through automatic learning. Only short
// hashes of its words are kept, never the text; the newest 200 entries.

func (l *Learner) forgottenFile() string { return l.path("memory", "forgotten.txt") }

func wordHashes(text string) []string {
	var out []string
	for t := range termSet(text) {
		h := sha256.Sum256([]byte("raygent forgets " + t))
		out = append(out, hex.EncodeToString(h[:6]))
	}
	sort.Strings(out)
	return out
}

func (l *Learner) forgottenLines() []string {
	b, err := os.ReadFile(l.forgottenFile())
	if err != nil {
		return nil
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		if s := strings.TrimSpace(sc.Text()); s != "" {
			out = append(out, s)
		}
	}
	return out[max(0, len(out)-200):]
}

func matchHashes(line string, have []string) bool {
	want := strings.Fields(line)
	if len(want) == 0 || len(have) == 0 {
		return false
	}
	set := map[string]bool{}
	for _, h := range have {
		set[h] = true
	}
	hit := 0
	for _, h := range want {
		if set[h] {
			hit++
		}
	}
	return float64(hit) >= 0.6*float64(min(len(want), len(have)))
}

func (l *Learner) wasForgotten(text string) bool {
	have := wordHashes(text)
	for _, line := range l.forgottenLines() {
		if matchHashes(line, have) {
			return true
		}
	}
	return false
}

func (l *Learner) markForgotten(text string) {
	if h := wordHashes(text); len(h) > 0 {
		_ = writeFile(l.forgottenFile(), strings.Join(append(l.forgottenLines(), strings.Join(h, " ")), "\n")+"\n")
	}
}

// unforget: the owner said it again on purpose.
func (l *Learner) unforget(text string) {
	lines, have := l.forgottenLines(), wordHashes(text)
	kept := lines[:0:0]
	for _, line := range lines {
		if !matchHashes(line, have) {
			kept = append(kept, line)
		}
	}
	if len(kept) != len(lines) {
		_ = writeFile(l.forgottenFile(), strings.Join(kept, "\n")+"\n")
	}
}
