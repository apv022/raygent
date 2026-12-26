package learn

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func draft(name string, tools ...string) Draft {
	return Draft{Name: name, Description: "Tidy a BibTeX entry", Body: "1. One field per line.\n2. Order: author, title, year.",
		Tools: tools, ExampleInput: "@book{a, year={1}, author={B}}", ExampleOutput: "@book{a,\n  author = {B},\n  year = {1}\n}"}
}

func TestSaveDraftLowRiskIsUsableAtOnce(t *testing.T) {
	l := &Learner{Dir: t.TempDir()}
	s, err := l.SaveDraft(draft("BibTeX tidy"))
	if err != nil || s.State != "draft" || s.Name != "bibtex-tidy" {
		t.Fatalf("%+v %v", s, err)
	}
	if hits := l.Find("bibtex", 5); len(hits) != 1 || hits[0].Status != "draft" {
		t.Fatalf("find: %+v", hits)
	}
	if _, err := l.SaveDraft(draft("bibtex-tidy")); err == nil {
		t.Fatal("a second save overwrote the skill")
	}
	if s, err := l.SaveDraft(draft("bibtex-run", "run", "skills")); err != nil || s.State != "draft" {
		t.Fatalf("runner-only draft: %+v %v", s, err)
	}
}

func TestSaveDraftRiskySecretsAndUntested(t *testing.T) {
	l := &Learner{Dir: t.TempDir()}
	s, err := l.SaveDraft(draft("deadline-sync", "tasks", "web_read"))
	if err != nil || s.State != "pending" || !strings.Contains(s.Note, "tasks, web_read") {
		t.Fatalf("risky draft: %+v %v", s, err)
	}
	if len(l.Find("", 10)) != 0 {
		t.Fatal("a pending draft is findable")
	}
	if _, err := l.Load("deadline-sync"); err == nil {
		t.Fatal("a pending draft loads")
	}
	d := draft("with-secret")
	d.Body += "\n3. Log in with password: hunter2hunter2"
	if _, err := l.SaveDraft(d); !errors.Is(err, ErrSecret) {
		t.Fatalf("secret: %v", err)
	}
	d = draft("untested")
	d.ExampleOutput = ""
	if _, err := l.SaveDraft(d); err == nil {
		t.Fatal("an untested draft was saved")
	}
	d = draft("long")
	d.Description = strings.Repeat("x", 201)
	if _, err := l.SaveDraft(d); err == nil {
		t.Fatal("a long description was saved")
	}
}

// Retiring a stale unpinned skill moves it to skills-archive/ (restorable), keeps an older
// archived copy of the same name, and leaves pinned skills alone.
func TestRetireStaleIsRecoverable(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	l := &Learner{Dir: dir, Now: func() time.Time { return now }}
	for _, n := range []string{"old", "pinned"} {
		if _, err := l.SaveDraft(draft(n)); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Act("pinned", "pin"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "skills-archive", "old.md"), []byte("older copy"), 0o644); err != nil {
		if err := os.MkdirAll(filepath.Join(dir, "skills-archive"), 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, "skills-archive", "old.md"), []byte("older copy"), 0o644)
	}
	_, _ = l.Load("old")
	now = now.Add(StaleAfter + time.Hour)
	l.Maintain()
	if _, err := os.Stat(filepath.Join(dir, "skills", "old.md")); err == nil {
		t.Fatal("stale skill still active")
	}
	if _, err := os.Stat(filepath.Join(dir, "skills", "pinned.md")); err != nil {
		t.Fatal("pinned skill was retired")
	}
	b, _ := os.ReadFile(filepath.Join(dir, "skills-archive", "old.md"))
	if string(b) != "older copy" {
		t.Fatal("retiring overwrote the older archived copy")
	}
	ents, _ := os.ReadDir(filepath.Join(dir, "skills-archive"))
	if len(ents) != 2 {
		t.Fatalf("archive: %d files", len(ents))
	}
	if err := l.Act("old", "restore"); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Load("old"); err != nil {
		t.Fatal("restore did not bring the skill back")
	}
}
