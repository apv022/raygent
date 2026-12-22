package learn

import (
	"os"
	"testing"
)

func TestRankThenLimit(t *testing.T) {
	l := &Learner{Dir: t.TempDir()}
	for _, name := range []string{"aaa", "bibtex-tidy"} {
		if _, err := l.SaveDraft(draft(name)); err != nil {
			t.Fatal(err)
		}
	}
	if hits := l.Find("BibTeX_Tidy", 1); len(hits) != 1 || hits[0].Name != "bibtex-tidy" {
		t.Fatal(hits)
	}
	if hits := l.Find("book", 10); len(hits) != 0 {
		t.Fatal("matched fixture", hits)
	}
}
func TestLinkedSkillDir(t *testing.T) {
	drive := t.TempDir()
	l := &Learner{Dir: drive + "/Raygent"}
	if err := os.Mkdir(l.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(drive, l.Dir+"/skills"); err != nil {
		t.Skip(err)
	}
	if _, err := l.SaveDraft(draft("escape")); err == nil {
		t.Fatal("followed link")
	}
	if _, err := os.Stat(drive + "/escape.md"); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}
