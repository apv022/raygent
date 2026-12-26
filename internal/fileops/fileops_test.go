package fileops

import (
	"context"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
)

type box struct {
	t   *testing.T
	dir string
}

func (b box) put(name, text string) {
	b.t.Helper()
	p := filepath.Join(b.dir, name)
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
		b.t.Fatal(err)
	}
}
func (b box) get(name string) string {
	s, err := os.ReadFile(filepath.Join(b.dir, name))
	if err != nil {
		return "<" + err.Error() + ">"
	}
	return string(s)
}
func (b box) do(q Request) Result {
	b.t.Helper()
	q.Dir = b.dir
	return Do(context.Background(), q)
}
func (b box) ok(q Request, want string) {
	b.t.Helper()
	if r := b.do(q); r.Error || !strings.Contains(r.Text, want) {
		b.t.Fatalf("got %+v, want %q", r, want)
	}
}
func (b box) bad(q Request, want string) {
	b.t.Helper()
	if r := b.do(q); !r.Error || !strings.Contains(r.Text, want) {
		b.t.Fatalf("got %+v, want the error %q", r, want)
	}
}

func TestRead(t *testing.T) {
	b := box{t, t.TempDir()}
	var s strings.Builder
	for i := range 5000 {
		fmt.Fprintf(&s, "row %d\n", i+1)
	}
	b.put("a/long.txt", s.String())
	b.ok(Request{Op: "read", Path: "a/long.txt"}, "Continue with offset 1901]")
	b.ok(Request{Op: "read", Path: "a/long.txt", Offset: 4000, Limit: 2}, "4000: row 4000\n4001: row 4001\n[lines 4000 to 4001 of 5000. Continue with offset 4002]")
	b.ok(Request{Op: "read", Path: "a/long.txt", Offset: -1}, "5000: row 5000\n[lines 5000 to 5000 of 5000")
	b.bad(Request{Op: "read", Path: "a/long.txt", Offset: 6000}, "past the end")
	b.bad(Request{Op: "read", Path: "a/lnog.txt"}, "Did you mean a/long.txt?")
	b.bad(Request{Op: "read", Path: "x/y/z"}, "nearest folder that exists is .")
	b.put("wide", strings.Repeat("x", 9000)+"\nend\n")
	b.ok(Request{Op: "read", Path: "wide"}, "7000 bytes more]\n2: end")
	b.put("bin", "a\x00b")
	b.bad(Request{Op: "read", Path: "bin"}, "binary")
	b.put("empty", "")
	b.ok(Request{Op: "read", Path: "empty"}, "(empty file)")
	b.ok(Request{Op: "list", Path: "a"}, "long.txt  ")
	im := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for i := range 64 {
		im.Set(i%8, i/8, color.RGBA{255, 0, 0, 255})
	}
	f, _ := os.Create(filepath.Join(b.dir, "p.png"))
	_ = png.Encode(f, im)
	f.Close()
	b.ok(Request{Op: "read", Path: "p.png", Region: [4]int{0, 0, 4, 4}}, "8 x 8 pixels")
	b.ok(Request{Op: "read", Path: "p.png"}, "#ff0000ff")
}

func TestReplace(t *testing.T) {
	for _, c := range []struct{ name, src, old, new, want, err string }{
		{"exact", "a b c", "b", "X", "a X c", ""},
		{"twice", "x\ny\nx\n", "x", "z", "", "2 places (lines 1, 3)"},
		{"quotes", "say “hi” — ok\n", `"hi" - ok`, "bye", "say bye\n", ""},
		{"trailing", "a  \nb\nc\n", "a\nb\n", "A\nB\n", "A\nB\nc\n", ""},
		{"indent", "func f() {\n\t\tif x {\n\t\t\ty()\n\t\t}\n}\n", "if x {\n\ty()\n}", "if z {\n\tw()\n}", "func f() {\n\t\tif z {\n\t\t\tw()\n\t\t}\n}\n", ""},
		{"crlf", "a\r\nb\r\nc\r\n", "a\nb\n", "a\nB\nB2\n", "a\r\nB\r\nB2\r\nc\r\n", ""},
		{"numbers", "one\ntwo\nthree\n", "1: one\n2: two", "1: ONE\n2: two", "ONE\ntwo\nthree\n", ""},
		{"miss", "alpha beta\ngamma delta\nepsilon\n", "alpha beta\ngamma dolt", "x", "", "1: alpha beta"},
		{"done", "the quick brown fox jumps\n", "the slow fox", "the quick brown fox jumps", "", "already in the file"},
		{"uneven indent", "  a\n    b\n", "a\nb", "c\nd", "", "not found"},
	} {
		got, _, _, err := Replace(c.src, c.old, c.new, false)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: %q %v", c.name, got, err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: %q %v", c.name, got, err)
		}
	}
	if got, n, _, _ := Replace("x x x", "x", "yy", true); got != "yy yy yy" || n != 3 {
		t.Error(got, n)
	}
}

func TestEditAndWrite(t *testing.T) {
	b := box{t, t.TempDir()}
	b.put("f.go", "one\ntwo\nthree\n")
	_ = os.Chmod(filepath.Join(b.dir, "f.go"), 0o755)
	b.ok(Request{Op: "edit", Path: "f.go", Edits: []Edit{{Old: "one", New: "1"}, {Old: "three", New: "3"}}}, "-one\n+1\n two\n-three\n+3")
	if st, _ := os.Stat(filepath.Join(b.dir, "f.go")); st.Mode().Perm() != 0o755 {
		t.Fatal(st.Mode())
	}
	b.bad(Request{Op: "edit", Path: "f.go", Edits: []Edit{{Old: "1", New: "one"}, {Old: "nope", New: "3"}}}, "edit 2 of 2")
	if b.get("f.go") != "1\ntwo\n3\n" {
		t.Fatal("half an edit was written")
	}
	b.ok(Request{Op: "write", Path: "new/deep/x", Content: "hi\n"}, "created new/deep/x (1 lines")
	b.ok(Request{Op: "write", Path: "new/deep/x", Content: "ho\n"}, "-hi\n+ho")
	_ = os.Symlink("f.go", filepath.Join(b.dir, "ln"))
	b.ok(Request{Op: "write", Path: "ln", Content: "via link\n"}, "replaced")
	if b.get("f.go") != "via link\n" {
		t.Fatal("the link was replaced")
	}
	b.bad(Request{Op: "write", Path: "ln", Content: "x", NoFollow: true}, "link")
	// Many edits of one file at once all land.
	b.put("many", strings.Repeat("-\n", 1)+"")
	var s strings.Builder
	for i := range 40 {
		fmt.Fprintf(&s, "k%02d=0\n", i)
	}
	b.put("many", s.String())
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b.do(Request{Op: "edit", Path: "many", Edits: []Edit{{Old: fmt.Sprintf("k%02d=0", i), New: fmt.Sprintf("k%02d=1", i)}}})
		}()
	}
	wg.Wait()
	if strings.Contains(b.get("many"), "=0") {
		t.Fatal("an edit was lost")
	}
}

func TestPatch(t *testing.T) {
	b := box{t, t.TempDir()}
	src := "package a\n\nfunc one() {\n\tx := 1\n\treturn\n}\n\nfunc two() {\n\tx := 1\n\treturn\n}\n"
	b.put("a.go", src)
	b.put("gone.txt", "bye\n")
	b.put("old.txt", "keep\nchange\n")
	b.ok(Request{Op: "patch", Patch: `*** Begin Patch
*** Add File: dir/new.txt
+hello
+
+world
*** Delete File: gone.txt
*** Update File: old.txt
*** Move to: moved/new.txt
@@
 keep
-change
+changed
*** Update File: a.go
@@ func two() {
-	x := 1
+	x := 2
 	return
*** End Patch`}, "moved old.txt to moved/new.txt")
	if b.get("dir/new.txt") != "hello\n\nworld\n" || b.get("moved/new.txt") != "keep\nchanged\n" || !strings.HasPrefix(b.get("old.txt"), "<") || !strings.HasPrefix(b.get("gone.txt"), "<") {
		t.Fatal("files")
	}
	if want := strings.Replace(src, "func two() {\n\tx := 1", "func two() {\n\tx := 2", 1); b.get("a.go") != want {
		t.Fatal(b.get("a.go"))
	}
	// Nothing changes when any part fails, and the error names it.
	before := b.get("a.go")
	b.bad(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: a.go\n@@ func one() {\n-\tx := 1\n+\tx := 9\n*** Update File: moved/new.txt\n@@\n keep\n-chaged\n+x\n*** End Patch"}, "Part 2 of 2 of the patch failed: moved/new.txt: the change at patch line 7 did not match")
	if b.get("a.go") != before {
		t.Fatal("half applied")
	}
	b.bad(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: a.go\n@@\n-\treturn\n+\tpanic(1)\n*** End Patch"}, "match 2 places (lines 5, 10)")
	b.bad(Request{Op: "patch", Patch: "*** Begin Patch\n*** Add File: a.go\n+x\n*** End Patch"}, "already exists")
	b.bad(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: a.go\nbroken\n*** End Patch"}, "patch line 3")
	b.bad(Request{Op: "patch", Patch: "hello"}, "starts with the line *** Begin Patch")
	// A write that fails puts back what was written before it.
	b.put("ro/file", "x\n")
	b.put("z.txt", "plain\n")
	b.put("block", "file, not folder\n")
	b.bad(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: z.txt\n@@\n-plain\n+fancy\n*** Add File: block/in\n+x\n*** End Patch"}, "")
	if b.get("z.txt") != "plain\n" {
		t.Fatal("not put back")
	}
	// Endings, a missing last newline, and context written with other spaces stay as they were.
	b.put("crlf", "a\r\nb  \r\nc\r\nd")
	b.ok(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: crlf\n@@\n a\n b\n-c\n+C\n+C2\n*** End Patch"}, "updated crlf")
	if got := b.get("crlf"); got != "a\r\nb  \r\nC\r\nC2\r\nd" {
		t.Fatalf("%q", got)
	}
	b.ok(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: crlf\n@@\n-d\n+D\n*** End of File\n*** End Patch"}, "updated")
	if got := b.get("crlf"); !strings.HasSuffix(got, "C2\r\nD") {
		t.Fatalf("%q", got)
	}
	b.put("app", "x\n")
	b.ok(Request{Op: "patch", Patch: "*** Begin Patch\n*** Update File: app\n@@\n+last\n*** End Patch"}, "updated")
	if b.get("app") != "x\nlast\n" {
		t.Fatalf("%q", b.get("app"))
	}
}

func TestSearch(t *testing.T) {
	try := func(t *testing.T) {
		b := box{t, t.TempDir()}
		b.put("src/a.go", "package a\nfunc Needle() {}\n// end\n")
		b.put("src/deep/b.ts", "const needle = 1\n")
		b.put("skip/c.go", "Needle\n")
		b.put(".gitignore", "skip/\n")
		b.put("bin", "Needle\x00")
		_ = exec.Command("git", "-C", b.dir, "init", "-q").Run()
		b.ok(Request{Op: "search", Pattern: `Needle\(`}, "src/a.go:2:func Needle() {}")
		b.ok(Request{Op: "search", Pattern: "Needle(", Literal: true, Context: 1}, "src/a.go-1-package a\nsrc/a.go:2:")
		if r := b.do(Request{Op: "search", Pattern: "needle", IgnoreCase: true}); strings.Contains(r.Text, "skip") || !strings.Contains(r.Text, "b.ts:1:") || !strings.Contains(r.Text, "a.go:2:") {
			t.Fatal(r.Text)
		}
		if r := b.do(Request{Op: "search", Pattern: "needle", IgnoreCase: true, Glob: "*.ts"}); strings.Contains(r.Text, "a.go") || !strings.Contains(r.Text, "b.ts") {
			t.Fatal(r.Text)
		}
		b.ok(Request{Op: "search", Pattern: "Needle", All: true}, "skip/c.go")
		b.ok(Request{Op: "search", Files: true, Glob: "**/*.go"}, "src/a.go")
		b.ok(Request{Op: "search", Files: true, Pattern: "deep"}, "src/deep/b.ts")
		b.ok(Request{Op: "search", Pattern: "nothing here"}, "no matches")
		b.ok(Request{Op: "search", Pattern: "Needle", Path: "src/a.go"}, ":2:")
		b.ok(Request{Op: "search", Pattern: "e", Limit: 1}, "[stopped after 1 matches")
	}
	t.Run("with", try)
	t.Run("without", func(t *testing.T) {
		dir := t.TempDir() // a PATH with git and no rg
		if git, err := exec.LookPath("git"); err == nil {
			_ = os.Symlink(git, filepath.Join(dir, "git"))
		}
		t.Setenv("PATH", dir)
		try(t)
	})
}

// A file with a second name is written in place. When the disk takes only a part of the new text,
// the old text must still be there.
func TestAFailedWriteInPlaceKeepsTheOldText(t *testing.T) {
	// The limit holds for a whole process, so the test runs in one of its own.
	if os.Getenv("SMALL_FILES") == "" {
		c := exec.Command(os.Args[0], "-test.run=^TestAFailedWriteInPlaceKeepsTheOldText$")
		c.Env = append(os.Environ(), "SMALL_FILES=1")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	b := box{t, t.TempDir()}
	b.put("a.txt", "the old text\n")
	if err := os.Link(filepath.Join(b.dir, "a.txt"), filepath.Join(b.dir, "b.txt")); err != nil {
		t.Skip(err)
	}
	var old syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Skip(err)
	}
	small := old
	small.Cur = 64
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &small); err != nil {
		t.Skip(err)
	}
	r := write(Request{Path: filepath.Join(b.dir, "a.txt"), Dir: b.dir, Content: strings.Repeat("new text\n", 50)})
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &old); err != nil {
		t.Fatal(err)
	}
	if !r.Error {
		t.Fatalf("the write did not fail: %s", r.Text)
	}
	if got := b.get("b.txt"); got != "the old text\n" {
		t.Fatalf("the old text is gone: %q", got)
	}
}
