package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBrainGoesToSolDrive(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("RAYGENT_AGENT_DIR", "")
	t.Setenv("RAYGENT_STATE_DIR", "")
	t.Setenv("RAYGENT_SOLDRIVE", "")
	t.Setenv("SOL_APP_DATA", "")
	t.Setenv("RAYGENT_NODE", "n")
	// No SolDrive: one directory.
	p, err := ResolvePaths(Paths{})
	if err != nil {
		t.Fatal(err)
	}
	if p.AgentDir != p.StateDir || p.StateDir != filepath.Join(home, ".local", "share", "raygent", "agent") {
		t.Fatalf("%+v", p)
	}
	// With a SolDrive: the brain moves there, state stays.
	if err := os.Mkdir(filepath.Join(home, "SolDrive"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, _ = ResolvePaths(Paths{})
	if p.AgentDir != filepath.Join(home, "SolDrive", "Raygent") || p.StateDir != filepath.Join(home, ".local", "share", "raygent", "agent") {
		t.Fatalf("%+v", p)
	}
	// An explicit agent dir means one directory again.
	t.Setenv("RAYGENT_AGENT_DIR", "/x/agent")
	if p, _ = ResolvePaths(Paths{}); p.AgentDir != "/x/agent" || p.StateDir != "/x/agent" {
		t.Fatalf("%+v", p)
	}
	t.Setenv("RAYGENT_AGENT_DIR", "")
	t.Setenv("RAYGENT_SOLDRIVE", "off")
	if p, _ = ResolvePaths(Paths{}); p.AgentDir != p.StateDir {
		t.Fatalf("off: %+v", p)
	}
}

func TestBroadBrainOverrideRefused(t *testing.T) {
	home := t.TempDir()
	drive := home + "/cloud"
	t.Setenv("HOME", home)
	t.Setenv("RAYGENT_SOLDRIVE", drive)
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	alias := home + "/linked"
	if err := os.Symlink(drive, alias); err != nil {
		t.Skip(err)
	}
	for _, d := range []string{home, drive, alias} {
		if _, err := ResolvePaths(Paths{AgentDir: d, Node: "fixture"}); err == nil {
			t.Fatal("accepted", d)
		}
	}
}
