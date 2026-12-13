package runner

import (
	"context"
	"errors"
	"strings"
	"testing"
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
