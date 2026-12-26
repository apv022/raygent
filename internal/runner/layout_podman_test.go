package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/proc/proctest"
)

// only is one box, always the same.
type only struct{ b proc.Box }

func (o only) Box(context.Context, string) (proc.Box, error) { return o.b, nil }

// Both Chat views must stay offline, regardless of Coder defaults.
func TestWorkboxV2OfflinePodman(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CHAT_PODMAN") != "1" {
		t.Skip("opt-in: rootless Podman with a cached Workbox image")
	}
	p, _ := testLayout(t)

	p.Name = fmt.Sprintf("raygent-v2-net-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { p.podman(context.Background(), "rm", "-f", "--ignore", p.Name, p.Name+"-read") })
	ctx := t.Context()
	out, _, err := proctest.Run(t, p, "s", "/scratch", "test -e /work/Raygent/Workspace && echo rw-ok", false)
	if err != nil || out != "rw-ok\n" {
		t.Fatalf("%v %s", err, out)
	}
	view, err := p.View(ctx, "s")
	if err != nil {
		t.Fatal(err)
	}
	out, _, err = proctest.Run(t, only{view}, "s", "/work", "ls /work >/dev/null && echo read-ok; touch /work/x 2>/dev/null || echo cannot", false)
	if err != nil || out != "read-ok\ncannot\n" {
		t.Fatalf("%v %s", err, out)
	}
	for name, want := range map[string]string{p.Name: "none", p.Name + "-read": "none"} {
		out, err := p.podman(ctx, "inspect", "--format", "{{.HostConfig.NetworkMode}}", name)
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%s network %q %v", name, out, err)
		}
	}
}
