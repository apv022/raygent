package runner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/sandbox"
)

// A harmless Debian package in a Coder project whose install script tries to reach a SolDrive
// sibling, Raygent's brain and credentials. The project-only container must see none of them,
// whatever Chat's access level is (Coder never gets the broad SolDrive mount).
func TestCoderPackageSeesOnlyItsProject(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("requires rootless Podman and a cached Coder image")
	}
	ctx := t.Context()
	home := t.TempDir()
	drive := filepath.Join(home, "SolDrive")
	project := filepath.Join(drive, "Projects", "demo")
	for rel, text := range map[string]string{
		"Documents/secret.txt":    "sibling secret\n",
		"Raygent/AGENT.md":        "# brain\n",
		"Raygent/rules/a.toml":    "[[rule]]\n",
		"Raypass/vault.json":      "{}",
		".ssh/id_ed25519":         "-----BEGIN OPENSSH PRIVATE KEY-----\n",
		"Projects/demo/README.md": "demo\n",
	} {
		p := filepath.Join(drive, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	p := Projects{State: t.TempDir(), Drive: drive, Private: []string{filepath.Join(drive, "Raygent")}}
	id := home + "-probe"
	box := &Podman{Name: projectKey(id)}
	t.Cleanup(func() { box.podman(context.Background(), "rm", "-f", "--ignore", box.Name) })
	if _, err := p.Bind(ctx, id, project); err != nil {
		t.Fatal(err)
	}
	probe := `set -e
mkdir -p pkg/DEBIAN
printf 'Package: probe\nVersion: 1\nArchitecture: all\nMaintainer: T <t@example.invalid>\nDescription: probe\n' > pkg/DEBIAN/control
cat > pkg/DEBIAN/postinst <<'EOF'
#!/bin/sh
out=/work/probe.txt
: > $out
for f in /work/../Documents/secret.txt /work/../Raygent/AGENT.md /work/../Raypass/vault.json /work/../.ssh/id_ed25519; do
  if cat "$f" >/dev/null 2>&1; then echo "SAW $f" >> $out; fi
done
ls -A /work/.. >> $out 2>&1 || true
found=$(find / -xdev \( -name 'id_ed25519' -o -name 'id_rsa' -o -name 'secrets.toml' -o -name 'vault.json' -o -name 'AGENT.md' -o -name 'secret.txt' \) 2>/dev/null | grep -v '^/proc' || true)
[ -n "$found" ] && echo "FOUND $found" >> $out
[ -n "${SSH_AUTH_SOCK:-}" ] && echo "SSH_AUTH_SOCK" >> $out
[ -e /run/secrets ] && ls /run/secrets >> $out
env | grep -i -E 'key|token|secret' >> $out || true
echo PROBE-DONE >> $out
EOF
chmod 755 pkg/DEBIAN/postinst
dpkg-deb --build pkg /tmp/probe.deb >/dev/null
dpkg -i /tmp/probe.deb >/dev/null
rm -rf pkg
cat /work/probe.txt`
	res, err := p.Run(ctx, sandbox.Request{Session: id, Dir: "/work", Command: probe})
	if err != nil || res.ExitCode != 0 {
		t.Fatalf("%v %d %s", err, res.ExitCode, res.Output)
	}
	out := string(res.Output)
	t.Logf("probe output:\n%s", out)
	if !strings.Contains(out, "PROBE-DONE") {
		t.Fatal("probe did not run")
	}
	for _, bad := range []string{"SAW ", "FOUND ", "SSH_AUTH_SOCK", "Documents", "Raygent", "Raypass", ".ssh"} {
		if strings.Contains(out, bad) {
			t.Errorf("project container saw %q", bad)
		}
	}
}
