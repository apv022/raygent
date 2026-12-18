//go:build linux

package runner

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/sandbox"
)

func TestProjectPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	drive := filepath.Join(home, "SolDrive")
	project := filepath.Join(drive, "demo")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	p := Projects{State: t.TempDir(), Drive: drive}
	if _, err := p.selectDir("~/SolDrive/demo"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "linked")
	if err := os.Symlink(drive, link); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", ".", "/", "/etc", "/var/run", "/home", "/tmp", home, drive, p.State, link, link + "/demo", drive + "/../SolDrive/demo", drive + "/missing"} {
		if _, err := p.selectDir(d); err == nil {
			t.Errorf("accepted %q", d)
		}
	}
	if err := os.Mkdir(project+"/sub", 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", project+"/sub/s")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if _, err = p.Bind(t.Context(), "socket", project); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("socket check: %v", err)
	}
	if err := os.WriteFile(project+"/.env", []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.selectDir(project); err == nil {
		t.Error("accepted private input")
	}
}

func TestProjectContainers(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("requires rootless Podman and cached Coderfile image")
	}
	ctx := t.Context()
	home := t.TempDir()
	drive := home + "/SolDrive"
	project := drive + "/demo"
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(drive+"/sibling", []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../sibling", project+"/link"); err != nil {
		t.Fatal(err)
	}
	p := Projects{State: t.TempDir(), Drive: drive}
	ids := []string{home + "a", home + "b"}
	for _, id := range ids {
		box := &Podman{Name: projectKey(id)}
		t.Cleanup(func() {
			if out, e := box.podman(context.Background(), "rm", "-f", "--ignore", box.Name); e != nil {
				t.Error(e, string(out))
			}
		})
	}
	run := func(id, command string) {
		reconnected := Projects{State: p.State, Drive: drive}
		res, err := reconnected.Run(ctx, sandbox.Request{Session: id, Dir: "/work", Command: "set -e\n" + command + "\necho success"})
		if err != nil || res.ExitCode != 0 || !strings.Contains(string(res.Output), "success") {
			t.Fatalf("%s: %v %d %s", id, err, res.ExitCode, res.Output)
		}
	}
	first, second := ids[0], ids[1]
	if _, err := p.Bind(ctx, first, project); err != nil {
		t.Fatal(err)
	}
	run(first, `test "$(pwd)" = /work
test ! -e ../sibling
test ! -e link
test ! -d /run/podman
test ! -e /var/run/docker.sock
test -z "$SSH_AUTH_SOCK"
git --version
echo private >/usr/local/task-marker
echo result >file`)
	if _, err := p.Bind(ctx, second, project); err != nil {
		t.Fatal(err)
	}
	run(second, `grep result file
test ! -e /usr/local/task-marker`)
	run(first, "grep private /usr/local/task-marker")
	if b, e := os.ReadFile(project + "/file"); e != nil || string(b) != "result\n" {
		t.Fatal("missing project output")
	}
	if err := os.Rename(project, project+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(drive, project); err != nil {
		t.Fatal(err)
	}
	if _, e := p.Run(ctx, sandbox.Request{Session: first, Command: "pwd"}); e == nil {
		t.Fatal("followed replacement link")
	}
}

func TestProjectMapping(t *testing.T) {
	p := (&Projects{}).box("task", binding{Dir: "/tmp/project", Identity: "1:2"})
	args := strings.Join(p.CreateArgs(), " ")
	for _, want := range []string{"--user=0:0", "--pull=never", "--cap-drop=all", "--network=none", "--security-opt no-new-privileges", "--memory=2g", "--pids-limit=1024", "-v /tmp/project:/work:rw " + coderImage} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %s: %s", want, args)
		}
	}
	if strings.Contains(args, "--userns") || strings.Count(args, " -v ") != 1 {
		t.Fatal(args)
	}
}
