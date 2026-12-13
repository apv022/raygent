package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=T", "-c", "user.email=t@example.com",
		"-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// repo makes a repository with a few committed files.
func repo(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	dir := t.TempDir()
	run(t, dir, "init", "-q", "-b", "main")
	write(t, dir, "a.txt", "one\ntwo\nthree\n")
	write(t, dir, "b.txt", "bee\n")
	write(t, dir, "sub/c.go", "package c\n")
	write(t, dir, "old.txt", "rename me\n")
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-q", "-m", "first")
	return dir
}

func byPath(st Status) map[string]File {
	m := map[string]File{}
	for _, f := range st.Files {
		m[f.Path] = f
	}
	return m
}

func TestReadReportsBranchAndChanges(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	st, err := Read(ctx, filepath.Join(dir, "sub")) // a subfolder still finds the repository
	if err != nil {
		t.Fatal(err)
	}
	if st.Branch != "main" || st.Head == "" || len(st.Files) != 0 || st.Note != "" {
		t.Fatalf("clean repo: %+v", st)
	}
	write(t, dir, "a.txt", "one\n2\nthree\n")
	write(t, dir, "new dir/n.txt", "new\n")
	os.Remove(filepath.Join(dir, "b.txt"))
	run(t, dir, "mv", "old.txt", "renamed.txt")
	st, err = Read(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	m := byPath(st)
	if m["a.txt"].Status != "modified" || m["b.txt"].Status != "deleted" ||
		m["new dir/n.txt"].Status != "untracked" || m["renamed.txt"].Status != "renamed" ||
		m["renamed.txt"].From != "old.txt" || !m["renamed.txt"].Staged {
		t.Fatalf("files: %+v", st.Files)
	}

	notRepo := t.TempDir()
	st, err = Read(ctx, notRepo)
	if err != nil || st.Repo != "" || !strings.Contains(st.Note, "isn't a git repository") {
		t.Fatalf("not a repo: %+v %v", st, err)
	}
	st, _ = Read(ctx, filepath.Join(notRepo, "missing"))
	if !strings.Contains(st.Note, "doesn't exist") {
		t.Fatalf("missing folder: %+v", st)
	}
}

func TestBaselineSeparatesTaskChangesFromEarlierOnes(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	// Already changed before the task: a.txt (left alone), b.txt (changed again), scratch.txt
	// (untracked, cleaned up during the task).
	write(t, dir, "a.txt", "mine\n")
	write(t, dir, "b.txt", "mine too\n")
	write(t, dir, "scratch.txt", "x\n")
	b, err := Snapshot(ctx, dir)
	if err != nil || len(b.Changed) != 3 || b.Branch != "main" {
		t.Fatalf("snapshot: %+v %v", b, err)
	}
	p := filepath.Join(t.TempDir(), "s", "workspace.json")
	if err := b.Save(p); err != nil {
		t.Fatal(err)
	}
	if b, err = Load(p); err != nil {
		t.Fatal(err)
	}

	// The task.
	write(t, dir, "b.txt", "task changed it\n")
	write(t, dir, "sub/c.go", "package c\n\nfunc C() {}\n")
	write(t, dir, "added.go", "package main\n")
	os.Remove(filepath.Join(dir, "scratch.txt"))

	st, err := Read(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	b.Compare(&st)
	m := byPath(st)
	want := map[string]string{"a.txt": OriginBefore, "b.txt": OriginBoth, "sub/c.go": OriginTask, "added.go": OriginTask}
	for path, o := range want {
		if m[path].Origin != o {
			t.Errorf("%s: origin %q, want %q", path, m[path].Origin, o)
		}
	}
	if st.Since == nil || st.Since.HeadMoved || len(st.Since.Cleaned) != 1 || st.Since.Cleaned[0] != "scratch.txt" {
		t.Fatalf("since: %+v", st.Since)
	}

	run(t, dir, "add", "sub/c.go")
	run(t, dir, "commit", "-q", "-m", "task commit")
	st, _ = Read(ctx, dir)
	b.Compare(&st)
	if !st.Since.HeadMoved {
		t.Fatal("a commit during the task must show as a moved HEAD")
	}
}

func TestDiffShowsOnlyChangedFiles(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	write(t, dir, "a.txt", "one\nTWO\nthree\nfour\n")
	write(t, dir, "fresh.txt", "line 1\nline 2\n")
	write(t, dir, "blob.bin", "\x00\x01\x02binary")
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("bee\x00\x00"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Read(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	d, err := Diff(ctx, st, "a.txt")
	if err != nil {
		t.Fatal(err)
	}
	if d.Added != 2 || d.Removed != 1 || !strings.Contains(d.Text, "@@") || !strings.Contains(d.Text, "+TWO") {
		t.Fatalf("modified diff: %+v", d)
	}
	d, err = Diff(ctx, st, "fresh.txt")
	if err != nil || d.Added != 2 || !strings.Contains(d.Text, "+line 2") || d.Status != "untracked" {
		t.Fatalf("untracked diff: %+v %v", d, err)
	}
	if d, _ = Diff(ctx, st, "blob.bin"); !d.Binary || d.Text != "" {
		t.Fatalf("untracked binary: %+v", d)
	}
	if d, _ = Diff(ctx, st, "b.txt"); !d.Binary {
		t.Fatalf("tracked binary: %+v", d)
	}
	for _, p := range []string{"sub/c.go", "../outside.txt", "/etc/passwd", ""} {
		if _, err := Diff(ctx, st, p); !errors.Is(err, ErrNotChanged) {
			t.Errorf("%q: %v, want ErrNotChanged", p, err)
		}
	}
}

func TestDiffIsCut(t *testing.T) {
	dir := repo(t)
	ctx := context.Background()
	big := strings.Repeat("a fairly long line of text for the diff\n", MaxDiffBytes/20)
	write(t, dir, "a.txt", big)
	write(t, dir, "huge.txt", big)
	st, _ := Read(ctx, dir)
	for _, p := range []string{"a.txt", "huge.txt"} {
		d, err := Diff(ctx, st, p)
		if err != nil || !d.Truncated || len(d.Text) > MaxDiffBytes+200 {
			t.Fatalf("%s: truncated=%v len=%d err=%v", p, d.Truncated, len(d.Text), err)
		}
	}
}

func TestRepositoryConfigCannotRunCommands(t *testing.T) {
	dir := repo(t)
	marker := filepath.Join(t.TempDir(), "ran")
	hook := "touch " + marker
	run(t, dir, "config", "core.fsmonitor", hook)
	run(t, dir, "config", "diff.external", hook)
	write(t, dir, "a.txt", "changed\n")
	ctx := context.Background()
	st, err := Read(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Diff(ctx, st, "a.txt"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("reading the workspace ran a command from the repository's config")
	}
}

// The diffs joined as the UI's "copy as patch" does apply with git apply to a clean checkout.
func TestDiffsJoinIntoAPatchThatApplies(t *testing.T) {
	dir := repo(t)
	clean := t.TempDir()
	run(t, clean, "clone", "-q", dir, ".")
	write(t, dir, "a.txt", "one\n2\nthree\nfour\n")
	if err := os.Remove(filepath.Join(dir, "b.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "sub/new.go", "package c\n\nfunc New() {}\n")
	run(t, dir, "mv", "old.txt", "renamed.txt")
	ctx := context.Background()
	st, err := Read(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	var patch strings.Builder
	for _, f := range st.Files {
		d, err := Diff(ctx, st, f.Path)
		if err != nil || d.Binary || d.Truncated {
			t.Fatalf("%s: %+v %v", f.Path, d, err)
		}
		patch.WriteString(d.Text)
		if !strings.HasSuffix(d.Text, "\n") {
			patch.WriteString("\n")
		}
	}
	p := filepath.Join(t.TempDir(), "x.patch")
	if err := os.WriteFile(p, []byte(patch.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	run(t, clean, "apply", p)
	for name, want := range map[string]string{"a.txt": "one\n2\nthree\nfour\n", "sub/new.go": "package c\n\nfunc New() {}\n", "renamed.txt": "rename me\n"} {
		b, err := os.ReadFile(filepath.Join(clean, name))
		if err != nil || string(b) != want {
			t.Errorf("%s after apply: %q %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(clean, "b.txt")); err == nil {
		t.Error("b.txt was not deleted by the patch")
	}
}
