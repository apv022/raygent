package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func write(t *testing.T, body string, mode os.FileMode) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "secrets.toml")
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(p, mode); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoad(t *testing.T) {
	p := write(t, "[keys]\nopenai = \"sk-test-123456789\"\n", 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Key("openai"); err != nil || v != "sk-test-123456789" {
		t.Fatalf("Key = %q, %v", v, err)
	}
	if _, err := s.Key("missing"); err == nil {
		t.Fatal("expected error for a missing key")
	}
}

func TestRejectsLoosePermissions(t *testing.T) {
	p := write(t, "[keys]\n", 0o644)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("expected a permissions error, got %v", err)
	}
}

func TestParseErrorDoesNotEchoContent(t *testing.T) {
	p := write(t, "[keys]\nopenai = \"sk-leaky-value-xyz\n", 0o600)
	_, err := Load(p)
	if err == nil {
		t.Fatal("expected a parse error")
	}
	if strings.Contains(err.Error(), "sk-leaky") {
		t.Fatalf("parse error leaks the value: %v", err)
	}
}

func TestNotFound(t *testing.T) {
	if _, err := Load(filepath.Join(t.TempDir(), "nope.toml")); !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}
