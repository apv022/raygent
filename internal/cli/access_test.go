package cli

import (
	"fmt"
	"github.com/apv022/raygent/internal/fakecore"
	"io"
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
	st, err := LoadAccess(p)
	if err != nil || st.New != (core.WorkChoice{}) || st.Chats != core.AccessAsk || st.ChatsChosen {
		t.Fatal(st, err)
	}
	// The file of v0.3.33. What its Chats had is read with nothing added, and what new work
	// starts with is saved beside it.
	scope, err := accessScope(p)
	if err != nil {
		t.Fatal(err)
	}
	host := core.WorkChoice{Location: core.OnHost, Access: core.AccessFull}
	for old, want := range map[string]string{"ask": "each", "changes": "ask", "full": "full", "off": "off", "root": "off"} {
		os.MkdirAll(p.ConfigDir, 0o700)
		if err := os.WriteFile(accessFile(p), fmt.Appendf(nil, "mode = %q\nscope = %q\nrevision = \"r1\"\n", old, scope), 0o600); err != nil {
			t.Fatal(err)
		}
		if st, err := LoadAccess(p); err != nil || string(st.Chats) != want || !st.ChatsChosen || st.New != (core.WorkChoice{}) {
			t.Fatal(old, st, err)
		}
		if err := SaveAccess(p, host); err != nil {
			t.Fatal(err)
		}
		if st, err := LoadAccess(p); err != nil || string(st.Chats) != want || st.New != host {
			t.Fatal("saving a choice for new work changed the older chats", old, st, err)
		}
	}
	if err := os.WriteFile(accessFile(p), fmt.Appendf(nil, "mode = \"full\"\nscope = %q\nrevision = \"r1\"\nlocation = \"host\"\naccess = \"full\"\n", scope), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(drive, drive+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	if st, err := LoadAccess(p); err != nil || st.Chats != core.AccessOff || st.New != host {
		t.Fatal("replacement inherited access", st, err)
	}
	for _, bad := range []string{"invalid", "revision=\"r\"\nlocation=\"moon\"\naccess=\"full\"", "revision=\"r\"\naccess=\"full\"", "location=\"host\"\naccess=\"full\""} {
		if err := os.WriteFile(accessFile(p), []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if st, err := LoadAccess(p); err == nil || st.Chats != core.AccessOff || st.New != (core.WorkChoice{}) {
			t.Fatal("bad record", bad, st, err)
		}
		// Choosing again repairs it, and gives the older Chats nothing.
		if err := SaveAccess(p, host); err != nil {
			t.Fatal(bad, err)
		}
		if st, err := LoadAccess(p); err != nil || st.Chats == core.AccessFull || st.New != host {
			t.Fatal("not repaired", bad, st, err)
		}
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

// A choice that was started and not finished stops the command: it never runs with another one.
func TestPlaceFlags(t *testing.T) {
	for _, args := range []string{"hi --access", "hi --on", "hi --access off", "hi --access=everything", "hi --on moon"} {
		o := &CoreOptions{Paths: testPaths(t)}
		o.ParseFlags(strings.Fields(args))
		if _, err := placeFor(t.Context(), fakecore.New("desk", fakecore.Options{}), Env{Stderr: io.Discard}, core.WorkChoice{Location: o.Location, Access: o.Access}); err == nil {
			t.Errorf("%q was accepted", args)
		}
	}
	o := &CoreOptions{Paths: testPaths(t)}
	if rest := o.ParseFlags(strings.Fields("hi --on podman --access read there")); strings.Join(rest, " ") != "hi there" || o.Location != core.InPodman || o.Access != core.AccessRead {
		t.Fatal(rest, o.Location, o.Access)
	}
}
