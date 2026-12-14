package drive

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/apv022/sol/sdk/go/sol"
)

// fakeFiles is the Files app's contract (files.list/stat/mkdir/write) over a map.
type fakeFiles struct {
	mu       sync.Mutex
	files    map[string]string
	dirs     map[string]bool
	exclusiv bool // supports "exclusive"
	err      error
	// raceOnce creates this path just before the next write, as another device would.
	raceOnce string
	short    bool // writes truncate (to test confirmation)
	calls    []string
}

func newFake() *fakeFiles {
	return &fakeFiles{files: map[string]string{}, dirs: map[string]bool{}, exclusiv: true}
}

func (f *fakeFiles) Catalog(context.Context) ([]sol.ActionSpec, error) {
	props := map[string]*sol.Schema{"path": {Type: "string"}, "text": {Type: "string"}}
	if f.exclusiv {
		props["exclusive"] = &sol.Schema{Type: "boolean"}
	}
	return []sol.ActionSpec{{Name: "files.write", Input: &sol.Schema{Type: "object", Properties: props}}}, nil
}

func (f *fakeFiles) Call(_ context.Context, action string, args json.RawMessage, _ string, _ time.Duration) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, action)
	if f.err != nil {
		return nil, f.err
	}
	var in struct {
		Path      string `json:"path"`
		Text      string `json:"text"`
		Exclusive bool   `json:"exclusive"`
	}
	_ = json.Unmarshal(args, &in)
	out := func(v any) (json.RawMessage, error) { b, _ := json.Marshal(v); return b, nil }
	switch action {
	case "files.list":
		var names []string
		for d := range f.dirs {
			if !strings.Contains(d, "/") {
				names = append(names, d)
			}
		}
		sort.Strings(names)
		list := []map[string]any{}
		for _, n := range names {
			list = append(list, map[string]any{"name": n, "type": "dir"})
		}
		return out(map[string]any{"path": "", "here": map[string]any{"type": "dir"}, "entries": list})
	case "files.stat":
		if c, ok := f.files[in.Path]; ok {
			return out(map[string]any{"type": "file", "size": len(c), "blob": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(c))), "path": in.Path})
		}
		if f.dirs[in.Path] {
			return out(map[string]any{"type": "dir", "path": in.Path})
		}
		return nil, sol.Errorf("not_found", "no such file or folder")
	case "files.mkdir":
		f.dirs[in.Path] = true
		return out(map[string]any{"ok": true})
	case "files.write":
		if f.raceOnce != "" {
			f.files[f.raceOnce] = "someone else's"
			f.raceOnce = ""
		}
		if _, ok := f.files[in.Path]; ok && f.exclusiv && in.Exclusive {
			return nil, sol.Errorf("conflict", "already exists")
		}
		text := in.Text
		if f.short {
			text = text[:len(text)/2]
		}
		f.files[in.Path] = text
		return out(map[string]any{"path": in.Path, "blob": fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(text))), "size": len(text), "url": "#/" + strings.ToLower(in.Path)})
	}
	return nil, sol.Errorf("not_found", "unknown action")
}

func TestReusesExistingFolderCaseInsensitivelyAndNeverRenames(t *testing.T) {
	f := newFake()
	f.dirs["Documents"] = true
	got, err := Save(context.Background(), f, Request{Title: "P vs NP guide", Ext: "html", Text: "<h1>x</h1>", Purpose: Document})
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "Documents/P vs NP guide.html" || got.Link != "#/documents/p vs np guide.html" || got.Size != 10 || got.CreatedFolder {
		t.Fatalf("saved: %+v", got)
	}
	if f.dirs["documents"] || len(f.dirs) != 1 {
		t.Fatalf("a duplicate or renamed folder: %v", f.dirs)
	}
}

func TestCreatesLowercaseFoldersByPurpose(t *testing.T) {
	f := newFake()
	d, err := Save(context.Background(), f, Request{Title: "Report", Ext: "md", Text: "a", Purpose: Document})
	if err != nil || d.Path != "documents/Report.md" || !d.CreatedFolder {
		t.Fatalf("%+v %v", d, err)
	}
	w, err := Save(context.Background(), f, Request{Title: "Wave", Ext: "html", Text: "b", Purpose: Download})
	if err != nil || w.Path != "downloads/Wave.html" {
		t.Fatalf("%+v %v", w, err)
	}
}

func TestUserChosenFolderIsRespected(t *testing.T) {
	f := newFake()
	f.dirs["documents"] = true
	got, err := Save(context.Background(), f, Request{Title: "Plan", Ext: "md", Text: "x", Folder: "Projects/Trip", Purpose: Document})
	if err != nil || got.Path != "Projects/Trip/Plan.md" {
		t.Fatalf("%+v %v", got, err)
	}
	if !f.dirs["Projects/Trip"] {
		t.Fatal("the chosen folder was not made")
	}
}

func TestCollisionNeverOverwrites(t *testing.T) {
	f := newFake()
	f.dirs["documents"] = true
	f.files["documents/Report.md"] = "the user's own edit"
	f.files["documents/Report (2).md"] = "another"
	got, err := Save(context.Background(), f, Request{Title: "Report", Ext: "md", Text: "new", Purpose: Document})
	if err != nil || got.Path != "documents/Report (3).md" {
		t.Fatalf("%+v %v", got, err)
	}
	if f.files["documents/Report.md"] != "the user's own edit" || f.files["documents/Report (2).md"] != "another" {
		t.Fatal("an existing file was overwritten")
	}
}

// A file that appears between the check and the write: with "exclusive" the write is refused and
// the next name is used. Without it an older Files cannot safely create the document.
func TestRaceUsesExclusiveWhenSupported(t *testing.T) {
	f := newFake()
	f.dirs["documents"] = true
	f.raceOnce = "documents/Race.md"
	got, err := Save(context.Background(), f, Request{Title: "Race", Ext: "md", Text: "mine", Purpose: Document})
	if err != nil || got.Path != "documents/Race (2).md" || f.files["documents/Race.md"] != "someone else's" {
		t.Fatalf("%+v %v %v", got, err, f.files)
	}
	old := newFake()
	old.exclusiv = false
	old.dirs["documents"] = true
	if exclusiveSupported(context.Background(), old) {
		t.Fatal("exclusive detected on a Files without it")
	}
	if !exclusiveSupported(context.Background(), newFake()) {
		t.Fatal("exclusive not detected")
	}
	got, err = Save(context.Background(), old, Request{Title: "Plain", Ext: "md", Text: "x", Purpose: Document})
	if err == nil || got.Path != "" || len(old.files) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestOfflineAndDeniedAndUnconfirmed(t *testing.T) {
	f := newFake()
	f.err = sol.Errorf("unavailable", "device is offline")
	_, err := Save(context.Background(), f, Request{Title: "A", Ext: "md", Text: "x"})
	var de *Error
	if !asErr(err, &de) || !de.Retry || !strings.Contains(de.Msg, "nothing was saved") || len(f.files) != 0 {
		t.Fatalf("offline: %v", err)
	}
	f.err = sol.Errorf("forbidden", "Raygent may not write files")
	_, err = Save(context.Background(), f, Request{Title: "A", Ext: "md", Text: "x"})
	if !asErr(err, &de) || de.Retry {
		t.Fatalf("denied: %v", err)
	}
	f.err = nil
	f.short = true
	f.dirs["documents"] = true
	_, err = Save(context.Background(), f, Request{Title: "Cut", Ext: "md", Text: "abcdef", Purpose: Document})
	if err == nil || !strings.Contains(err.Error(), "not confirmed") {
		t.Fatalf("truncated write was accepted: %v", err)
	}
}

func asErr(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}

func TestFileNamesAreSafe(t *testing.T) {
	for in, want := range map[string]string{
		"P vs. NP: a guide": "P vs. NP a guide.md",
		"../../etc/passwd":  "etc passwd.md",
		"   ":               "artifact.md",
		".hidden":           "hidden.md",
		"a/b\\c":            "a b c.md",
	} {
		if got := FileName(in, "md"); got != want {
			t.Errorf("FileName(%q) = %q, want %q", in, got, want)
		}
	}
	if len(FileName(strings.Repeat("x", 500), ".html")) > 90 {
		t.Error("name not bounded")
	}
}
