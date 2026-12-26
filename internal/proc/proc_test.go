package proc

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type bench struct {
	t   *testing.T
	m   *Manager
	box Box
	dir string

	mu    sync.Mutex
	exits []Info
}

func hostBench(t *testing.T) *bench {
	t.Helper()
	if !Supported() {
		t.Skip("needs Linux")
	}
	dir := t.TempDir()
	b := &bench{t: t, dir: dir, box: &HostBox{Dir: filepath.Join(dir, "keeper"), Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir}}}
	b.manager()
	t.Cleanup(func() { b.m.KillSession(context.Background(), "s"); b.m.Close() })
	return b
}

func (b *bench) manager() {
	b.t.Helper()
	m, err := New(Options{Dir: filepath.Join(b.dir, "logs"), OnExit: func(i Info) { b.mu.Lock(); b.exits = append(b.exits, i); b.mu.Unlock() }})
	if err != nil {
		b.t.Fatal(err)
	}
	b.m = m
}

func (b *bench) start(s Spec) *Process {
	b.t.Helper()
	s.Session = "s"
	if s.Dir == "" {
		s.Dir = b.dir
	}
	p, err := b.m.Start(context.Background(), b.box, s)
	if err != nil {
		b.t.Fatal(err)
	}
	return p
}

func ended(i Info, _ int64) bool { return i.Done() }

func (b *bench) run(s Spec) (string, Info) {
	b.t.Helper()
	p := b.start(s)
	if !p.Watch(context.Background(), 60*time.Second, ended) {
		b.t.Fatalf("still running: %q", s.Command)
	}
	raw, _ := p.Out().Range(0, p.Out().Size())
	return string(raw), p.Report()
}

func code(i Info) int {
	if i.ExitCode == nil {
		return -99
	}
	return *i.ExitCode
}

func TestCommands(t *testing.T) {
	b := hostBench(t)
	for _, c := range []struct {
		name, cmd, out string
		code           int
	}{
		{"plain", "echo hi", "hi\n", 0},
		{"exit", "echo a; exit 7", "a\n", 7},
		{"order", "echo a; echo b >&2; echo c; echo d >&2", "a\nb\nc\nd\n", 0},
		{"pipe", "printf '3\\n1\\n2\\n' | sort | head -2", "1\n2\n", 0},
		{"pipefail", "set -o pipefail; false | cat", "", 1},
		{"heredoc", "cat <<'EOF' | tr a-z A-Z\none $HOME\n'two'\nEOF\necho end", "ONE $HOME\n'TWO'\nend\n", 0},
		{"fail inside", "set -e\necho one\nfalse\necho two", "one\n", 1},
		{"no newline", "printf abc", "abc", 0},
		{"signal", "kill -TERM $$", "", 143},
		{"child signal", "exec 2>/dev/null; sh -c 'kill -9 $$'; echo $?", "137\n", 0},
		{"unicode", "printf 'h\\303'; sleep 0.05; printf '\\251llo \\360\\237'; sleep 0.05; printf '\\230\\200\\n'", "héllo 😀\n", 0},
		{"stdin closed", "cat; echo done", "done\n", 0},
		{"missing", "nosuchcommand123", "", 127},
		{"args", `echo "$#" "$0"`, "0 bash\n", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			out, i := b.run(Spec{Command: c.cmd})
			if c.name != "missing" && out != c.out || code(i) != c.code {
				t.Fatalf("got %q, %d, want %q, %d", out, code(i), c.out, c.code)
			}
		})
	}
	if out, i := b.run(Spec{Command: "tr a-z A-Z", Stdin: []byte("given\n")}); out != "GIVEN\n" || code(i) != 0 {
		t.Fatalf("stdin: %q %+v", out, i)
	}
	if _, err := b.m.Start(context.Background(), b.box, Spec{Session: "s", Command: "pwd", Dir: "/no/such"}); err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("missing folder: %v", err)
	}
}

func TestSplitStderr(t *testing.T) {
	b := hostBench(t)
	p := b.start(Spec{Command: "echo out; sleep 0.05; echo err >&2", SplitStderr: true})
	p.Watch(context.Background(), 5*time.Second, ended)
	all, _ := p.Out().Range(0, 1<<20)
	errs, _ := p.Err().Range(0, 1<<20)
	if string(all) != "out\nerr\n" || string(errs) != "err\n" {
		t.Fatalf("all %q err %q", all, errs)
	}
}

func TestStateCarriesOver(t *testing.T) {
	b := hostBench(t)
	p := b.start(Spec{Command: "mkdir -p sub; cd sub; export A=$'x\\ny'; unset HOME; exit 3"})
	p.Watch(context.Background(), 5*time.Second, ended)
	s := p.After()
	if s.Dir != filepath.Join(b.dir, "sub") || s.Env["A"] != "x\ny" || len(s.Env) != 1 || fmt.Sprint(s.Unset) != "[HOME]" {
		t.Fatalf("%+v", s)
	}
	out, _ := b.run(Spec{Command: `pwd; echo "$A"; echo "${HOME-none}"`, Dir: s.Dir, Env: s.Env, Unset: s.Unset})
	if out != s.Dir+"\nx\ny\nnone\n" {
		t.Fatalf("%q", out)
	}
}

func TestBigOutputIsWhole(t *testing.T) {
	b := hostBench(t)
	const lines = 1_500_000 // about 100 MB
	start := time.Now()
	p := b.start(Spec{Command: fmt.Sprintf("seq -f 'line %%.0f of a long build, with some padding text to fill it up to size' 1 %d; echo THE END >&2; exit 2", lines)})
	if !p.Watch(context.Background(), 2*time.Minute, ended) {
		t.Fatal("still running")
	}
	t.Logf("%s in %s", Size(p.Out().Size()), time.Since(start))
	if n := p.Out().Lines(); n != lines+1 || code(p.Info()) != 2 {
		t.Fatalf("lines %d, %+v", n, p.Info())
	}
	ex := Excerpt(p.Out(), "p-1", 0, p.Out().Size(), 0, 0)
	if !strings.HasPrefix(ex, "line 1 of") || !strings.HasSuffix(ex, "THE END") || len(ex) > 50<<10 || !strings.Contains(ex, "are not shown") {
		t.Fatalf("excerpt %d: %q ... %q", len(ex), ex[:80], ex[len(ex)-80:])
	}
	if got := LogLines(p.Out(), 700_000, 2); !strings.HasPrefix(got, "700000: line 700000 of") || !strings.Contains(got, "700001: line 700001 of") {
		t.Fatal(got)
	}
	if got, _ := Grep(p.Out(), "THE END|line 1234567 of", 0, 0); !strings.Contains(got, "1234567: line 1234567") || !strings.Contains(got, "1500001: THE END") {
		t.Fatal(got)
	}
}

func TestBackgroundChildDoesNotHang(t *testing.T) {
	b := hostBench(t)
	start := time.Now()
	p := b.start(Spec{Command: "(while true; do echo tick; sleep 0.1; done) & echo started"})
	p.Watch(context.Background(), 10*time.Second, ended)
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("took %s", took)
	}
	i := p.Info()
	if code(i) != 0 || i.Children == 0 {
		t.Fatalf("%+v", i)
	}
	size := p.Out().Size()
	if !p.Watch(context.Background(), 5*time.Second, func(_ Info, n int64) bool { return n > size+10 }) {
		t.Fatal("the child's output is not collected")
	}
	if err := p.Stop(context.Background(), 0, "test"); err != nil {
		t.Fatal(err)
	}
	if !p.Watch(context.Background(), 5*time.Second, func(i Info, _ int64) bool { return i.Children == 0 }) {
		t.Fatal("the child is still there")
	}
}

func alive(t *testing.T, mark string) int {
	n := 0
	ds, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, d := range ds {
		if c, err := os.ReadFile(d); err == nil && bytes.Contains(c, []byte(mark)) && !bytes.Contains(c, []byte(helperArg)) {
			n++
		}
	}
	return n
}

func TestStopTakesTheWholeTree(t *testing.T) {
	b := hostBench(t)
	// One child ignores TERM, one leaves the session.
	p := b.start(Spec{Command: "sh -c 'trap \"\" TERM; sleep 7331 & while :; do sleep 7332; done' & setsid sleep 7333 & sleep 7334"})
	for i := 0; alive(t, "733") < 4; i++ {
		if i > 100 {
			t.Fatal("did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := p.Stop(context.Background(), 300*time.Millisecond, "stopped by a test"); err != nil {
		t.Fatal(err)
	}
	if n := alive(t, "733"); n != 0 {
		t.Fatalf("%d left", n)
	}
	p.Watch(context.Background(), 5*time.Second, ended)
	if i := p.Info(); i.State != Killed || i.Reason != "stopped by a test" {
		t.Fatalf("%+v", i)
	}
}

func TestInterruptAndTimeLimit(t *testing.T) {
	b := hostBench(t)
	p := b.start(Spec{Command: "trap 'echo caught; exit 5' INT; echo ready; while :; do sleep 0.05; done"})
	p.Watch(context.Background(), 5*time.Second, func(_ Info, n int64) bool { return n > 5 })
	if err := p.Interrupt(context.Background()); err != nil {
		t.Fatal(err)
	}
	p.Watch(context.Background(), 5*time.Second, ended)
	if i := p.Info(); code(i) != 5 {
		t.Fatalf("%+v", i)
	}
	p = b.start(Spec{Command: "sleep 60", Timeout: 200 * time.Millisecond})
	p.Watch(context.Background(), 5*time.Second, ended)
	if i := p.Info(); i.State != Killed || !strings.Contains(i.Reason, "time limit") {
		t.Fatalf("%+v", i)
	}
}

func TestTerminal(t *testing.T) {
	b := hostBench(t)
	ctx := context.Background()
	p := b.start(Spec{Command: `tty >/dev/null && echo terminal; stty size; read -p "name? " n; echo "hello $n"`, PTY: true, Cols: 100, Rows: 30})
	see := func(want string) {
		t.Helper()
		if !p.Watch(ctx, 10*time.Second, func(Info, int64) bool {
			raw, _ := p.Out().Range(0, 1<<20)
			return strings.Contains(string(raw), want)
		}) {
			raw, _ := p.Out().Range(0, 1<<20)
			t.Fatalf("no %q in %q", want, raw)
		}
	}
	see("name? ")
	see("terminal")
	see("30 100")
	k, _ := Keys([]string{"enter"})
	if err := p.Write(ctx, append([]byte("Zoë"), k...)); err != nil {
		t.Fatal(err)
	}
	see("hello Zoë")
	p.Watch(ctx, 5*time.Second, ended)
	if i := p.Info(); code(i) != 0 {
		t.Fatalf("%+v", i)
	}
	p = b.start(Spec{Command: "sleep 100; echo after", PTY: true})
	time.Sleep(200 * time.Millisecond)
	k, _ = Keys([]string{"ctrl-c"})
	_ = p.Write(ctx, k)
	p.Watch(ctx, 5*time.Second, ended)
	if i := p.Info(); !i.Done() {
		t.Fatalf("ctrl-c did nothing: %+v", i)
	}
}

func TestRestartFindsProcesses(t *testing.T) {
	b := hostBench(t)
	p := b.start(Spec{Command: "echo one; sleep 1.2; echo two; exit 4"})
	p.Detach()
	q := b.start(Spec{Command: "echo x; sleep 0.3; echo y"})
	q.Detach()
	p.Watch(context.Background(), 5*time.Second, func(_ Info, n int64) bool { return n >= 4 })
	q.Watch(context.Background(), 5*time.Second, func(_ Info, n int64) bool { return n >= 2 })
	b.m.Close()
	time.Sleep(600 * time.Millisecond) // q ends while nobody is connected
	b.manager()
	b.m.Reattach(func(Info) Box { return b.box })
	p2, err := b.m.Get("s", p.Info().ID)
	if err != nil {
		t.Fatal(err)
	}
	if !p2.Watch(context.Background(), 10*time.Second, ended) {
		t.Fatal("not followed")
	}
	raw, _ := p2.Out().Range(0, 1<<20)
	if string(raw) != "one\ntwo\n" || code(p2.Info()) != 4 {
		t.Fatalf("%q %+v", raw, p2.Info())
	}
	q2, _ := b.m.Get("s", q.Info().ID)
	raw, _ = q2.Out().Range(0, 1<<20)
	if string(raw) != "x\ny\n" || code(q2.Info()) != 0 {
		t.Fatalf("%q %+v", raw, q2.Info())
	}
	for range 200 {
		b.mu.Lock()
		n := len(b.exits)
		b.mu.Unlock()
		if n == 2 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("exits: %+v", b.exits)
}

func TestReadOnly(t *testing.T) {
	b := hostBench(t)
	if landlockABI() < 1 {
		t.Skip("no Landlock")
	}
	_ = os.WriteFile(filepath.Join(b.dir, "f"), []byte("data\n"), 0o644)
	out, i := b.run(Spec{Command: "cat f 2>/dev/null; echo no >g; echo no >>f; rm f; mkdir d; cat f", ReadOnly: true})
	if !strings.HasPrefix(out, "data\n") || !strings.HasSuffix(out, "data\n") || code(i) != 0 {
		t.Fatalf("%q", out)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "g")); err == nil {
		t.Fatal("it wrote")
	}
}

func TestMask(t *testing.T) {
	b := hostBench(t)
	b.m.o.Mask = func(p []byte) (r [][2]int) {
		if i := bytes.Index(p, []byte("SECRETVALUE")); i >= 0 {
			r = append(r, [2]int{i, i + 11})
		}
		return r
	}
	out, _ := b.run(Spec{Command: "printf 'a SECRET'; sleep 0.1; echo 'VALUE b'"})
	if out != "a *********** b\n" {
		t.Fatalf("%q", out)
	}
}

func TestLogCap(t *testing.T) {
	l, err := openLog(filepath.Join(t.TempDir(), "out"), 100, 50, 2)
	if err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		fmt.Fprintf(l, "line %03d\n", i+1) // 9 bytes
	}
	if l.Size() != 900 || l.Lines() != 100 {
		t.Fatal(l.Size(), l.Lines())
	}
	check := func(l *Log) {
		t.Helper()
		if s := LogLines(l, -2, 2); !strings.HasPrefix(s, "99: line 099\n100: line 100\n") {
			t.Fatal(s)
		}
		if s := LogLines(l, 3, 1); !strings.HasPrefix(s, "3: line 003\n") {
			t.Fatal(s)
		}
		if s := LogLines(l, 50, 1); !strings.Contains(s, "were dropped") {
			t.Fatal(s)
		}
		b, cut := l.Range(0, 900)
		if int64(len(b))+cut != 900 || cut == 0 {
			t.Fatal(len(b), cut)
		}
	}
	check(l)
	l.Close()
	l2, _ := openLog(l.base, 100, 50, 2)
	if l2.Size() != 900 || l2.Lines() != 100 {
		t.Fatal(l2.Size(), l2.Lines())
	}
	check(l2)
	fmt.Fprint(l2, "more")
	if l2.Size() != 904 || l2.Lines() != 101 {
		t.Fatal(l2.Size(), l2.Lines())
	}
}

func TestCleanAndScreen(t *testing.T) {
	for in, want := range map[string]string{
		"\x1b[31mred\x1b[0m x":                "red x",
		" 10%\r 50%\r100% done\n":             "100% done",
		"abc\rX":                              "Xbc",
		"\x1b]0;title\x07text":                "text",
		"progress 1\r\x1b[Kok\r\n":            "ok",
		"ab\b\bcd":                            "cd",
		"bad \xff byte":                       "bad \uFFFD byte",
		"\x1b[2K\x1b[1Gdone \x1b]8;;u\x1b\\l": "done l",
	} {
		if got := CleanLine([]byte(in)); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
	s := newScreen(10, 4)
	s.write([]byte("one\r\ntwo\r\nthree\r\nfour\r\nfive\x1b[2;1Hdue\x1b[K\x1b[?1049hALT"))
	if s.String() != "ALT" {
		t.Fatalf("%q", s.String())
	}
	s.write([]byte("\x1b[?1049l"))
	if s.String() != "two\ndue\nfour\nfive" {
		t.Fatalf("%q", s.String())
	}
}
