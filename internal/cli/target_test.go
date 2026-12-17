package cli

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/apv022/raygent/internal/config"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/sollink"
	"github.com/apv022/sol/sdk/go/sol"
	"github.com/apv022/sol/sdk/go/sol/memsol"
)

type fixtureDevices struct {
	sol.API
	devices []sol.Device
}

func (f fixtureDevices) Devices(context.Context) ([]sol.Device, error) { return f.devices, nil }

type readyAgent struct{ *fakecore.Core }

func (readyAgent) Hello(context.Context) remote.Info {
	return remote.Info{ModelConfigured: true, Model: "fixture"}
}
func TestRunnerSelection(t *testing.T) {
	ctx := t.Context()
	me := memsol.New().AddPerson("owner")
	laptop := me.Devices[0]
	host := me.AddDevice("Lab", true)
	p := config.Paths{AgentDir: t.TempDir(), ConfigDir: t.TempDir(), Node: "laptop"}
	d := sol.Device{ID: host.ID, Name: "Lab", Anchor: true, Online: true}
	f := fixtureDevices{laptop.Client("raygent"), nil}
	link := func() *sollink.Link { return sollink.FromAPI(f, "raygent") }
	server := readyAgent{fakecore.New("lab", fakecore.Options{})}
	me.OnDial("raygent", func(conn net.Conn, c sol.Caller, _ string) { remote.ServeConn(ctx, server, conn, c) })
	if c, _, e := terminalTarget(ctx, p, link(), ""); e != nil || c != nil {
		t.Fatal("no Anchor", e)
	}
	f.devices = []sol.Device{d}
	if c, _, e := terminalTarget(ctx, p, link(), ""); e != nil || c == nil || c.Node() != "Lab" {
		t.Fatal("auto", e)
	}
	f.devices[0].Online = false
	if _, _, e := terminalTarget(ctx, p, link(), ""); e == nil || !strings.Contains(e.Error(), "offline") {
		t.Fatal("offline", e)
	}
	if _, _, e := terminalTarget(ctx, p, nil, ""); e == nil {
		t.Fatal("lost Sol silently ran here")
	}
	if c, _, e := terminalTarget(ctx, p, link(), "local"); e != nil || c != nil {
		t.Fatal("local", e)
	}
	if LoadSettings(p).Host != host.ID {
		t.Fatal("one-shot override changed default")
	}
}
func TestOpenCodeDryRun(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"AGENTS.md", "skills/check/SKILL.md", "notes/project.md", "notes/secret.md", "notes/bad.md", "plugins/init.js", "sessions/history.json", "opencode.json"} {
		p := filepath.Join(root, name)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		content := "Fixture private note"
		if name == "notes/bad.md" {
			content = "api_key=abc123"
		}
		if e := os.WriteFile(p, []byte(content), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(root, "AGENTS.md"), filepath.Join(root, "notes/link.md")); e != nil {
		t.Fatal(e)
	}
	code, out, err := run(t, "", "import-plan", root)
	if code != 0 || !strings.Contains(out, "project.md") || !strings.Contains(out, "SKILL.md") || !strings.Contains(out, "AGENTS.md") {
		t.Fatal(code, out, err)
	}
	for _, s := range []string{"link.md", "plugin", "history", "secret.md", "bad.md", "abc123", "Fixture private note", "opencode.json"} {
		if strings.Contains(out, s) {
			t.Fatal(s)
		}
	}
}

func TestCoderHostShellOptIn(t *testing.T) {
	t.Setenv("RAYGENT_DEV_UNSANDBOXED", "")
	t.Setenv("RAYGENT_WORKDIR", "")
	t.Setenv("SOL_API", "fixture")
	home := t.TempDir()
	t.Setenv("HOME", home)
	drive := filepath.Join(home, "SolDrive")
	if err := os.Mkdir(drive, 0700); err != nil {
		t.Fatal(err)
	}
	p := config.Paths{ConfigDir: t.TempDir(), StateDir: t.TempDir(), AgentDir: t.TempDir(), Node: "fixture"}
	if err := os.WriteFile(settingsFile(p), []byte("shell = true\nauto = true\n"), 0600); err != nil {
		t.Fatal(err)
	}
	o := CoreOptions{Paths: p}
	o.ParseFlags(nil)
	if o.Unsandboxed || ResolveWorkDir(p, "") != drive {
		t.Fatal("unexpected new Coder defaults")
	}
	st := LoadSettings(p)
	st.Shell = true
	if err := SaveSettings(p, st); err != nil {
		t.Fatal(err)
	}
	o.ParseFlags(nil)
	if !o.Unsandboxed {
		t.Fatal("lost explicit Coder setting")
	}
}
