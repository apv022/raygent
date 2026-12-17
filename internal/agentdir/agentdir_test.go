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
	if err := InitState(dir); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"AGENT.md", "config.toml", "rules/default.toml", "rules/tests.toml", "workspace/.outputs", "sessions"} {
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

func TestCopyBrainOnce(t *testing.T) {
	d := t.TempDir()
	old, brain := filepath.Join(d, "old"), filepath.Join(d, "SolDrive", "Raygent")
	if _, err := Init(old); err != nil {
		t.Fatal(err)
	}
	if err := InitState(old); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "memory", "me.md"), []byte("likes go"), 0o644); err != nil {
		t.Fatal(err)
	}
	moved, err := CopyBrain(old, brain)
	if err != nil || !moved {
		t.Fatalf("%v %v", moved, err)
	}
	if b, err := os.ReadFile(filepath.Join(brain, "memory", "me.md")); err != nil || string(b) != "likes go" {
		t.Fatalf("memory not copied: %q %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(brain, "sessions")); !os.IsNotExist(err) {
		t.Fatal("sessions must stay on the device")
	}
	if _, err := os.Stat(filepath.Join(old, "memory", "me.md")); err != nil {
		t.Fatal("the old copy must stay")
	}
	if again, _ := CopyBrain(old, brain); again {
		t.Fatal("copied twice")
	}
}

func TestInstallGuidancePreservesOwnerEdits(t *testing.T) {
	d, state := t.TempDir(), t.TempDir()
	f := filepath.Join(d, "AGENT.md")
	write := func(s string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Custom rules")
	for i := 0; i < 2; i++ {
		if err := UpgradeInstructions(d, state); err != nil {
			t.Fatal(err)
		}
	}
	b, err := os.ReadFile(f)
	if err != nil || string(b) != "Custom rules\n- Before installing any software, including packages in the workbox, ask APV in chat and wait for an explicit yes.\n" {
		t.Fatalf("%q %v", b, err)
	}
	write("Revised")
	if err := UpgradeInstructions(d, state); err != nil {
		t.Fatal(err)
	}
	if b, _ = os.ReadFile(f); string(b) != "Revised" {
		t.Fatal(string(b))
	}
}
