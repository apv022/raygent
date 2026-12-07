package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/secrets"
)

func TestSetupModel(t *testing.T) {
	d := t.TempDir()
	p := config.Paths{AgentDir: filepath.Join(d, "agent"), ConfigDir: filepath.Join(d, "cfg"), Secrets: filepath.Join(d, "cfg", "secrets.toml"), Node: "n"}
	if err := SetupModel(p, "https://openrouter.ai/api/v1", "a/b:free", "sk-or-123"); err != nil {
		t.Fatal(err)
	}
	// Again, with a different model and no key: replaces the table, keeps the key.
	if err := SetupModel(p, "https://openrouter.ai/api/v1", "c/d", ""); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(filepath.Join(p.AgentDir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := cfg.Model(config.RoleMain)
	if err != nil || m.Model != "c/d" || m.Key != "main" || m.BaseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("%+v %v", m, err)
	}
	b, _ := os.ReadFile(filepath.Join(p.AgentDir, "config.toml"))
	if strings.Count(string(b), "\n[models.main]") != 1 || !strings.Contains(string(b), "[limits]") {
		t.Fatalf("config:\n%s", b)
	}
	s, err := secrets.Load(p.Secrets)
	if err != nil {
		t.Fatal(err)
	}
	if k, _ := s.Key("main"); k != "sk-or-123" {
		t.Fatalf("key %q", k)
	}
	if err := SetupModel(p, "ftp://x", "m", ""); err == nil {
		t.Fatal("accepted a non-http endpoint")
	}
}
