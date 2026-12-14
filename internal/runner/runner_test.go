package runner

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/preview"
)

func TestWorkboxIsPersistentOfflineAndMountsOnlyItsFolder(t *testing.T) {
	p := &Podman{Bin: "podman", WorkDir: "/home/x/SolDrive/Raygent/Workspace"}
	a := strings.Join(p.CreateArgs(), " ")
	for _, want := range []string{"create --name raygent-workbox", "--network=none", "--cap-drop=all", "no-new-privileges",
		"-v /home/x/SolDrive/Raygent/Workspace:/work:rw,Z", DefaultImage + " sleep infinity"} {
		if !strings.Contains(a, want) {
			t.Errorf("missing %q in %s", want, a)
		}
	}
	for _, bad := range []string{"--rm", "--privileged", "--network=host", "/run/secrets", "memory:", "skills", "rules"} {
		if strings.Contains(a, bad) {
			t.Errorf("create has %q: %s", bad, a)
		}
	}
	if strings.Count(a, " -v ") != 1 {
		t.Errorf("more than one mount: %s", a)
	}
	e := strings.Join(p.ExecArgs(".raygent-jobs/j1", Job{}), " ")
	if e != "exec -i --workdir /work/.raygent-jobs/j1 raygent-workbox python3 main.py" {
		t.Errorf("exec: %s", e)
	}
	p.Network = true
	if !strings.Contains(strings.Join(p.CreateArgs(), " "), "--network=pasta") {
		t.Error("network on")
	}
}

func TestMissingPodmanFailsAndRunsNothing(t *testing.T) {
	dir := t.TempDir()
	p := &Podman{Bin: "/nonexistent/podman", WorkDir: dir}
	if err := p.Status(context.Background()); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("status: %v", err)
	}
	if _, err := p.Run(context.Background(), Job{Script: "open('/tmp/x','w')"}); !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "nothing was run") {
		t.Fatalf("run: %v", err)
	}
	if p2 := (&Podman{Bin: "/bin/true"}); p2.Status(context.Background()) == nil {
		t.Fatal("a workbox without a work directory is available")
	}
}

// The exact podman arguments: one mount (the Workspace), no network, no capabilities, nothing of
// the owner's home, vault, tokens or Raygent's brain.
func TestExactWorkboxArgs(t *testing.T) {
	p := &Podman{Bin: "podman", WorkDir: "/home/x/SolDrive/Raygent/Workspace"}
	want := []string{"create", "--name", "raygent-workbox", "--label", "app=raygent-workbox",
		"--network=none", "--cap-drop=all", "--security-opt", "no-new-privileges",
		"--pids-limit=1024", "--memory=2g", "--userns=keep-id",
		"--env", "HOME=/work/.home", "--workdir", "/work",
		"-v", "/home/x/SolDrive/Raygent/Workspace:/work:rw,Z",
		DefaultImage, "sleep", "infinity"}
	if got := p.CreateArgs(); strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("create args:\n got %q\nwant %q", got, want)
	}
	if got := strings.Join(p.ExecArgs(".raygent-jobs/j1", Job{Language: "sh", Project: "wave-demo"}), " "); got !=
		"exec -i --workdir /work/wave-demo raygent-workbox sh /work/.raygent-jobs/j1/main.sh" {
		t.Fatalf("project exec: %s", got)
	}
}

func TestProjectNamesAreContained(t *testing.T) {
	for _, bad := range []string{"..", "../x", "a/../b", ".raygent-jobs", ".home", "a/.hidden", "a b", "a/b/c/d/e"} {
		if _, err := cleanProject(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if p, err := cleanProject("/wave-demo/ui/"); err != nil || p != "wave-demo/ui" {
		t.Errorf("good project: %q %v", p, err)
	}
	// An absolute path is not an escape: leading slashes are trimmed to a path under /work.
	if p, _ := cleanProject("/etc"); p != "etc" {
		t.Errorf("abs: %q", p)
	}
}

func TestProjectRefusesLinksAndFailsClosedBeforeCreatingAnything(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	p := &Podman{Bin: "podman", WorkDir: dir}
	if err := os.Symlink(outside, filepath.Join(dir, "evil")); err != nil {
		t.Fatal(err)
	}
	if err := p.makeProject("evil/x"); err == nil {
		t.Fatal("a symlinked project folder was followed")
	}
	if _, err := os.Stat(filepath.Join(outside, "x")); err == nil {
		t.Fatal("created outside the workspace")
	}
	if err := p.makeProject("ok/sub"); err != nil {
		t.Fatal(err)
	}
	// With Podman unusable the job fails closed and the project folder is not even created.
	q := &Podman{Bin: "/nonexistent/podman", WorkDir: t.TempDir()}
	if _, err := q.Run(context.Background(), Job{Language: "sh", Script: "ls", Project: "demo"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("run: %v", err)
	}
	if _, err := os.Stat(filepath.Join(q.WorkDir, "demo")); err == nil {
		t.Fatal("project folder created although nothing could run")
	}
}

func TestPreviewContainerArgsAndFailClosed(t *testing.T) {
	p := &Podman{Bin: "podman", WorkDir: "/home/x/SolDrive/Raygent/Workspace"}
	got := p.PreviewArgs(preview.Spec{Port: 8123, Command: []string{"python3", "-m", "http.server", "8123", "--bind", "0.0.0.0"}}, "wave-demo")
	want := []string{"run", "--rm", "--name", "raygent-workbox-preview-8123", "--label", "app=raygent-preview",
		"--network=pasta", "-p", "127.0.0.1:8123:8123",
		"--cap-drop=all", "--security-opt", "no-new-privileges",
		"--pids-limit=512", "--memory=1g", "--userns=keep-id",
		"--env", "HOME=/tmp", "--workdir", "/work/wave-demo",
		"-v", "/home/x/SolDrive/Raygent/Workspace:/work:ro,Z", DefaultImage,
		"python3", "-m", "http.server", "8123", "--bind", "0.0.0.0"}
	if strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("preview args:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(strings.Join(got, " "), "0.0.0.0:8123:") || strings.Count(strings.Join(got, " "), " -p ") != 1 {
		t.Fatal("the published port must be loopback only")
	}
	// Off by default.
	if _, err := p.LaunchPreview(context.Background(), preview.Spec{Port: 8123, Command: []string{"x"}}); !errors.Is(err, ErrPreviewOff) {
		t.Fatalf("off: %v", err)
	}
	// On, but Podman can't run here: unavailable, and nothing is created.
	q := &Podman{Bin: "/nonexistent/podman", WorkDir: t.TempDir(), Preview: true}
	if _, err := q.LaunchPreview(context.Background(), preview.Spec{Port: 8123, Dir: "demo", Command: []string{"x"}}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no podman: %v", err)
	}
	if _, err := os.Stat(filepath.Join(q.WorkDir, "demo")); err == nil {
		t.Fatal("project folder created")
	}
}
