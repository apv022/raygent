package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/proc/proctest"
	"github.com/apv022/raygent/internal/redact"
	"github.com/apv022/raygent/internal/sandbox"
)

// rig drives the tools of one session the way the core does.
type rig struct {
	t    testing.TB
	set  *Set
	s    *Session
	chat bool
}

func (r rig) prep(name string, args any) *Prepared {
	r.t.Helper()
	b, err := json.Marshal(args)
	if err != nil {
		r.t.Fatal(err)
	}
	p, err := r.set.Lookup(name, r.chat).Prepare(r.s, string(b))
	if err != nil {
		r.t.Fatalf("%s %s: %v", name, b, err)
	}
	return p
}

func (r rig) call(name string, args any) Result {
	r.t.Helper()
	return r.prep(name, args).Run(context.Background())
}

type o = map[string]any

func (r rig) sh(cmd string) Result { r.t.Helper(); return r.call("shell", o{"command": cmd}) }

var procID = regexp.MustCompile(`p-[0-9a-f]{8}`)

func has(t testing.TB, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			if len(got) > 3000 {
				got = got[:1500] + "\n...\n" + got[len(got)-1500:]
			}
			t.Fatalf("missing %q in:\n%s", w, got)
		}
	}
}

func hostRig(t *testing.T, host bool) rig {
	b := proctest.New(t, "")
	b.Host = host
	m := proctest.Manager(t, "s")
	set := NewSet(Config{AgentDir: agentDir(t), Procs: m, Sandbox: b, WorkDir: b.Dir})
	return rig{t: t, set: set, s: set.NewSession("s", nil)}
}

// The same table runs on this machine, in a stand-in for a container, and (podman_test.go) in
// the real containers of Chat and Coder.
func TestShellTable(t *testing.T) {
	t.Run("host", func(t *testing.T) { shellTable(t, hostRig(t, true)) })
	t.Run("box", func(t *testing.T) { shellTable(t, hostRig(t, false)) })
}

func shellTable(t *testing.T, r rig) {
	r.t = t
	t.Run("commands", func(t *testing.T) {
		r.t = t
		for _, c := range []struct {
			name, cmd string
			want      []string
			fails     bool
		}{
			{"stdout and stderr", "echo out; echo err >&2", []string{"out\nerr\n[exit 0]"}, false},
			{"nothing", "true", []string{"(no output)\n[exit 0]"}, false},
			{"exit code", "echo a; exit 42", []string{"a\n[exit 42]"}, true},
			{"pipe", "printf 'b\\na\\n' | sort | tr a-z A-Z", []string{"A\nB\n[exit 0]"}, false},
			{"pipefail", "set -o pipefail; false | cat", []string{"[exit 1]"}, true},
			{"here-document", "cat <<'EOF'\n$HOME `x`\nEOF", []string{"$HOME `x`\n[exit 0]"}, false},
			{"script", "f() { echo \"got $1\"; }\nfor i in 1 2; do\n  f $i\ndone\n# done\n", []string{"got 1\ngot 2\n[exit 0]"}, false},
			{"comment last", "echo hi # there", []string{"hi\n[exit 0]"}, false},
			{"syntax error", "if then", []string{"[exit "}, true},
			{"missing program", "no-such-program-x", []string{"not found", "[exit 127]"}, true},
			{"own signal", "kill -TERM $$", []string{"[ended by SIGTERM]\n[exit 143]"}, true},
			{"no input", "cat; echo end", []string{"end\n[exit 0]"}, false},
			{"partial failure", "set -e; echo one >part.txt; cat part.txt; false; echo never", []string{"one\n[exit 1]"}, true},
			{"progress bar", "printf '10%%\\r50%%\\r100%%\\n'", []string{"100%\n[exit 0]"}, false},
			{"colours", "printf '\\033[31mred\\033[0m\\n'", []string{"red\n[exit 0]"}, false},
			{"git", "rm -rf g && git init -q g && cd g && git -c user.name=a -c user.email=a@b commit -q --allow-empty -m first && git log --oneline | cat && cd .. && rm -rf g", []string{" first\n[exit 0]"}, false},
		} {
			res := r.sh(c.cmd)
			if res.IsError != c.fails {
				t.Errorf("%s: error %v: %s", c.name, res.IsError, res.Output)
			}
			for _, w := range c.want {
				if !strings.Contains(res.Output, w) {
					t.Errorf("%s: %q lacks %q", c.name, res.Output, w)
				}
			}
			if c.name == "partial failure" && strings.Contains(res.Output, "never") {
				t.Error("went on after a failure")
			}
		}
		has(t, r.call("shell", o{"command": "wc -c; echo n", "stdin": "hello"}).Output, "5\nn\n[exit 0]")
	})
	t.Run("state", func(t *testing.T) {
		r.t = t
		home := strings.TrimSuffix(r.sh("pwd").Output, "\n[exit 0]")
		r.sh("mkdir -p st/deep && cd st && export COLOR='blue sky' OTHER=1 && plain=2")
		has(t, r.sh("pwd; echo \"$COLOR/$plain\"").Output, "/st\nblue sky/\n")
		has(t, r.call("shell", o{"command": "pwd", "dir": "deep"}).Output, "/st/deep\n")
		has(t, r.sh("pwd; unset OTHER").Output, "/st\n")
		has(t, r.sh("echo \"[$OTHER]\"").Output, "[]")
		has(t, r.call("write", o{"path": "here.txt", "content": "x\n"}).Output, "here.txt")
		has(t, r.sh("cat here.txt").Output, "x\n[exit 0]")
		has(t, r.sh("cd deep && rm -rf ../../st").Output, "[exit 0]")
		has(t, r.sh("pwd").Output, "is gone, so this ran in")
		has(t, r.call("shell", o{"command": "pwd", "dir": "no/such"}).Output, "not run: working directory does not exist")
		r.sh("cd '" + home + "'")
	})
	t.Run("timeout goes to the background", func(t *testing.T) {
		r.t = t
		at := time.Now()
		res := r.call("shell", o{"command": "echo begin; sleep 3; echo finish", "timeout": 1})
		if time.Since(at) > 2500*time.Millisecond || res.IsError {
			t.Fatal(time.Since(at), res)
		}
		has(t, res.Output, "begin", "still running", "Do not poll")
		id := procID.FindString(res.Output)
		has(t, r.call("process", o{"action": "list"}).Output, id+"  running")
		res = r.call("process", o{"action": "wait", "id": id, "timeout": 20})
		has(t, res.Output, "finish\n[exit 0]")
		if strings.Contains(res.Output, "begin") {
			t.Error("showed old output again:", res.Output)
		}
	})
	t.Run("background", func(t *testing.T) {
		r.t = t
		res := r.call("shell", o{"command": "echo up; for i in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do sleep 0.3; echo tick $i; done; sleep 60", "background": true})
		id := procID.FindString(res.Output)
		has(t, res.Output, "up", "runs in the background")
		has(t, r.call("process", o{"action": "wait", "id": id, "until": "tick 4", "timeout": 20}).Output, "tick 4")
		res = r.call("process", o{"action": "output", "id": id})
		if strings.Contains(res.Output, "up\n") {
			t.Error("not only new output:", res.Output)
		}
		has(t, r.call("process", o{"action": "log", "id": id, "from": 1, "lines": 2}).Output, "1: up\n2: tick 1\n[lines 1 to 2 of")
		has(t, r.call("process", o{"action": "stop", "id": id}).Output, "stopped by you", "[exit 143]")
		if res := r.call("shell", o{"command": "echo broken; exit 7", "background": true}); !res.IsError {
			t.Error("an immediate failure was not shown:", res.Output)
		}
	})
	t.Run("detached child", func(t *testing.T) {
		r.t = t
		at := time.Now()
		res := r.sh("sleep 61 & echo started; setsid sleep 62 >/dev/null 2>&1 & sleep 0.2")
		if time.Since(at) > 5*time.Second {
			t.Fatal("hung on a background child")
		}
		has(t, res.Output, "started", "2 processes it started still run, as p-", "[exit 0]")
		id := procID.FindString(res.Output)
		has(t, r.call("process", o{"action": "stop", "id": id}).Output, "[exit 0]")
		has(t, r.sh("ps -eo args 2>/dev/null | grep -c '[s]leep 6[12]'; cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\\0' ' ' | grep -c 'sleep 6[12]' ").Output, "0")
	})
	t.Run("terminal", func(t *testing.T) {
		r.t = t
		res := r.call("shell", o{"command": "exec bash --norc -i", "pty": true})
		id := procID.FindString(res.Output)
		has(t, res.Output, "runs on a terminal")
		has(t, r.call("process", o{"action": "input", "id": id, "input": "echo $((40+2)); tty >/dev/null && echo is-tty\n"}).Output, "42", "is-tty")
		r.call("process", o{"action": "input", "id": id, "input": "sleep 30\n", "timeout": 1})
		at := time.Now()
		r.call("process", o{"action": "input", "id": id, "keys": []string{"ctrl-c"}})
		has(t, r.call("process", o{"action": "input", "id": id, "input": "echo alive\n", "until": "(?m)^alive"}).Output, "alive")
		if time.Since(at) > 10*time.Second {
			t.Error("ctrl-c did not end the sleep")
		}
		has(t, r.call("process", o{"action": "screen", "id": id}).Output, "alive", "[cursor at line")
		has(t, r.call("process", o{"action": "input", "id": id, "input": "exit 3\n"}).Output, "[exit 3]")
	})
	t.Run("python", func(t *testing.T) {
		r.t = t
		if r.sh("command -v python3").IsError {
			t.Skip("no python3 here")
		}
		res := r.call("shell", o{"command": "python3 -q", "pty": true})
		id := procID.FindString(res.Output)
		has(t, r.call("process", o{"action": "input", "id": id, "input": "x = 6\n"}).Output, ">>>")
		has(t, r.call("process", o{"action": "input", "id": id, "input": "print(x * 7)\n"}).Output, "42")
		has(t, r.call("process", o{"action": "input", "id": id, "keys": []string{"ctrl-d"}}).Output, "[exit 0]")
		res = r.call("shell", o{"command": "python3 - <<'EOF'\nname = input\nprint('réussi', 1 + 1)\nEOF"})
		has(t, res.Output, "réussi 2\n[exit 0]")
	})
	t.Run("long output", func(t *testing.T) {
		r.t = t
		// A build of 12 MB that fails at the end.
		res := r.sh(`awk 'BEGIN { for (i = 1; i <= 150000; i++) printf "compiling module %06d with a long line of flags -O2 -Wall -Wextra -o out/%06d.o\n", i, i; print "main.c:88: error: expected expression"; exit 2 }'`)
		if !res.IsError || len(res.Output) > 48<<10 {
			t.Fatal(res.IsError, len(res.Output))
		}
		has(t, res.Output, "compiling module 000001", "are not shown (12 MB in all)", "main.c:88: error: expected expression\n[exit 2]")
		id := procID.FindString(res.Output)
		has(t, r.call("process", o{"action": "log", "id": id, "grep": "error:", "context": 1}).Output, "150000- compiling module 150000", "150001: main.c:88")
		has(t, r.call("process", o{"action": "log", "id": id, "from": 75000, "lines": 2}).Output, "75000: compiling module 075000", "75001: compiling module 075001", "of 150001]")
	})
	t.Run("cancel", func(t *testing.T) {
		r.t = t
		ctx, cancel := context.WithCancelCause(context.Background())
		time.AfterFunc(700*time.Millisecond, func() { cancel(fmt.Errorf("the owner stopped it")) })
		at := time.Now()
		res := r.prep("shell", o{"command": "echo working; setsid sleep 63 & sleep 63"}).Run(ctx)
		if !res.IsError || time.Since(at) > 5*time.Second {
			t.Fatal(time.Since(at), res)
		}
		has(t, res.Output, "working")
		has(t, r.sh("sleep 0.5; cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\\0' ' ' | grep -c 'sleep 6[3]'").Output, "0")
		// The box itself is untouched: what ran beside it goes on.
		bg := procID.FindString(r.call("shell", o{"command": "sleep 64", "background": true}).Output)
		ctx, cancel = context.WithCancelCause(context.Background())
		time.AfterFunc(300*time.Millisecond, func() { cancel(ErrClosing) })
		res = r.prep("shell", o{"command": "sleep 2; echo went on"}).Run(ctx)
		has(t, res.Output, "The command goes on as p-")
		has(t, r.call("process", o{"action": "wait", "id": procID.FindString(res.Output), "timeout": 20}).Output, "went on\n[exit 0]")
		has(t, r.call("process", o{"action": "list"}).Output, bg+"  running")
		r.call("process", o{"action": "stop", "id": bg})
	})
	t.Run("files", func(t *testing.T) {
		r.t = t
		r.sh("rm -rf ft; mkdir ft; cd ft")
		defer r.sh("cd ..; rm -rf ft")
		has(t, r.call("write", o{"path": "src/a.go", "content": "package a\n\nfunc A() int {\n\treturn 1\n}\n"}).Output, "src/a.go")
		has(t, r.call("read", o{"path": "src/a.go", "offset": 3, "limit": 1}).Output, "3: func A() int {")
		has(t, r.call("edit", o{"path": "src/a.go", "old": "return 1", "new": "return 2"}).Output, "return 2")
		if res := r.call("edit", o{"path": "src/a.go", "old": "return 9", "new": "x"}); !res.IsError {
			t.Error("edited something that is not there")
		}
		has(t, r.call("search", o{"pattern": `return \d`}).Output, "src/a.go:4:\treturn 2")
		has(t, r.call("search", o{"files": true, "glob": "*.go"}).Output, "src/a.go")
		p := "*** Begin Patch\n*** Update File: src/a.go\n@@ func A() int {\n-\treturn 2\n+\treturn 3\n*** Add File: b.txt\n+new\n*** End Patch"
		if pr := r.prep("patch", o{"patch": p}); pr.Rule.Tool != "edit" || len(pr.Also) != 1 || !strings.HasSuffix(pr.Also[0].Path, "/ft/b.txt") {
			t.Errorf("patch rules %+v %+v", pr.Rule, pr.Also)
		}
		has(t, r.call("patch", o{"patch": p}).Output, "updated src/a.go", "added b.txt")
		// A part that fails changes nothing.
		bad := "*** Begin Patch\n*** Delete File: b.txt\n*** Update File: src/a.go\n@@\n-nope\n+x\n*** End Patch"
		if res := r.call("patch", o{"patch": bad}); !res.IsError {
			t.Error("half a patch passed")
		}
		has(t, r.sh("cat b.txt src/a.go").Output, "new\n", "return 3")
		has(t, r.call("read", o{"path": "."}).Output, "b.txt", "src/")
	})
}

// Files and folders the file tools never touch on this machine, by name, link or search.
func TestHostPrivateFiles(t *testing.T) {
	r := hostRig(t, true)
	agent := r.set.cfg.AgentDir
	work := r.set.cfg.WorkDir
	sol, secrets := t.TempDir(), filepath.Join(t.TempDir(), "secrets.toml")
	r.set.cfg.Private, r.set.cfg.SecretsPath = []string{sol}, secrets
	for _, p := range []string{secrets, filepath.Join(sol, "key"), filepath.Join(agent, "sessions", "a", "log"), filepath.Join(agent, "rules", "r.toml")} {
		os.MkdirAll(filepath.Dir(p), 0o700)
		os.WriteFile(p, []byte("canary-value\n"), 0o600)
		link := filepath.Join(work, "ln-"+filepath.Base(p))
		os.Symlink(p, link)
		for _, at := range []string{p, link, filepath.Dir(p) + "/../" + filepath.Base(filepath.Dir(p)) + "/" + filepath.Base(p)} {
			for tool, args := range map[string]o{"read": {"path": at}, "write": {"path": at, "content": "x"}, "edit": {"path": at, "old": "canary", "new": "x"},
				"patch": {"patch": "*** Begin Patch\n*** Update File: " + at + "\n@@\n-canary-value\n+x\n*** End Patch"}, "search": {"path": at, "pattern": "canary"}} {
				if _, err := r.set.Lookup(tool, false).Prepare(r.s, mustJSON(t, args)); err == nil || !strings.Contains(err.Error(), "refused") {
					t.Errorf("%s %s: %v", tool, at, err)
				}
			}
		}
	}
	os.WriteFile(filepath.Join(agent, "open.txt"), []byte("canary-value\n"), 0o600)
	for _, args := range []o{{"path": agent, "pattern": "canary", "all": true}, {"path": work, "pattern": "canary", "all": true}, {"path": agent, "pattern": "log", "files": true, "all": true}} {
		out := r.call("search", args).Output
		if strings.Contains(out, "sessions") || strings.Contains(out, "rules") || strings.Contains(out, "ln-") {
			t.Errorf("search showed a private file: %s", out)
		}
	}
	has(t, r.call("search", o{"path": agent, "pattern": "canary", "all": true}).Output, "open.txt")
	// The owner's read rules hold for what a search finds.
	r.s.CanRead = func(p string) bool { return !strings.HasSuffix(p, "open.txt") }
	has(t, r.call("search", o{"path": agent, "pattern": "canary", "all": true}).Output, "no matches")
}

// Reads run without the right to write when a change would ask, and with it otherwise.
func TestReadsCannotWrite(t *testing.T) {
	r := hostRig(t, false)
	if p := r.prep("shell", o{"command": "ls -la"}); p.Effect != EffectRead {
		t.Fatal(p.Effect)
	}
	has(t, r.sh("ls -d /").Output, "/\n[exit 0]") // also where the kernel has no Landlock
	free := false
	r.s.ReadsOnly = func() bool { return free }
	has(t, r.sh("ls -d /").Output, "/\n[exit 0]")
}

func TestEffectsOfProcessCalls(t *testing.T) {
	r := hostRig(t, false)
	for _, c := range []struct {
		args o
		rule string
		want Effect
	}{
		{o{"action": "list"}, "", EffectRead},
		{o{"action": "output", "id": "p-1"}, "", EffectRead},
		{o{"action": "log", "id": "p-1", "grep": "x"}, "", EffectRead},
		{o{"action": "stop", "id": "p-1"}, "", EffectChange},
		{o{"action": "input", "id": "p-1", "keys": []string{"ctrl-c"}}, "", EffectChange},
		{o{"action": "input", "id": "p-1", "input": "ls\n"}, "shell", EffectChange},
		{o{"action": "input", "id": "p-1", "keys": []string{"enter"}}, "shell", EffectChange},
		{o{"action": "input", "id": "p-1", "input": "git push origin main\n"}, "shell", EffectExternal},
	} {
		p := r.prep("process", c.args)
		if p.Rule.Tool != c.rule || (p.NoRule == "") != (c.rule != "") || !p.Folder || Classify("process", mustJSON(t, c.args), p) != c.want {
			t.Errorf("%v: %+v", c.args, p)
		}
	}
	for _, bad := range []o{{"action": "dance"}, {"action": "output"}, {"action": "input", "id": "p-1"}, {"action": "input", "id": "p-1", "keys": []string{"r", "m"}}, {"action": "input", "id": "p-1", "keys": []string{"warp"}}, {"action": "list", "input": "x"}} {
		if _, err := r.set.Lookup("process", false).Prepare(r.s, mustJSON(t, bad)); err == nil {
			t.Errorf("accepted %v", bad)
		}
	}
	// A script on stdin counts as what it is.
	if p := r.prep("shell", o{"command": "bash", "stdin": "git push\n"}); p.Effect != EffectExternal {
		t.Error("a push on stdin:", p.Effect)
	}
}

// Rules are written for this machine's paths; a link in the project does not get around them.
func TestRulesSeeTheRunnersPath(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "private"), 0o755)
	os.Symlink("/work/private", filepath.Join(root, "abs"))
	os.Symlink("private", filepath.Join(root, "rel"))
	p := &place{cfg: &Config{}, start: "/work", boxes: mounted{root}}
	for in, want := range map[string]string{"a/b.txt": root + "/a/b.txt", "/work": root, "abs/k": root + "/private/k", "/work/rel/../rel/k": root + "/private/k", "/tmp/x": "/tmp/x", "~/x": "~/x"} {
		if _, rule, err := p.path(&Session{ID: "s"}, in, false); err != nil || rule != want && in != "~/x" {
			t.Errorf("%s: %s %v, want %s", in, rule, err, want)
		}
	}
}

type mounted struct{ root string }

func (m mounted) Box(ctx context.Context, s string) (proc.Box, error) { return nil, errNoBox }
func (m mounted) Mount(string) string                                 { return m.root }

func TestShellStateSurvivesARestart(t *testing.T) {
	r := hostRig(t, false)
	file := filepath.Join(t.TempDir(), "shell.json")
	red := redact.New("very-secret-value")
	r.s.StateFile, r.s.Secret = file, func(v string) bool { return red.String(v) != v }
	r.sh("mkdir sub; cd sub; export KEEP=1 TOKEN=very-secret-value")
	has(t, r.sh("echo $TOKEN").Output, "very-secret-value")
	if b, _ := os.ReadFile(file); strings.Contains(string(b), "secret") {
		t.Fatal("a secret was written down")
	}
	r.s = &Session{ID: "s", StateFile: file}
	has(t, r.sh("pwd; echo \"$KEEP[$TOKEN]\"").Output, "/sub\n1[]\n")
}

func TestLiveOutput(t *testing.T) {
	r := hostRig(t, false)
	var got strings.Builder
	first := time.Time{}
	ctx := WithOutput(context.Background(), func(s string) {
		if first.IsZero() {
			first = time.Now()
		}
		got.WriteString(s)
	})
	r.prep("shell", o{"command": "printf '\\033[32mone\\033[0m\\n'; sleep 0.6; echo two; printf three"}).Run(ctx)
	if got.String() != "one\ntwo\nthree" || time.Since(first) < 400*time.Millisecond {
		t.Fatalf("%q, first %v before the end", got.String(), time.Since(first))
	}
}

// Raygent as root in its own box gives commands a user of their own (scripts/raygent-box.sh).
func TestShellUser(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("needs root")
	}
	agent := agentDir(t)
	work := filepath.Join(agent, "workspace")
	key := filepath.Join(agent, "sessions", "key")
	os.MkdirAll(filepath.Dir(key), 0o700)
	os.WriteFile(key, []byte("canary"), 0o600)
	for d := agent; d != "/"; d = filepath.Dir(d) {
		if st, _ := os.Stat(d); st.Mode().Perm()&0o011 != 0o011 {
			os.Chmod(d, st.Mode().Perm()|0o011)
		}
	}
	const uid = 65534
	os.Chown(work, uid, uid)
	set := NewSet(Config{AgentDir: agent, Procs: proctest.Manager(t, "s"), Sandbox: &sandbox.Host{Dir: filepath.Join(agent, "sessions", ".keeper"), UID: uid, GID: uid, Env: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + work}},
		WorkDir: work, ShellUID: uid, ShellGID: uid})
	r := rig{t: t, set: set, s: set.NewSession("s", nil)}
	has(t, r.sh("id -u; mkdir -p sub && cd sub && export A=1; cat "+key+" 2>&1 || true").Output, "65534\n", "Permission denied")
	has(t, r.sh("pwd; echo a$A >f; ls "+agent+"/sessions 2>&1 || true").Output, "/workspace/sub\n", "Permission denied")
	has(t, r.call("read", o{"path": "f"}).Output, "1: a1")
	r.call("write", o{"path": "g", "content": "x"})
	has(t, r.sh("stat -c %u f g").Output, "65534\n65534\n")
	has(t, r.sh("ls -d /").Output, "/\n[exit 0]") // read-only, as that user
	id := procID.FindString(r.call("shell", o{"command": "tty -s && echo term; sleep 60", "pty": true}).Output)
	has(t, r.call("process", o{"action": "stop", "id": id}).Output, "stopped by you")
}
