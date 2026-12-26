package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func load(t *testing.T, body string) (*Config, error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return Load(p)
}

func TestLoadAndFallback(t *testing.T) {
	c, err := load(t, `
[models.main]
base_url = "https://api.example.com/v1"
model = "big"
key = "example"

[prices.big]
input = 1.0
output = 4.0
`)
	if err != nil {
		t.Fatal(err)
	}
	m, err := c.Model(RoleCompaction)
	if err != nil || m.Model != "big" {
		t.Fatalf("compaction should fall back to main, got %+v, %v", m, err)
	}
	if !m.WantsStreamUsage() {
		t.Fatal("stream usage should default to on")
	}
	if c.Limits.MaxIterations != DefaultLimits.MaxIterations {
		t.Fatal("default limits not applied")
	}
	if p, ok := c.Price("big"); !ok || p.Output != 4.0 {
		t.Fatalf("price = %+v, %v", p, ok)
	}
}

func TestRejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":   "[models.main]\nbase_url = \"https://x/v1\"\nmodel = \"m\"\nmodle = \"typo\"\n",
		"unknown role":  "[models.fancy]\nbase_url = \"https://x/v1\"\nmodel = \"m\"\n",
		"plain http":    "[models.main]\nbase_url = \"http://example.com/v1\"\nmodel = \"m\"\n",
		"no model":      "[models.main]\nbase_url = \"https://x/v1\"\n",
		"relative hand": "[hand]\nsol = \"code/sol\"\n",
	}
	for name, body := range cases {
		if _, err := load(t, body); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestLoopbackHTTPAllowed(t *testing.T) {
	if _, err := load(t, "[models.main]\nbase_url = \"http://127.0.0.1:8080/v1\"\nmodel = \"m\"\n"); err != nil {
		t.Fatal(err)
	}
}

func TestMissingFileMentionsInit(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "config.toml"))
	if err == nil || !strings.Contains(err.Error(), "raygent init") {
		t.Fatalf("got %v", err)
	}
}

func TestResolvePaths(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("RAYGENT_AGENT_DIR", filepath.Join(dir, "agent"))
	t.Setenv("RAYGENT_CONFIG_DIR", filepath.Join(dir, "cfg"))
	t.Setenv("RAYGENT_SECRETS", "")
	t.Setenv("RAYGENT_NODE", "desktop")
	p, err := ResolvePaths(Paths{})
	if err != nil {
		t.Fatal(err)
	}
	if p.Secrets != filepath.Join(dir, "cfg", "secrets.toml") || p.Node != "desktop" {
		t.Fatalf("got %+v", p)
	}
	t.Setenv("RAYGENT_NODE", "Bad Name")
	if _, err := ResolvePaths(Paths{}); err == nil {
		t.Fatal("expected an invalid node name error")
	}
}

func TestChatGPTProvider(t *testing.T) {
	c, err := load(t, "[models.main]\nprovider = \"chatgpt\"\nmodel = \"gpt-x\"\n")
	if err != nil {
		t.Fatal(err)
	}
	if m, _ := c.Model(RoleMain); m.BaseURL != "https://api.openai.com/v1" {
		t.Fatalf("base_url default: %q", m.BaseURL)
	}
	if got := strings.Join(c.ProviderHosts(), ","); got != "api.openai.com,auth.openai.com" {
		t.Fatalf("fetch floor hosts: %s", got)
	}
	for name, body := range map[string]string{
		"key":             "[models.main]\nprovider = \"chatgpt\"\nmodel = \"m\"\nkey = \"openai\"\n",
		"unknown":         "[models.main]\nprovider = \"other\"\nbase_url = \"https://x/v1\"\nmodel = \"m\"\n",
		"http issuer":     "[models.main]\nprovider = \"chatgpt\"\nmodel = \"m\"\nissuer = \"http://example.com\"\n",
		"no base_url key": "[models.main]\nmodel = \"m\"\n",
	} {
		if _, err := load(t, body); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

// Under Sol, settings come from the app's data (where the bundled copy kept them), unless an
// earlier installed Raygent already has its own folder and the app data has none.
func TestConfigDirUnderSol(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("RAYGENT_CONFIG_DIR", "")
	t.Setenv("RAYGENT_NODE", "n")
	data := filepath.Join(home, "sol", "appdata", "raygent")
	t.Setenv("SOL_APP_DATA", data)
	p, err := ResolvePaths(Paths{})
	if err != nil || p.ConfigDir != filepath.Join(data, "config") {
		t.Fatalf("fresh: %s %v", p.ConfigDir, err)
	}
	own := filepath.Join(home, ".config", "raygent")
	_ = os.MkdirAll(own, 0o700)
	if p, _ = ResolvePaths(Paths{}); p.ConfigDir != own {
		t.Fatalf("an installed Raygent's own folder: %s", p.ConfigDir)
	}
	_ = os.MkdirAll(filepath.Join(data, "config"), 0o700) // the bundled copy's settings
	if p, _ = ResolvePaths(Paths{}); p.ConfigDir != filepath.Join(data, "config") || p.Secrets != filepath.Join(data, "config", "secrets.toml") {
		t.Fatalf("bundled settings: %s %s", p.ConfigDir, p.Secrets)
	}
}

func TestNetworkOmittedVersusDisabled(t *testing.T) {
	for _, v := range []string{"", "false", "true"} {
		f := t.TempDir() + "/config.toml"
		body := "[runner]\n"
		if v != "" {
			body += "network = " + v + "\n"
		}
		if err := os.WriteFile(f, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(f)
		if err != nil || cfg.Runner.NetworkSet != (v != "") || cfg.Runner.Network != (v == "true") {
			t.Fatal(v, cfg, err)
		}
	}
}

func TestMCPServers(t *testing.T) {
	write := func(text string) error {
		p := filepath.Join(t.TempDir(), "config.toml")
		if err := os.WriteFile(p, []byte("[models.main]\nbase_url = \"https://example.org/v1\"\nmodel = \"m\"\n"+text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := Load(p)
		return err
	}
	for _, good := range []string{"", "[mcp.notes]\ncommand = \"notes-mcp\"\nargs = [\"--stdio\"]\nenv = { NOTES_TOKEN = \"notes\" }\n", "[mcp.web]\nurl = \"https://mcp.example.org/x\"\nkey = \"web\"\noff = true\n", "[mcp.dev]\nurl = \"http://127.0.0.1:8080/mcp\"\n"} {
		if err := write(good); err != nil {
			t.Error(good, err)
		}
	}
	for _, bad := range []string{"[mcp.x]\n", "[mcp.x]\ncommand = \"a\"\nurl = \"https://b.example\"\n", "[mcp.x]\nurl = \"http://b.example\"\n", "[mcp.x]\nurl = \"https://u:p@b.example\"\n", "[mcp.X]\ncommand = \"a\"\n", "[mcp.x]\ncommand = \"a\"\ntoken = \"raw\"\n"} {
		if err := write(bad); err == nil {
			t.Error("accepted", bad)
		}
	}
}
