package core

import (
	"crypto/rand"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/jobs"
	"github.com/apv022/raygent/internal/llm"
	"github.com/apv022/raygent/internal/runner"
	"github.com/apv022/raygent/internal/tools"
)

// Requires a local managed image and rootless Podman with pasta.
func TestChatWorkboxRestart(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CHAT_PODMAN") != "1" {
		t.Skip("opt-in Podman integration")
	}
	pod := func(args ...string) string {
		b, e := exec.Command("podman", args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%v: %v %s", args, e, b)
		}
		return strings.TrimSpace(string(b))
	}
	if pod("info", "--format", "{{.Host.Security.Rootless}}") != "true" {
		t.Fatal("requires rootless Podman")
	}
	pod("image", "exists", runner.DefaultImage)
	root := t.TempDir()
	w := root + "/Workspace"
	if err := os.WriteFile(root+"/sibling", []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("raygent-chat-test-%d", time.Now().UnixNano())
	for _, n := range []string{name, name + "-net"} {
		t.Cleanup(func() { pod("rm", "-f", "--ignore", n) })
	}
	chat := func(net bool, language, cmd string) SessionID {
		n := name
		if net {
			n += "-net"
		}
		p := &runner.Podman{Name: n, WorkDir: w, Network: net}
		sc := &script{steps: []func(llm.Request) llm.Response{
			call(tc("a", "shell", map[string]string{"command": cmd})), say("done")}}
		if language == "python" {
			sc.steps[0] = call(tc("a", "shell", map[string]string{"command": "python3 -", "stdin": cmd}))
		}
		a, err := New(Options{Node: "desk", AgentDir: t.TempDir(), Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "m"}, nil }, Tools: tools.Config{Runner: p}})
		if err != nil {
			t.Fatal(err)
		}
		defer a.Close()
		s := startWait(t, a, NewSession{Prompt: "yes, run the package fixture", Mode: ModeChat, Grants: []string{"run"}})
		if len(sc.reqs) < 2 || !strings.Contains(lastTool(sc.reqs[1]), "passed-fixture") {
			t.Fatalf("chat %s failed: %+v", s.ID, sc.reqs[len(sc.reqs)-1].Messages)
		}
		return s.ID
	}
	first := chat(false, "sh", `set -e
test "$(id -u):$(id -g)" = 0:0
date -u
mkdir -p pkg/DEBIAN pkg/usr/share
printf 'Package: fixture-raygent\nVersion: 1\nArchitecture: all\nMaintainer: Test <fixture@example.invalid>\nDescription: fixture\n' >pkg/DEBIAN/control
echo ok >pkg/usr/share/fixture-raygent
dpkg-deb --build pkg fixture.deb
dpkg -i fixture.deb
echo shared >/work/example
echo passed-fixture`)
	inspect := func(n string) string { return pod("inspect", "--format", "{{.Id}} {{.HostConfig.NetworkMode}}", n) }
	id := inspect(name)
	pod("stop", "-t", "1", name)
	chat(false, "python", `from datetime import datetime, timezone
from pathlib import Path
import os
assert os.getuid() == os.getgid() == 0
assert not Path("/work/../sibling").exists()
assert Path("/work/example").read_text() == "shared\n"
Path("/work/from-python").write_text(datetime.now(timezone.utc).isoformat())
print("passed-fixture")`)
	for _, name := range []string{"example", "from-python"} {
		path := w + "/" + name
		got, err := exec.Command("stat", "-c", "%u:%g", path).Output()
		if err != nil || strings.TrimSpace(string(got)) != fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid()) {
			t.Fatalf("workbox file %s ownership: %q, %v", name, got, err)
		}
	}
	stamp, err := os.ReadFile(w + "/from-python")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := time.Parse(time.RFC3339Nano, string(stamp)); err != nil {
		t.Fatal(err)
	}
	second := chat(false, "sh", `set -e
dpkg-query -W fixture-raygent
grep ok /usr/share/fixture-raygent
grep shared /work/example
echo passed-fixture`)
	if first == second || id != inspect(name) || !strings.HasSuffix(id, " none") {
		t.Fatal("expected separate chats in the same offline box")
	}
	coder := runner.CoderShell{Podman: &runner.Podman{Name: name, WorkDir: w}}
	csc := &script{steps: []func(llm.Request) llm.Response{call(sh("a", `set -e
pwd
test ! -e /run/podman/podman.sock
test ! -e /var/run/docker.sock
test ! -e /work/../sibling
test -z "$SSH_AUTH_SOCK"
grep ok /usr/share/fixture-raygent
grep shared /work/example`)), say("done")}}
	a, err := New(Options{Node: "desk", AgentDir: t.TempDir(), Decider: decider(allowAll), Sandbox: coder, Models: func(string) (Model, error) { return Model{Client: csc, Name: "m"}, nil }, Tools: tools.Config{WorkboxOnly: true, WorkDir: "/work", ShellDir: "/work"}})
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	startWait(t, a, NewSession{Prompt: "look"})
	if got := lastTool(csc.reqs[1]); got != "/work\nok\nshared\n[exit 0]" {
		t.Fatalf("Coder: %q", got)
	}
	chat(true, "sh", `set -e
test ! -e /usr/share/fixture-raygent
grep shared /work/example
echo passed-fixture`)
	if other := inspect(name + "-net"); !strings.HasSuffix(other, " pasta") || strings.Fields(other)[0] == strings.Fields(id)[0] {
		t.Fatalf("unexpected network box %s", other)
	}
}

// Uses a disposable local image and the native Chat runner, including its
// separate read-only view. No package installation or network is needed.
func TestScheduledChatPodman(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CHAT_PODMAN") != "1" {
		t.Skip("opt-in rootless Podman fixture")
	}
	root := t.TempDir()
	name := fmt.Sprintf("raygent-scheduled-test-%d", time.Now().UnixNano())
	t.Cleanup(func() {
		if out, e := exec.Command("podman", "rm", "-f", "--ignore", name, name+"-read").CombinedOutput(); e != nil {
			t.Error(e, string(out))
		}
	})
	box := &runner.Podman{Name: name, WorkDir: t.TempDir(), Layout: &runner.Layout{Local: true, Scratch: root + "/scratch", Empty: root + "/empty", EmptyFile: root + "/empty-file"}}
	ctl := &memAccess{chosen: true, m: AccessFull}
	sc := &script{steps: []func(llm.Request) llm.Response{call(runCall("a", "echo manual > /work/result")), say("ready"), call(runCall("b", "echo scheduled >> /work/result")), call(runCall("c", "cat /work/result")), say("complete")}}
	a, e := New(Options{Node: "test", AgentDir: t.TempDir(), Access: ctl.ctl(), Decider: decider(allowAll), Models: func(string) (Model, error) { return Model{Client: sc, Name: "test"}, nil }, Tools: tools.Config{Runner: box}})
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	s := startWait(t, a, NewSession{Mode: ModeChat, Grants: []string{"run"}, Prompt: "fixture"})
	target, e := a.ScheduleTarget(string(s.ID), "repeat")
	if e != nil {
		t.Fatal(e)
	}
	job, e := a.StartSchedule(target, jobs.Start{RunID: rand.Text(), Prompt: "repeat"})
	if e != nil {
		t.Fatal(e)
	}
	select {
	case status := <-job.Done:
		if status.Status != jobs.Completed || len(sc.reqs) != 5 || !strings.Contains(lastTool(sc.reqs[4]), "manual\nscheduled") {
			t.Fatal(status, lastTool(sc.reqs[1]), lastTool(sc.reqs[len(sc.reqs)-1]))
		}
	case <-time.After(40 * time.Second):
		t.Fatal("unexpected confirmation")
	}
}
