package localcli

import (
	"context"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/core"
	"github.com/apv022/raygent/internal/fakecore"
	"github.com/apv022/raygent/internal/remote"
	"github.com/apv022/raygent/internal/version"
)

type testCore struct {
	core.Core
	info remote.Info
}

func (t testCore) Hello(context.Context) remote.Info { return t.info }

func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("/tmp", "rg-term-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(d) })
	return d
}

func TestPrivateTerminal(t *testing.T) {
	d := shortDir(t)
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("SOL_DIR", filepath.Join(d, "sol"))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := testCore{Core: fakecore.New("shared-test", fakecore.Options{}), info: remote.Info{Version: version.Version, ModelConfigured: true}}
	stop, err := Serve(ctx, server, true)
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
		t.Skipf("runner disallows Unix sockets: %v", err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	dir, _ := socketDir()
	path := filepath.Join(dir, "managed.sock")
	for p, want := range map[string]os.FileMode{dir: 0700, path: 0600} {
		if st, err := os.Lstat(p); err != nil || st.Mode().Perm() != want {
			t.Fatalf("insecure mode at %s: %v, %v", p, st, err)
		}
	}
	if duplicate, err := Serve(ctx, server, true); err == nil {
		duplicate()
		t.Fatal("second service acquired live listener")
	}
	cli, _, err := Connect(ctx)
	if err != nil || cli == nil {
		t.Fatal(err)
	}
	term, err := cli.Start(ctx, core.NewSession{Mode: core.ModeChat, Origin: core.OriginClient, Prompt: "terminal history"})
	if err != nil {
		t.Fatal(err)
	}
	if web, err := server.Session(ctx, term.ID); err != nil || web.ID != term.ID {
		t.Fatal("terminal task was not visible on the service core", err)
	}
	web, err := server.Start(ctx, core.NewSession{Mode: core.ModeChat, Prompt: "web history"})
	if err != nil {
		t.Fatal(err)
	}
	if fromTerminal, err := cli.Session(ctx, web.ID); err != nil || fromTerminal.ID != web.ID {
		t.Fatal("web task was not visible in terminal", err)
	}
	if _, err := cli.Start(ctx, core.NewSession{Mode: core.ModeChat, Project: "/"}); err == nil {
		t.Fatal("accepted project in Chat")
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Connect(ctx); err == nil {
		t.Fatal("accepted world-writable socket")
	}
	if _, err := ConnectVoice(t.Context()); err == nil {
		t.Fatal("voice: accepted world-writable socket")
	}
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	stop()

	// Leave an inert socket pathname as after a terminated service.
	old, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	old.SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	_ = old.Close()
	server.info.Version = "different-version"
	stopOld, err := Serve(ctx, server, true)
	if err != nil {
		t.Fatal(err)
	}
	defer stopOld()
	if _, _, err := Connect(ctx); err == nil {
		t.Fatal("allowed a different service version")
	}
	if _, err := ConnectVoice(t.Context()); err == nil {
		t.Fatal("voice: allowed a different service version")
	}
}

func TestStoppedManagedDoesNotFallBack(t *testing.T) {
	d := shortDir(t)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(d, "config"))
	t.Setenv("SOL_DIR", filepath.Join(d, "sol"))
	bin := appBinary()
	if err := os.MkdirAll(filepath.Dir(bin), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, nil, 0755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Connect(t.Context()); err == nil {
		t.Fatal("stopped managed service silently fell back")
	}
	if _, err := ConnectVoice(t.Context()); err == nil {
		t.Fatal("voice: stopped managed service silently fell back")
	}
}

func TestInstallsOnlyRaygentLauncher(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("managed launchers currently supported on Linux")
	}
	d := shortDir(t)
	t.Setenv("HOME", d)
	t.Setenv("SOL_DIR", filepath.Join(d, "sol"))
	t.Setenv("SOL_APP_DATA", filepath.Join(d, "sol", "appdata", "raygent"))
	bin, cli := appBinary(), filepath.Join(d, ".local", "bin")
	for _, p := range []string{filepath.Dir(bin), cli} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	self, _ := os.Executable()
	if err := os.Symlink(self, bin); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", cli)
	logf := log.New(io.Discard, "", 0).Printf
	InstallLauncher(logf)
	agent := filepath.Join(cli, "agent")
	if _, err := os.Lstat(agent); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("installed an alias", err)
	}
	if err := os.WriteFile(agent, []byte("keep me"), 0755); err != nil {
		t.Fatal(err)
	}
	InstallLauncher(logf)
	if b, _ := os.ReadFile(agent); string(b) != "keep me" {
		t.Fatal("overwrote an unrelated command")
	}
	link := filepath.Join(cli, "raygent")
	if target, err := os.Readlink(link); err != nil || target != bin {
		t.Fatal("launcher not connected to app path", target, err)
	}
	if err := os.Remove(bin); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("new app release"), 0755); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(link); string(b) != "new app release" {
		t.Fatal("launcher did not track the new app binary")
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(link, []byte("existing user launcher"), 0755); err != nil {
		t.Fatal(err)
	}
	InstallLauncher(logf)
	if b, _ := os.ReadFile(link); string(b) != "existing user launcher" {
		t.Fatal("overwrote an existing Raygent launcher; switching it requires an explicit reinstall")
	}
}
