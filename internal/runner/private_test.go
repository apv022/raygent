package runner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/proc/proctest"
)

func TestNoPrivateWorkspace(t *testing.T) {
	a := strings.Join(privateArgs("fixture"), " ")
	for _, bad := range []string{"-v ", "--volume", "--mount", "/work", "--privileged", "--network=host", "--env", "--device"} {
		if strings.Contains(a, bad) {
			t.Fatal(bad)
		}
	}
	for _, need := range []string{"--rm ", "--network=none", "--log-driver=none", "--timeout=20", "--read-only ", "--cap-drop=all", "--pull=never", "--http-proxy=false"} {
		if !strings.Contains(a, need) {
			t.Fatal(need)
		}
	}
}
func TestPrivateWorkspaceLinks(t *testing.T) {
	for _, link := range []string{"Raygent", "Raygent/Workspace"} {
		d := t.TempDir()
		outside := t.TempDir()
		target := filepath.Join(d, link)
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, target); err != nil {
			t.Fatal(err)
		}
		p := Podman{WorkDir: filepath.Join(d, "Raygent", "Workspace")}
		if p.workspace() == nil {
			t.Fatal("accepted redirected mount")
		}
		if files, _ := os.ReadDir(outside); len(files) > 0 {
			t.Fatal("wrote outside workspace")
		}
	}
}

// Opt in with a disposable rootless store containing the normal v1 image.
// Replace only the fixed Python program, so the flags under test are identical.
func TestPrivatePodman(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_PRIVATE") != "1" {
		t.Skip("requires rootless Podman fixture")
	}
	p := Podman{WorkDir: "."}
	if err := p.Status(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{"alpha", "bravo"} {
		args := privateArgs("raygent-private-proof-" + input)
		args[len(args)-1] = `import os,sys,socket,shutil
assert os.listdir('/sys/class/net') == ['lo']
assert not any(os.path.exists(s) for s in ['/work','/run/podman/podman.sock','/var/run/docker.sock','/tmp/alpha','/tmp/bravo','/run/secrets/sol'])
assert not any(k.startswith(('SOL_', 'RAYGENT_')) for k in os.environ)
assert not shutil.which('hello')
s=sys.stdin.read()
assert s in ('alpha','bravo')
print(s)`
		cmd := exec.CommandContext(t.Context(), p.bin(), args...)
		cmd.Stdin = strings.NewReader(input)
		if out, err := cmd.Output(); err != nil || strings.TrimSpace(string(out)) != input {
			t.Fatalf("%v %q", err, out)
		}
	}
	// Leave stdin open so Python is still waiting when the caller cancels.
	name := "raygent-private-proof-cancel-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	args := privateArgs(name)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin(), args...)
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer pipe.Close()
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 40; i++ {
		if b, e := p.podman(t.Context(), "inspect", "--format", "{{.State.Running}}", name); e == nil && strings.TrimSpace(string(b)) == "true" {
			break
		}
		if i == 39 {
			t.Fatal("container did not start")
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	cmd.Wait()
	p.removePrivate(name)
	if _, e := p.podman(t.Context(), "container", "exists", name); !missing(e) {
		t.Fatal("private job remains", e)
	}
}

func TestSolDrivePodmanMount(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_PRIVATE") != "1" {
		t.Skip("requires rootless Podman fixture")
	}
	d := t.TempDir()
	work := filepath.Join(d, "SolDrive", "Raygent", "Workspace")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../AGENT.md", "../secrets.toml", "../../sibling.txt", "allowed.txt"} {
		if err := os.WriteFile(filepath.Join(work, name), []byte("synthetic"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	name := "raygent-mount-" + filepath.Base(d) + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	p := Podman{Name: name, WorkDir: work}
	defer p.removePrivate(name)
	out, code, err := proctest.Run(t, &p, "s", "/work", `set -eu
test "$(cat /work/allowed.txt)" = synthetic
test ! -e /work/../AGENT.md
test ! -e /work/../secrets.toml
test ! -e /work/../../sibling.txt
test ! -e /run/podman/podman.sock
test -z "${SOL_APP_TOKEN:-}"
git --version
python3 -c 'print(6*7)' > /work/result.txt`, false)
	if err != nil || code != 0 {
		t.Fatal(err, out)
	}
	b, err := os.ReadFile(filepath.Join(work, "result.txt"))
	if err != nil || string(b) != "42\n" {
		t.Fatal(err, string(b))
	}
}
