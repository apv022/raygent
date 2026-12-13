package artifact

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRevisionsAreImmutableAndPersist(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := s.Create(New{Session: "desk-1", Turn: 3, Owner: "desk", Title: "  Wave\nsim ", Kind: HTML, Content: []byte("<p>v1</p>")})
	if err != nil {
		t.Fatal(err)
	}
	if m.Rev != 1 || m.Title != "Wave sim" || m.Turn != 3 || len(m.Revs) != 1 {
		t.Fatalf("created: %+v", m)
	}
	if m, err = s.Save(m.ID, []byte("<p>v2</p>"), 0, ""); err != nil || m.Rev != 2 || m.Revs[1].Parent != 1 {
		t.Fatalf("save: %+v %v", m, err)
	}
	if m, err = s.Restore(m.ID, 1); err != nil || m.Rev != 3 || m.Revs[2].Note != "restored from 1" {
		t.Fatalf("restore: %+v %v", m, err)
	}
	// A fresh store on the same directory sees everything (persisted across reload).
	s2, _ := Open(dir)
	for rev, want := range map[int]string{1: "v1", 2: "v2", 3: "v1", 0: "v1"} {
		_, b, err := s2.Content(m.ID, rev)
		if err != nil || !strings.Contains(string(b), want) {
			t.Fatalf("rev %d: %q %v", rev, b, err)
		}
	}
	if list, _ := s2.List("desk-1"); len(list) != 1 {
		t.Fatalf("list: %+v", list)
	}
	// A copy is a new artifact with its own history, from the chosen revision.
	cp, err := s2.Duplicate(m.ID, 2)
	if err != nil || cp.ID == m.ID || cp.Title != "Copy of Wave sim" || cp.Rev != 1 || cp.Session != "desk-1" || cp.Kind != HTML {
		t.Fatalf("duplicate: %+v %v", cp, err)
	}
	if _, b, _ := s2.Content(cp.ID, 1); string(b) != "<p>v2</p>" {
		t.Fatalf("copy holds %q", b)
	}
	if orig, _ := s2.Get(m.ID); orig.Rev != 3 {
		t.Fatalf("original changed: %+v", orig)
	}
	if _, err := s2.Duplicate("a-0000000000000000", 0); err == nil {
		t.Fatal("duplicated a missing artifact")
	}
	if list, _ := s2.List("other"); len(list) != 0 {
		t.Fatalf("other session sees %d", len(list))
	}
	// No temporary files are left behind.
	ents, _ := os.ReadDir(filepath.Join(dir, m.ID))
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".tmp") {
			t.Fatalf("left %s", e.Name())
		}
	}
	if err := s2.DeleteSession("desk-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s2.Get(m.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestLimitsAndBadInput(t *testing.T) {
	s, _ := Open(t.TempDir())
	if _, err := s.Create(New{Session: "s", Kind: "exe", Content: []byte("x")}); !errors.Is(err, ErrBadKind) {
		t.Fatalf("kind: %v", err)
	}
	if _, err := s.Create(New{Session: "s", Kind: Markdown, Content: make([]byte, MaxBytes+1)}); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("size: %v", err)
	}
	if _, err := s.Create(New{Session: "s", Kind: Markdown, Content: []byte{0xff, 0xfe}}); err == nil {
		t.Fatal("binary accepted")
	}
	for _, id := range []string{"../etc", "a-../../x", "", "a-ZZZZ"} {
		if _, err := s.Get(id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("id %q: %v", id, err)
		}
	}
	m, _ := s.Create(New{Session: "s", Kind: Markdown, Content: []byte("# hi")})
	if _, _, err := s.Content(m.ID, 9); err == nil {
		t.Fatal("missing revision read")
	}
	if _, err := s.Restore(m.ID, 0); err == nil {
		t.Fatal("restored revision 0")
	}
}
