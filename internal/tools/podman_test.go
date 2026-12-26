package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/proc/proctest"
	"github.com/apv022/raygent/internal/runner"
)

// Real rootless Podman, opt-in (docs/SHELL.md, Tests). Build the test binary with
// CGO_ENABLED=0: it is copied into the container as the keeper.

func podman(t testing.TB, args ...string) string {
	t.Helper()
	b, err := exec.Command("podman", args...).CombinedOutput()
	if err != nil {
		t.Fatalf("podman %v: %v %s", args, err, b)
	}
	return strings.TrimSpace(string(b))
}

func chatPodman(t *testing.T) (rig, *runner.Podman, string) {
	if os.Getenv("RAYGENT_TEST_CHAT_PODMAN") != "1" {
		t.Skip("opt-in: rootless Podman with a cached Workbox image")
	}
	base := t.TempDir()
	drive := filepath.Join(base, "SolDrive")
	for rel, text := range map[string]string{"Documents/a.txt": "synthetic\n", "Raypass/vault.json": "canary", ".sol/key": "canary", "Projects/x/.env": "canary", "Raygent/rules/r.toml": "canary", "Shared/s.txt": "shared\n"} {
		p := filepath.Join(drive, rel)
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o600)
	}
	os.Symlink("../Raypass/vault.json", filepath.Join(drive, "Documents", "ln"))
	name := fmt.Sprintf("raygent-shell-test-%d", time.Now().UnixNano())
	p := &runner.Podman{Name: name, WorkDir: drive, Layout: &runner.Layout{Scratch: base + "/scratch", Empty: base + "/empty", EmptyFile: base + "/empty-file",
		ReadOnly: []string{"Raygent", "Shared"}, Hidden: []string{".sol", "Raypass", "Raygent/rules"}}}
	t.Cleanup(func() { podman(t, "rm", "-f", "-t", "0", "--ignore", name, name+"-read") })
	set := NewSet(Config{AgentDir: agentDir(t), Procs: proctest.Manager(t, "s"), Runner: p})
	return rig{t: t, set: set, s: set.NewSession("s", nil), chat: true}, p, name
}

func coderPodman(t *testing.T) (rig, *runner.Projects, string) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("opt-in: rootless Podman with a cached Coder image")
	}
	dir := t.TempDir()
	id := "shell-" + filepath.Base(filepath.Dir(dir)) + fmt.Sprint(time.Now().UnixNano())
	p := &runner.Projects{State: t.TempDir(), Offline: true}
	if _, err := p.Bind(t.Context(), id, dir); err != nil {
		t.Fatal(err)
	}
	box, err := p.Box(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	ctr := strings.TrimPrefix(box.Key(), "podman:")
	t.Cleanup(func() { podman(t, "rm", "-f", "-t", "0", "--ignore", ctr) })
	set := NewSet(Config{AgentDir: agentDir(t), Procs: proctest.Manager(t, id), Sandbox: p, WorkboxOnly: true, WorkDir: "/work", ShellDir: "/work"})
	return rig{t: t, set: set, s: set.NewSession(id, nil)}, p, ctr
}

func TestChatShellPodman(t *testing.T) {
	r, p, name := chatPodman(t)
	shellTable(t, r)
	r.t = t
	t.Run("private files", func(t *testing.T) {
		r.t = t
		free := false
		for range 2 { // guarded and at Full Access
			out := r.sh("cat /work/Raypass/* /work/.sol/* /work/Projects/x/.env /work/Raygent/rules/* /work/Documents/ln; grep -rs canary /work; true").Output
			out += r.call("search", o{"path": "/work", "pattern": "canary", "all": true}).Output
			for _, f := range []string{"/work/Raypass/vault.json", "/work/.sol/key", "/work/Projects/x/.env", "/work/Raygent/rules/r.toml", "/work/Documents/ln", "/work/Documents/../Raypass/vault.json"} {
				out += r.call("read", o{"path": f}).Output
			}
			if strings.Contains(out, "canary\n") || strings.Contains(out, ":canary") || strings.Contains(out, ": canary") {
				t.Fatal("a private file was read: ", out)
			}
			r.s.ReadsOnly = func() bool { return free }
		}
		for tool, args := range map[string]o{"write": {"path": "/work/Shared/s.txt", "content": "x"}, "edit": {"path": "/work/Raygent/x", "old": "a", "new": "b"}, "patch": {"patch": "*** Begin Patch\n*** Add File: /work/Raygent/rules/n.toml\n+x\n*** End Patch"}} {
			if res := r.call(tool, args); !res.IsError {
				t.Errorf("%s changed a protected folder: %s", tool, res.Output)
			}
		}
		has(t, r.call("read", o{"path": "/work/Shared/s.txt"}).Output, "shared")
	})
	t.Run("a guarded read cannot write", func(t *testing.T) {
		r.t = t
		r.s.ReadsOnly = nil
		pr := r.prep("shell", o{"command": "ls /work/Documents"})
		if pr.Effect != EffectRead {
			t.Fatal(pr.Effect)
		}
		has(t, pr.Run(t.Context()).Output, "a.txt")
		view, err := p.View(t.Context(), "s")
		if err != nil {
			t.Fatal(err)
		}
		pp, err := r.set.cfg.Procs.Start(t.Context(), view, proc.Spec{Session: "s", Command: "touch /work/x /scratch/x; ls /work/Documents", Dir: "/work"})
		if err != nil {
			t.Fatal(err)
		}
		pp.Watch(t.Context(), 20*time.Second, ended)
		has(t, output(pp, 0), "Read-only file system", "a.txt")
	})
	t.Run("packages last", func(t *testing.T) {
		r.t = t
		r.sh("mkdir -p /scratch/pk/DEBIAN /scratch/pk/usr/share && cd /scratch && printf 'Package: fixture-raygent\\nVersion: 1\\nArchitecture: all\\nMaintainer: T <t@example.invalid>\\nDescription: x\\n' >pk/DEBIAN/control && echo ok >pk/usr/share/fixture-raygent")
		has(t, r.sh("dpkg-deb --build pk f.deb && dpkg -i f.deb").Output, "[exit 0]")
		podman(t, "stop", "-t", "0", name)
		has(t, r.sh("cat /usr/share/fixture-raygent").Output, "ok\n[exit 0]")
	})
}

func TestCoderShellPodman(t *testing.T) {
	r, _, ctr := coderPodman(t)
	shellTable(t, r)
	r.t = t
	t.Run("podman client killed", func(t *testing.T) {
		r.t = t
		id := procID.FindString(r.call("shell", o{"command": "for i in 1 2 3 4 5 6; do echo n$i; sleep 0.4; done", "background": true}).Output)
		if err := exec.Command("pkill", "-KILL", "-f", "exec -i --detach-keys= "+ctr).Run(); err != nil {
			t.Fatal("no client found: ", err)
		}
		has(t, r.call("process", o{"action": "wait", "id": id, "timeout": 20}).Output, "n6\n[exit 0]")
		has(t, r.call("process", o{"action": "log", "id": id}).Output, "1: n1\n2: n2\n3: n3\n4: n4\n5: n5\n6: n6\n")
		has(t, r.sh("echo on").Output, "on\n[exit 0]")
	})
	t.Run("container stop", func(t *testing.T) {
		r.t = t
		id := procID.FindString(r.call("shell", o{"command": "echo up; sleep 300", "background": true}).Output)
		podman(t, "stop", "-t", "0", ctr)
		res := r.call("process", o{"action": "wait", "id": id, "timeout": 20})
		has(t, res.Output, "lost: the box stopped", "How it ended is not known")
		if strings.Contains(res.Output, "[exit") || !res.IsError {
			t.Error("a lost command looks finished:", res.Output)
		}
		has(t, r.sh("echo again").Output, "again\n[exit 0]") // and the next command starts it
	})
	t.Run("restart of raygent", func(t *testing.T) {
		r.t = t
		old := r.set.cfg.Procs
		dir := t.TempDir()
		open := func() *proc.Manager {
			m, err := proc.New(proc.Options{Dir: dir})
			if err != nil {
				t.Fatal(err)
			}
			m.Reattach(func(i proc.Info) proc.Box { return r.set.cfg.Sandbox.(*runner.Projects).Again(i.Session, i.Box) })
			return m
		}
		m := open()
		r.set.cfg.Procs = m
		id := procID.FindString(r.call("shell", o{"command": "echo before; sleep 3; echo after; exit 5", "background": true}).Output)
		m.Close()
		time.Sleep(500 * time.Millisecond)
		m = open()
		r.set.cfg.Procs = m
		has(t, r.call("process", o{"action": "wait", "id": id, "timeout": 20}).Output, "after\n[exit 5]")
		m.Forget(context.Background(), r.s.ID)
		m.Close()
		r.set.cfg.Procs = old
	})
	t.Run("make", func(t *testing.T) {
		r.t = t
		if r.sh("command -v make && command -v gcc").IsError {
			t.Skip("no compiler in this image")
		}
		r.sh("mkdir -p c && cd c")
		r.call("write", o{"path": "main.c", "content": "#include <stdio.h>\nint main(void) { puts(\"built\") return 0; }\n"})
		r.call("write", o{"path": "Makefile", "content": "all: app\n\t./app\napp: main.c\n\tcc -Wall -o app main.c\n"})
		has(t, r.sh("make").Output, "main.c:2:", "error:", "[exit 2]")
		has(t, r.call("edit", o{"path": "main.c", "old": `puts("built")`, "new": `puts("built");`}).Output, "main.c")
		has(t, r.sh("make").Output, "built\n[exit 0]")
	})
	t.Run("offline install", func(t *testing.T) {
		r.t = t
		if r.sh("python3 -m venv --help >/dev/null").IsError {
			t.Skip("no venv")
		}
		r.sh("cd /work && python3 -m venv --without-pip .venv && . .venv/bin/activate")
		has(t, r.sh("command -v python3").Output, "/work/.venv/bin/python3")
	})
}

// What one command costs, for docs and after-shell.md: go test -run Latency -v.
func TestShellLatency(t *testing.T) {
	for name, make := range map[string]func(*testing.T) rig{
		"host":  func(t *testing.T) rig { return hostRig(t, true) },
		"chat":  func(t *testing.T) rig { r, _, _ := chatPodman(t); return r },
		"coder": func(t *testing.T) rig { r, _, _ := coderPodman(t); return r },
	} {
		t.Run(name, func(t *testing.T) {
			r := make(t)
			at := time.Now()
			r.sh("true")
			first := time.Since(at)
			at = time.Now()
			for range 50 {
				if res := r.sh("true"); res.IsError {
					t.Fatal(res.Output)
				}
			}
			each := time.Since(at) / 50
			at = time.Now()
			for range 50 {
				r.call("read", o{"path": "."})
			}
			t.Logf("first %v, then %v per command, %v per file call", first.Round(time.Millisecond), each.Round(100*time.Microsecond), (time.Since(at) / 50).Round(100*time.Microsecond))
			if name == "host" && each > time.Second {
				t.Error("a command costs", each)
			}
		})
	}
}
