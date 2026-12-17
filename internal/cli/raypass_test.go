package cli

import (
	"context"
	"encoding/json"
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
--help) echo "$3.list read"; echo "$3.get read"; echo "$3.add write" ;;
solcrypt.list) if [ ! -f "$FAKESOL_LOG" ]; then echo "[]"; exit; fi; echo '[{"id":"it1","name":"Raygent main key (api.openai.com)"}]' ;;
solcrypt.get) echo '{"result":{"id":"it1","pass":"sk-from-raypass"}}' ;;
solcrypt.add) echo "$args" > "$FAKESOL_LOG"; echo '{"id":"it1"}' ;;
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
	if m.Key != "solcrypt:Raygent main key (api.openai.com)" {
		t.Fatalf("key ref %q", m.Key)
	}
	// Another device: nothing cached, the key comes from Raypass.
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

// A model-only save with an empty key field keeps the Raypass reference (same endpoint), and
// after a restart the call carries the key from Raypass. A changed endpoint needs the key
// again; the saved one is never sent there.
func TestModelOnlySaveKeepsRaypassReference(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "sol")
	if err := os.WriteFile(bin, []byte(fakeSol), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	t.Setenv("FAKESOL_LOG", filepath.Join(d, "add.json"))
	p := config.Paths{AgentDir: filepath.Join(d, "agent"), ConfigDir: filepath.Join(d, "cfg"), Secrets: filepath.Join(d, "cfg", "secrets.toml"), Node: "n"}
	const ep = "https://api.openai.com/v1"
	if err := SetupRoleRaypass(context.Background(), p, "main", ep, "gpt-4.1-mini", "sk-secret"); err != nil {
		t.Fatal(err)
	}
	const ref = "solcrypt:Raygent main key (api.openai.com)"
	keyOf := func() string {
		cfg, err := config.Load(filepath.Join(p.AgentDir, "config.toml"))
		if err != nil {
			t.Fatal(err)
		}
		m, _ := cfg.Model("main")
		return m.Key
	}
	// The Settings form sends the endpoint and model with the key field empty.
	if err := SetupRole(p, "main", ep+"/", "gpt-6-luna", ""); err != nil {
		t.Fatal(err)
	}
	if k := keyOf(); k != ref {
		t.Fatalf("after a model-only save the key is %q, want %q", k, ref)
	}
	l, err := load(globals{paths: p}, Env{Stderr: os.Stderr})
	if err != nil {
		t.Fatal(err)
	}
	c, m, err := l.client("main")
	if err != nil || c.APIKey != "sk-from-raypass" || m.Model != "gpt-6-luna" {
		t.Fatalf("after restart: key %q model %q %v", c.APIKey, m.Model, err)
	}
	// Another endpoint with no key typed: refused, config unchanged.
	err = SetupRole(p, "main", "https://openrouter.ai/api/v1", "some/model", "")
	if err == nil || !strings.Contains(err.Error(), "type the API key for the new endpoint") {
		t.Fatalf("changed endpoint: %v", err)
	}
	if k := keyOf(); k != ref {
		t.Fatalf("a refused save changed the key to %q", k)
	}
	// The cheap role on another endpoint gets no key of main's.
	if err := SetupRole(p, "cheap", "http://127.0.0.1:9/v1", "local", ""); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(filepath.Join(p.AgentDir, "config.toml"))
	if cm := cfg.Models["cheap"]; cm.Key != "" {
		t.Fatalf("cheap on another endpoint got main's key %q", cm.Key)
	}
}

// A locked Raypass fails the call with what to do; no request goes out without the key.
func TestLockedRaypassFailsWithoutAKeylessRequest(t *testing.T) {
	d := t.TempDir()
	bin := filepath.Join(d, "sol")
	locked := "#!/bin/sh\ncat >/dev/null\ncase \"$2\" in\n--help) echo solcrypt.list read; echo solcrypt.get read ;;\nsolcrypt.list) echo '[{\"id\":\"it1\",\"name\":\"k\"}]' ;;\n*) echo 'sol: unavailable: raypass is locked' >&2; exit 1 ;;\nesac\n"
	if err := os.WriteFile(bin, []byte(locked), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	p := config.Paths{AgentDir: filepath.Join(d, "agent"), ConfigDir: filepath.Join(d, "cfg"), Secrets: filepath.Join(d, "cfg", "secrets.toml"), Node: "n"}
	if err := SetupRole(p, "main", "https://api.openai.com/v1", "m", ""); err != nil {
		t.Fatal(err)
	}
	f := filepath.Join(p.AgentDir, "config.toml")
	b, _ := os.ReadFile(f)
	if err := os.WriteFile(f, []byte(strings.Replace(string(b), `model = "m"`, `model = "m"`+"\nkey = \"raypass:k\"", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := load(globals{paths: p}, Env{Stderr: os.Stderr})
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := l.client("main")
	if err == nil || c != nil || !strings.Contains(err.Error(), "unlock SolCrypt") {
		t.Fatalf("locked vault: client %v, err %v", c, err)
	}
}

func TestVaultTransitionNoReplay(t *testing.T) {
	old, call := vaultActions, solCall
	defer func() { vaultActions = old; solCall = call }()
	for _, provider := range []string{"raypass", "solcrypt"} {
		vaultActions = func(_ context.Context, app string) (map[string]bool, error) {
			if app != provider {
				return nil, nil
			}
			return map[string]bool{app + ".list": true, app + ".get": true, app + ".add": true}, nil
		}
		calls := 0
		solCall = func(_ context.Context, action string, args any) (json.RawMessage, error) {
			if action == provider+".list" {
				if calls == 0 {
					return json.RawMessage("[]"), nil
				}
				return json.RawMessage(`[{"name":"fixture","id":"1"}]`), nil
			}
			if action == provider+".get" {
				return json.RawMessage(`{"pass":"synthetic"}`), nil
			}
			calls++
			if action != provider+".add" {
				t.Fatal(action)
			}
			return nil, context.DeadlineExceeded
		}
		if _, err := SaveKeyInRaypass(context.Background(), "fixture", "", "synthetic"); err == nil || calls != 1 {
			t.Fatal(calls, err)
		}
		if _, err := SaveKeyInRaypass(context.Background(), "fixture", "", "synthetic"); err != nil || calls != 1 {
			t.Fatal("replayed", calls, err)
		}
		if _, err := SaveKeyInRaypass(context.Background(), "fixture", "", "different"); err == nil || calls != 1 {
			t.Fatal("name collision", calls, err)
		}
		if !VaultReference(provider + ":fixture") {
			t.Fatal("lost reference")
		}
	}
}

func TestRunnerReusesOnlyLinkedVaultKey(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "sol")
	if err := os.WriteFile(bin, []byte(fakeSol), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOL", bin)
	t.Setenv("FAKESOL_LOG", filepath.Join(dir, "add.json"))
	p := config.Paths{AgentDir: dir + "/agent", ConfigDir: dir + "/cfg", Secrets: dir + "/cfg/secrets.toml", Node: "runner"}
	const base = "https://api.openai.com/v1"
	ctx := context.Background()
	if err := SetupRoleRaypass(ctx, p, "main", base, "first", "synthetic-token"); err != nil {
		t.Fatal(err)
	}
	if SetupRunnerModel(ctx, p, "https://other.invalid/v1", "second", "", true) || !SetupRunnerModel(ctx, p, base, "second", "", true) {
		t.Fatal("vault endpoint binding")
	}
	if err := os.Remove(filepath.Join(dir, "add.json")); err != nil {
		t.Fatal(err)
	}
	if SetupRunnerModel(ctx, p, base, "third", "", true) {
		t.Fatal("missing vault item accepted")
	}
	m, _ := ModelOf(p, "main")
	if m.Model != "second" || !VaultReference(m.Key) {
		t.Fatal("lost the vault reference")
	}
	if b, _ := os.ReadFile(runnerFile(p)); strings.Contains(string(b), "sk-from-raypass") {
		t.Fatal("stored decrypted value")
	}
	if SetupRunnerModel(ctx, p, "https://user:password@example.org", "model", "secret", false) {
		t.Fatal("userinfo accepted")
	}
	t.Setenv("RAYGENT_SOLDRIVE", p.ConfigDir)
	if SetupRunnerModel(ctx, p, base, "third", "secret", false) {
		t.Fatal("accepted synced secrets directory")
	}
}
