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
	if e != "exec -i --workdir /work/.raygent-jobs/j1 raygent-workbox-v1 python3 main.py" {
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

// The exact podman arguments: one mount (the Workspace), no network, limited capabilities, nothing of
// the owner's home, vault, tokens or Raygent's brain.
func TestExactWorkboxArgs(t *testing.T) {
	p := &Podman{Bin: "podman", WorkDir: "/home/x/SolDrive/Raygent/Workspace"}
	want := []string{"create", "--name", "raygent-workbox-v1", "--label", "app=raygent-workbox",
		"--network=none", "--http-proxy=false", "--cap-drop=all", "--security-opt", "no-new-privileges",
		"--pids-limit=1024", "--memory=2g", "--pull=never", "--user=0:0", "--cap-add=CHOWN,DAC_OVERRIDE,FOWNER,SETUID,SETGID",
		"--env", "HOME=/work/.home", "--workdir", "/work",
		"-v", "/home/x/SolDrive/Raygent/Workspace:/work:rw,Z",
		DefaultImage, "sleep", "infinity"}
	if got := p.CreateArgs(); strings.Join(got, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("create args:\n got %q\nwant %q", got, want)
	}
	if got := strings.Join(p.ExecArgs(".raygent-jobs/j1", Job{Language: "sh", Project: "wave-demo"}), " "); got !=
		"exec -i --workdir /work/wave-demo raygent-workbox-v1 sh /work/.raygent-jobs/j1/main.sh" {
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
	want := []string{"run", "--rm", "--name", "raygent-workbox-v1-preview-8123", "--label", "app=raygent-preview",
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

func TestManagedWorkboxUpgradeAndReuse(t *testing.T) {
	d := t.TempDir()
	p := &Podman{WorkDir: filepath.Join(d, "work"), Bin: filepath.Join(d, "podman"), Env: []string{"FIXTURE=" + d}}
	script := `#!/bin/sh
set -eu
cd "$FIXTURE"
echo "$1" >>calls
case "$1 $2" in
 "info --format") echo true;;
 "container exists") [ "$3" = raygent-workbox ] || [ -f created ];;
 "container inspect")
 if [ "$3" = --format ]; then echo "${OLD:-docker.io/library/python:3.13-slim}"; else
 echo '[{"ImageName":"localhost/raygent-workbox:v1","Config":{"Labels":{"app":"raygent-workbox"}},"HostConfig":{"NetworkMode":"'${NET:-none}'"},"Mounts":[{"Source":"'$FIXTURE'/work","Destination":"/work"}]}]'
 fi;;
 "image exists") exit 1;;
 "build --http-proxy=false") test -s "$5/Containerfile";;
 "create --name") touch created;;
 "start "*|"exec "*) exit 0;;
 *) exit 99;;
esac`
	if err := os.WriteFile(p.Bin, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p.Env = append(p.Env, "OLD=custom")
	if !errors.Is(p.ensureLocked(ctx), ErrUnavailable) {
		t.Fatal("silently replaced custom image")
	}
	p.Env = p.Env[:1]
	for i := 0; i < 2; i++ {
		if err := p.ensureLocked(ctx); err != nil {
			t.Fatal(err)
		}
	}
	p.Env = append(p.Env, "NET=host")
	if !errors.Is(p.ensureLocked(ctx), ErrUnavailable) {
		t.Fatal("accepted host networking")
	}
	calls, _ := os.ReadFile(filepath.Join(d, "calls"))
	if strings.Count(string(calls), "build\n") != 1 || strings.Count(string(calls), "create\n") != 1 || strings.Count(string(calls), "start\n") != 2 {
		t.Fatal(string(calls))
	}
}

// A multi-ID rootless runc installation can accept create but reject the
// extra keep-id mapping on start. Simulate that failure without relying on
// the developer machine's subordinate UID allocation or Podman settings.
func TestManagedMappingUpgrade(t *testing.T) {
	const fixture = `#!/bin/sh
set -eu
cd "$FIXTURE"
echo "$*" >>calls
case "$1 $2" in
 "info --format") echo true;;
 "container exists")
   case "$3" in
     raygent-workbox) exit 1;;
     raygent-workbox-v1) exit 0;;
     raygent-workbox-v1-rootless) test -f created;;
     *) exit 98;;
   esac;;
 "container inspect")
   flags='["--userns=keep-id:uid=0,gid=0","--user=0:0"]'
   if [ "$3" = raygent-workbox-v1-rootless ]; then flags='["--user=0:0"]'; fi
   printf '[{"ImageName":"localhost/raygent-workbox:v1","Config":{"Labels":{"app":"raygent-workbox"},"CreateCommand":%s},"State":{"Status":"%s","StartedAt":"%s"},"HostConfig":{"NetworkMode":"none"},"Mounts":[{"Source":"%s/work","Destination":"/work"}]}]' "$flags" "$STATUS" "$STARTED" "$FIXTURE";;
 "image exists") exit 0;;
 "create --name")
   test "$3" = raygent-workbox-v1-rootless
   case "$*" in *--userns*) exit 99;; esac
   touch created;;
 "start raygent-workbox-v1")
   if [ "$STATUS" = created ]; then echo 'runc: uid_map: Invalid argument' >&2; exit 126; fi;;
 "start raygent-workbox-v1-rootless"|"exec "*) exit 0;;
 *) exit 99;;
esac`
	for _, tc := range []struct {
		status, started, expected string
		fail                      bool
	}{
		{"created", "0001-01-01T00:00:00Z", "raygent-workbox-v1-rootless", false},
		{"exited", "2026-01-01T00:00:00Z", "raygent-workbox-v1", false},
		{"created", "2026-01-01T00:00:00Z", "raygent-workbox-v1", true},
	} {
		t.Run(tc.status+"-"+tc.started, func(t *testing.T) {
			d := t.TempDir()
			bin := filepath.Join(d, "podman")
			if err := os.WriteFile(bin, []byte(fixture), 0700); err != nil {
				t.Fatal(err)
			}
			for range 2 {
				p := Podman{WorkDir: filepath.Join(d, "work"), Bin: bin, Env: []string{"FIXTURE=" + d, "STATUS=" + tc.status, "STARTED=" + tc.started}}
				_, err := p.Run(t.Context(), Job{Language: "sh", Script: "exit 0"})
				if (err != nil) != tc.fail || p.name() != tc.expected {
					t.Fatalf("box=%s err=%v", p.name(), err)
				}
				if tc.fail && !strings.Contains(err.Error(), "uid_map") {
					t.Fatal(err)
				}
			}
			b, err := os.ReadFile(filepath.Join(d, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			calls := string(b)
			wantCreates := 0
			if tc.expected == "raygent-workbox-v1-rootless" {
				wantCreates = 1
			}
			if strings.Count(calls, "create --name") != wantCreates || strings.Count(calls, "start "+tc.expected+"\n") != 2 || strings.Contains(calls, "rm ") || strings.Contains(calls, "rename ") || tc.fail && strings.Contains(calls, "exec ") {
				t.Fatal(calls)
			}
		})
	}
}

// Narrowing access on a host without Podman succeeds: nothing can be running there.
func TestStopWithoutPodman(t *testing.T) {
	for _, bin := range []string{"/nonexistent/podman", "no-such-podman-here"} {
		if err := (&Podman{Bin: bin, WorkDir: t.TempDir()}).Stop(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if err := (&Podman{Bin: "/bin/false", WorkDir: t.TempDir()}).Stop(context.Background()); err == nil {
		t.Fatal("a Podman that does not answer must not count as stopped")
	}
}
