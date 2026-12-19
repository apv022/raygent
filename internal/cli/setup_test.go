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

func TestSetModelNameKeepsTheRest(t *testing.T) {
	d := t.TempDir()
	f := filepath.Join(d, "config.toml")
	body := "[models.main]\nbase_url = \"https://api.openai.com/v1\"\nmodel = \"gpt-4.1-mini\"\nkey = \"openai\"\n\n[models.cheap]\nbase_url = \"https://x/v1\"\nmodel = \"small\"\n"
	if err := os.WriteFile(f, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := setModelName(f, "main", "gpt-4.1"); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(f)
	if err != nil {
		t.Fatal(err)
	}
	m, _ := cfg.Model("main")
	c, _ := cfg.Model("cheap")
	if m.Model != "gpt-4.1" || m.Key != "openai" || c.Model != "small" {
		t.Fatalf("%+v %+v", m, c)
	}
}

func TestRunnerPlanRebuildFailure(t *testing.T) {
	d := t.TempDir()
	p := config.Paths{AgentDir: filepath.Join(d, "brain"), ConfigDir: filepath.Join(d, "local"), StateDir: filepath.Join(d, "state"), Node: "test"}
	if err := SetupModel(p, "https://example.invalid/v1", "old", "synthetic"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	if ChangeRunnerPlan(t.Context(), p, "gpt-test", func() error {
		calls++
		if calls == 1 {
			return os.ErrPermission
		}
		return nil
	}) {
		t.Fatal("unexpected success")
	}
	if m, source, _ := RunnerMain(p); calls != 2 || m.Model != "old" || source != "shared" {
		t.Fatal("did not roll back Main")
	}
}
