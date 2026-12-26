package learn

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubjectRevision(t *testing.T) {
	l := &Learner{Dir: t.TempDir()}
	ctx := t.Context()
	if err := l.EditSubject(ctx, "studio", "", "Natural light", false); err != nil {
		t.Fatal(err)
	}
	m, err := l.Subject("studio")
	if err != nil || m.Modified == "" || m.Revision == "" {
		t.Fatal(m, err)
	}
	if err = l.EditSubject(ctx, "studio", m.Revision, "Soft light", false); err != nil {
		t.Fatal(err)
	}
	if err = l.EditSubject(ctx, "studio", m.Revision, "", true); err == nil {
		t.Fatal("stale forget")
	}
	if err = l.EditSubject(ctx, "studio", m.Revision, "Old", false); err == nil {
		t.Fatal("stale correction")
	}
	for _, name := range []string{"../other", "unknown/other", "identity"} {
		if err = l.EditSubject(ctx, name, "", "password=abc", false); err == nil {
			t.Fatal("accepted secret")
		}
	}
	if err = os.WriteFile(filepath.Join(l.Dir, "memory", "studio (conflict from desk today).md"), []byte("Conflicting light"), 0600); err != nil {
		t.Fatal(err)
	}
	if hits := l.SearchMemory(ctx, "light", func(string) bool { return false }); len(hits) != 0 {
		t.Fatal("file rule bypassed")
	}
	hits := l.SearchMemory(ctx, "light", nil)
	if len(hits) != 1 || !strings.Contains(hits[0].Excerpt, "Soft light") {
		t.Fatal(hits)
	}
	m, err = l.Subject("studio")
	if err != nil {
		t.Fatal(err)
	}
	if err = l.EditSubject(ctx, m.Name, m.Revision, "", true); err != nil {
		t.Fatal(err)
	}
	if len(l.SearchMemory(ctx, "light", nil)) != 0 {
		t.Fatal("did not forget")
	}
}
func TestPromptSummaryBound(t *testing.T) {
	i := Index{Memories: []Memory{{Name: "random", Text: "unrelated"}, {Name: "identity", Text: "Example"}, {Name: "preferences", Text: strings.Repeat("short ", 500)}}}
	got := i.PromptSummary()
	if !strings.Contains(got, "Example") || strings.Contains(got, "unrelated") || len(got) > 2500 {
		t.Fatal(got)
	}
}

func TestReviewedGoalsOnly(t *testing.T) {
	l := &Learner{Dir: t.TempDir()}
	ctx := t.Context()
	if err := l.remember("goals.md", "Guess", ""); err == nil {
		t.Fatal("automatic goal")
	}
	if err := l.EditSubject(ctx, "goals", "", "Owner confirmed plan", false); err != nil {
		t.Fatal(err)
	}
	if err := l.remember("goals", "Guess", "Owner confirmed plan"); err == nil {
		t.Fatal("overrode explicit plan")
	}
	if err := l.EditSubject(ctx, "goals", "", "stale", false); err == nil {
		t.Fatal("overwrote existing note")
	}
	if m, err := l.Subject("goals"); err != nil || !strings.Contains(m.Text, "Owner confirmed plan") {
		t.Fatal(m, err)
	}
}
