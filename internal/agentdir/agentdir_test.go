package agentdir

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/secrets"
)

func TestInitIsIdempotentAndValid(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "agent")
	created, err := Init(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(created) == 0 {
		t.Fatal("nothing created")
	}
	for _, p := range []string{"AGENT.md", "config.toml", "rules/default.toml", "rules/tests.toml", "workspace/.outputs"} {
		if _, err := os.Stat(filepath.Join(dir, p)); err != nil {
			t.Errorf("missing %s: %v", p, err)
		}
	}
	// The starter config must load as is.
	if _, err := config.Load(filepath.Join(dir, "config.toml")); err != nil {
		t.Fatalf("starter config does not load: %v", err)
	}
	// A second run changes nothing and keeps edits.
	agentMD := filepath.Join(dir, "AGENT.md")
	if err := os.WriteFile(agentMD, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	again, err := Init(dir)
	if err != nil || len(again) != 0 {
		t.Fatalf("second Init created %v, %v", again, err)
	}
	if b, _ := os.ReadFile(agentMD); string(b) != "mine" {
		t.Fatal("Init overwrote an existing file")
	}
}

func TestInitSecrets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "cfg", "secrets.toml")
	made, err := InitSecrets(p)
	if err != nil || !made {
		t.Fatalf("InitSecrets = %v, %v", made, err)
	}
	if _, err := secrets.Load(p); err != nil {
		t.Fatalf("starter secrets file does not load: %v", err)
	}
	if made, _ := InitSecrets(p); made {
		t.Fatal("second InitSecrets should not create the file again")
	}
}
