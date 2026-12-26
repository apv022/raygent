package cli

import (
	"os"
	"path/filepath"
	"strings"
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
	if m, _, err := LoadAccess(p); err != nil || m != core.DefaultAccess {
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

func TestWorkboxMasksPolicyAndSkillStates(t *testing.T) {
	base := t.TempDir()
	drive := base + "/SolDrive"
	t.Setenv("RAYGENT_SOLDRIVE", drive)
	p := config.Paths{ConfigDir: base + "/cfg", StateDir: drive + "/Raygent", AgentDir: drive + "/Raygent"}
	for _, name := range []string{"memory", "rules", "daily-planning", "skills", "skills-pending", "skills-candidates", "skills-archive", "Workspace"} {
		if err := os.MkdirAll(p.AgentDir+"/"+name, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"AGENT.md", "config.toml"} {
		if err := os.WriteFile(p.AgentDir+"/"+name, []byte("private"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	box, _ := chatWorkbox(p, &config.Config{})
	args := strings.Join(box.CreateArgs(), " ")
	for _, name := range []string{"memory", "rules", "daily-planning", "skills", "skills-pending", "skills-candidates", "skills-archive"} {
		if !strings.Contains(args, box.Layout.Empty+":/work/Raygent/"+name+":ro") {
			t.Fatal(args)
		}
	}
	for _, name := range []string{"AGENT.md", "config.toml"} {
		if !strings.Contains(args, box.Layout.EmptyFile+":/work/Raygent/"+name+":ro") {
			t.Fatal(args)
		}
	}
	if !strings.Contains(args, ":/work/Raygent/Workspace:rw") || underDir(drive, box.Layout.Scratch) {
		t.Fatal(args)
	}
}
