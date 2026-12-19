package runner

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// The networked v2 box uses pasta; its read-only view stays offline.
func TestWorkboxV2NetworkPodman(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CHAT_PODMAN") != "1" {
		t.Skip("opt-in: rootless Podman with pasta and a cached Workbox image")
	}
	p, _ := testLayout(t)
	p.Network = true
	p.Name = fmt.Sprintf("raygent-v2-net-test-%d", time.Now().UnixNano())
	t.Cleanup(func() { p.podman(context.Background(), "rm", "-f", "--ignore", p.Name, p.Name+"-read") })
	ctx := t.Context()
	r, err := p.Run(ctx, Job{Language: "sh", Script: "test -e /work/Raygent/Workspace && echo rw-ok"})
	if err != nil || !strings.Contains(r.Output, "rw-ok") {
		t.Fatalf("%v %+v", err, r)
	}
	r, err = p.Run(ctx, Job{Language: "sh", Script: "ls /work >/dev/null && echo read-ok", ReadOnly: true})
	if err != nil || !strings.Contains(r.Output, "read-ok") {
		t.Fatalf("%v %+v", err, r)
	}
	for name, want := range map[string]string{p.Name: "pasta", p.Name + "-read": "none"} {
		out, err := p.podman(ctx, "inspect", "--format", "{{.HostConfig.NetworkMode}}", name)
		if err != nil || strings.TrimSpace(string(out)) != want {
			t.Errorf("%s network %q %v", name, out, err)
		}
	}
}
