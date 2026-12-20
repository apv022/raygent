package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/core"
)

func TestDriveConsentIsBoundToDirectory(t *testing.T) {
	base := t.TempDir()
	drive := filepath.Join(base, "SolDrive")
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("RAYGENT_SOLDRIVE", drive)
	p := config.Paths{ConfigDir: base + "/config", StateDir: base + "/state", AgentDir: drive + "/Raygent"}
	if m, _, err := LoadAccess(p); err != nil || m != core.AccessOff {
		t.Fatal(m, err)
	}
	if err := SaveAccess(p, core.AccessFull); err != nil {
		t.Fatal(err)
	}
	if m, _, err := LoadAccess(p); err != nil || m != core.AccessFull {
		t.Fatal(m, err)
	}
	if err := os.Rename(drive, drive+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	if m, _, err := LoadAccess(p); err != nil || m != core.AccessOff {
		t.Fatal("replacement inherited access", m, err)
	}
	if err := os.WriteFile(accessFile(p), []byte("invalid"), 0600); err != nil {
		t.Fatal(err)
	}
	if m, _, err := LoadAccess(p); err == nil || m != core.AccessOff {
		t.Fatal("bad record", m, err)
	}
	cfg := &config.Config{Runner: config.Runner{Network: true, Preview: true}}
	box, _ := chatWorkbox(p, cfg)
	if box.Network || box.Preview {
		t.Fatal("Chat inherited networking")
	}
}
