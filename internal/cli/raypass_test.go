package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/config"
)

// fakeSol is a stand-in for the sol command: it answers raypass.list and raypass.get and
// records raypass.add, reading its arguments from stdin as sol does.
const fakeSol = `#!/bin/sh
args=$(cat)
case "$2" in
raypass.list) echo '[{"id":"it1","name":"Raygent main key (api.openai.com)"}]' ;;
raypass.get) echo '{"result":{"id":"it1","pass":"sk-from-raypass"}}' ;;
raypass.add) echo "$args" > "$FAKESOL_LOG"; echo '{"id":"it1"}' ;;
*) echo "no such action" >&2; exit 1 ;;
esac
`

func TestKeysInRaypass(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "sol")
	if err := os.WriteFile(bin, []byte(fakeSol), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	t.Setenv("FAKESOL_LOG", filepath.Join(d, "add.json"))
	raypassMu.Lock()
	raypassCache = map[string]string{}
	raypassMu.Unlock()

	p := config.Paths{AgentDir: filepath.Join(d, "agent"), ConfigDir: filepath.Join(d, "cfg"), Secrets: filepath.Join(d, "cfg", "secrets.toml"), Node: "n"}
	if err := SetupRoleRaypass(context.Background(), p, "main", "https://api.openai.com/v1", "gpt-4.1-mini", "sk-secret"); err != nil {
		t.Fatal(err)
	}
	added, _ := os.ReadFile(filepath.Join(d, "add.json"))
	if !strings.Contains(string(added), `"pass":"sk-secret"`) {
		t.Fatalf("raypass.add got %s", added)
	}
	// The key is not on disk here; config.toml refers to Raypass.
	if b, _ := os.ReadFile(p.Secrets); strings.Contains(string(b), "sk-secret") {
		t.Fatal("the key was written to the secrets file")
	}
	cfg, err := config.Load(filepath.Join(p.AgentDir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := cfg.Model("main")
	if m.Key != "raypass:Raygent main key (api.openai.com)" {
		t.Fatalf("key ref %q", m.Key)
	}
	// Another device: nothing cached, the key comes from Raypass.
	raypassMu.Lock()
	raypassCache = map[string]string{}
	raypassMu.Unlock()
	l, err := load(globals{paths: p}, Env{Stderr: os.Stderr})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := l.client("main")
	if err != nil || c.APIKey != "sk-from-raypass" {
		t.Fatalf("key %q %v", c.APIKey, err)
	}
	if got := l.red.String("token sk-from-raypass here"); strings.Contains(got, "sk-from-raypass") {
		t.Fatalf("not redacted: %s", got)
	}
}
