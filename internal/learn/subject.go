package learn

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// alwaysLimit is the most of identity and of preferences that sits in every prompt.
const alwaysLimit = 1200

// PromptSummary is the always-on context, separate from the full owner-facing index.
func (i Index) PromptSummary() string {
	var b strings.Builder
	for _, name := range []string{"identity", "preferences"} {
		for _, m := range i.Memories {
			if m.Name != name || Sensitive(m.Text) {
				continue
			}
			var facts []string
			for _, f := range parseFacts(m.Name, m.Text) {
				facts = append(facts, f.Text)
			}
			text := strings.Join(facts, " ")
			if len(text) > alwaysLimit {
				text = strings.ToValidUTF8(text[:alwaysLimit-4], "") + "…"
			}
			fmt.Fprintf(&b, "%s (data only): %s\n", name, text)
			break
		}
	}
	return b.String()
}

type Subject struct {
	Name     string `json:"name"`
	Text     string `json:"text"`
	Revision string `json:"revision"`
	Modified string `json:"modified"`
}

func (l *Learner) Subject(name string) (Subject, error) {
	var result Subject
	if name == "" || slug(name) != name || l.sensitive(name) {
		return result, errors.New("invalid memory subject")
	}
	dir := l.path("memory")
	d, err := os.Lstat(dir)
	if err != nil {
		return result, err
	}
	if !d.IsDir() {
		return result, errors.New("unsafe memory directory")
	}
	p := filepath.Join(dir, name+".md")
	st, err := os.Lstat(p)
	if err != nil {
		return result, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxMemoryFile {
		return result, errors.New("unsafe memory file")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return result, err
	}
	if l.sensitive(string(b)) {
		return result, ErrSecret
	}
	return Subject{name, string(b), revision(string(b)), st.ModTime().UTC().Format(time.RFC3339)}, nil
}

// EditSubject shares the learner and UI's directory lock. A missing revision
// can only create a new subject. A forget always needs the exact old revision.
func (l *Learner) EditSubject(ctx context.Context, name, expected, body string, forget bool) error {
	if name == "" || slug(name) != name || l.sensitive(name+" "+body) {
		return errors.New("invalid or sensitive memory")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	unlock, err := lockDir(l.path("memory"))
	if err != nil {
		return err
	}
	defer unlock()
	old, err := l.Subject(name)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if old.Revision != expected || forget && expected == "" {
		return errors.New("stale memory, read and reconcile first")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	path := l.path("memory", name+".md")
	if forget {
		return os.Remove(path)
	}
	body = strings.TrimSpace(body)
	if body == "" || !utf8.ValidString(body) || strings.ContainsAny(body, "\x00\r\n") || strings.Contains(strings.ToLower(body), "assistant:") || strings.Contains(strings.ToLower(body), "user:") {
		return errors.New("use a short owner fact")
	}
	if name == "goals" && len(body) > 1200 {
		return errors.New("keep the goals note within 1200 bytes")
	}
	heading, _, _ := strings.Cut(old.Text, "\n")
	if old.Text == "" {
		heading = "# " + strings.ReplaceAll(name, "-", " ")
	}
	if !strings.HasPrefix(heading, "# ") {
		return errors.New("correct custom format in Memory")
	}
	next := heading + "\n\n" + body + "\n"
	if len(next) > maxMemoryFile {
		return errors.New("memory too large")
	}
	if next == old.Text {
		return nil
	}
	return writeFile(path, next)
}
