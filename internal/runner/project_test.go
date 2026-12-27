//go:build linux

package runner

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/apv022/raygent/internal/proc/proctest"
)

func TestProjectPaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	drive := filepath.Join(home, "SolDrive")
	project := filepath.Join(drive, "demo")
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	p := Projects{State: t.TempDir(), Drive: drive}
	if _, err := p.selectDir("~/SolDrive/demo"); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "linked")
	if err := os.Symlink(drive, link); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"", ".", "/", "/etc", "/var/run", "/home", "/tmp", home, drive, p.State, link, link + "/demo", drive + "/../SolDrive/demo", drive + "/missing"} {
		if _, err := p.selectDir(d); err == nil {
			t.Errorf("accepted %q", d)
		}
	}
	if err := os.Mkdir(project+"/sub", 0700); err != nil {
		t.Fatal(err)
	}
	// Only the socket inode matters to the mount guard. No listener is needed.
	if err := syscall.Mknod(project+"/sub/s", syscall.S_IFSOCK|0600, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bind(t.Context(), "socket", project); err == nil || !strings.Contains(err.Error(), "socket") {
		t.Fatalf("socket check: %v", err)
	}
	if err := os.WriteFile(project+"/.env", []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.selectDir(project); err == nil {
		t.Error("accepted private input")
	}
}

func TestProjectContainers(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("requires rootless Podman and cached Coderfile image")
	}
	ctx := t.Context()
	home := t.TempDir()
	drive := home + "/SolDrive"
	project := drive + "/demo"
	if err := os.MkdirAll(project, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(drive+"/sibling", []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../sibling", project+"/link"); err != nil {
		t.Fatal(err)
	}
	p := Projects{State: t.TempDir(), Drive: drive}
	ids := []string{home + "a", home + "b"}
	for _, id := range ids {
		box := &Podman{Name: projectKey(id)}
		t.Cleanup(func() {
			if out, e := box.podman(context.Background(), "rm", "-f", "--ignore", box.Name); e != nil {
				t.Error(e, string(out))
			}
		})
	}
	run := func(id, command string) {
		reconnected := Projects{State: p.State, Drive: drive}
		out, code, err := proctest.Run(t, &reconnected, id, "/work", "set -e\n"+command+"\necho success", false)
		if err != nil || code != 0 || !strings.Contains(out, "success") {
			t.Fatalf("%s: %v %d %s", id, err, code, out)
		}
	}
	first, second := ids[0], ids[1]
	if _, err := p.Bind(ctx, first, project); err != nil {
		t.Fatal(err)
	}
	run(first, `test "$(pwd)" = /work
test ! -e ../sibling
test ! -e link
test ! -d /run/podman
test ! -e /var/run/docker.sock
test -z "$SSH_AUTH_SOCK"
git --version
echo private >/usr/local/task-marker
echo result >file`)
	if _, err := p.Bind(ctx, second, project); err != nil {
		t.Fatal(err)
	}
	run(second, `grep result file
test ! -e /usr/local/task-marker`)
	run(first, "grep private /usr/local/task-marker")
	if b, e := os.ReadFile(project + "/file"); e != nil || string(b) != "result\n" {
		t.Fatal("missing project output")
	}
	if err := os.Rename(project, project+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(drive, project); err != nil {
		t.Fatal(err)
	}
	if _, e := p.Box(ctx, first); e == nil {
		t.Fatal("followed replacement link")
	}
}

func TestProjectMapping(t *testing.T) {
	p := (&Projects{}).box("task", binding{Dir: "/tmp/project", Identity: "1:2"})
	args := strings.Join(p.CreateArgs(), " ")
	for _, want := range []string{"--user=0:0", "--pull=never", "--cap-drop=all", "--network=none", "--security-opt no-new-privileges", "--memory=2g", "--pids-limit=1024", "-v /tmp/project:/work:rw " + coderImage} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %s: %s", want, args)
		}
	}
	if strings.Contains(args, "--userns") || strings.Count(args, " -v ") != 1 {
		t.Fatal(args)
	}
}

func TestCreateOneProjectFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	drive := filepath.Join(home, "SolDrive")
	parent := filepath.Join(drive, "Projects")
	if err := os.MkdirAll(parent, 0700); err != nil {
		t.Fatal(err)
	}
	p := Projects{State: t.TempDir(), Drive: drive, Private: []string{filepath.Join(drive, "Raygent")}}
	list, err := p.Folder(t.Context(), FolderRequest{})
	if err != nil || len(list.Parents) == 0 || list.Parents[0].Path != parent {
		t.Fatalf("%+v %v", list, err)
	}
	q := FolderRequest{Parent: parent, Identity: list.Parents[0].Identity, Name: "demo-1"}
	created, err := p.Folder(t.Context(), q)
	if err != nil || created.Path != parent+"/demo-1" {
		t.Fatal(created, err)
	}
	reject := func(q FolderRequest) {
		t.Helper()
		if got, e := p.Folder(t.Context(), q); e == nil || got.Path != "" {
			t.Fatalf("accepted %+v", q)
		}
	}
	reject(q)
	for _, name := range []string{"", "..", "/tmp/demo", "one/two", "../outside", ".ssh", "Shared", "Raygent", "SolCrypt", " bad", "x:y", "a,b", "a\nb"} {
		bad := q
		bad.Name = name
		reject(bad)
	}
	sibling := drive + "/sibling"
	if err := os.Mkdir(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	id, _ := projectIdentity(sibling)
	reject(FolderRequest{Parent: sibling, Identity: id, Name: "wrong"})
	if err := os.Rename(parent, parent+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(sibling, parent); err != nil {
		t.Fatal(err)
	}
	q.Name = "wrong"
	reject(q)
	if _, err := os.Stat(sibling + "/wrong"); !os.IsNotExist(err) {
		t.Fatal("sibling write")
	}
}

func TestProjectNetworkPolicy(t *testing.T) {
	p := Projects{}
	if p.NewProjectNetwork() != "pasta" {
		t.Fatal("missing internet default")
	}
	b := binding{Dir: "/tmp/demo", Identity: "1:2", Network: p.NewProjectNetwork()}
	args := strings.Join(p.box("test", b).CreateArgs(), " ")
	for _, flag := range []string{"--network=pasta:-t,none,-u,none,-T,none,-U,none,--no-map-gw", "--http-proxy=false", "--security-opt no-new-privileges"} {
		if !strings.Contains(args, flag) {
			t.Error(args)
		}
	}
	if strings.Contains(args, " -p ") || strings.Count(args, " -v ") != 1 {
		t.Error(args)
	}
	p.Offline = true
	if p.NewProjectNetwork() != "none" {
		t.Fatal("restriction ignored")
	}
}

func TestExistingOfflineProject(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("disposable rootless Podman")
	}
	p := Projects{State: t.TempDir(), Offline: true}
	project := t.TempDir()
	ctx := t.Context()
	id := project + "-legacy"
	if _, err := p.Bind(ctx, id, project); err != nil {
		t.Fatal(err)
	}
	cleanupFixture(t, &p, id)
	box, err := p.lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	run := func(cmd string) {
		out, code, err := proctest.Run(t, &p, id, "/work", cmd, false)
		if err != nil || code != 0 {
			t.Fatalf("%v %s", err, out)
		}
	}
	run("echo kept >/root/marker")
	// Reproduce the original toast: applying today's network to yesterday's box.
	box.Network = true
	if err := box.checkBox(ctx); err == nil || !strings.Contains(err.Error(), "different isolation") {
		t.Fatalf("expected original rejection: %v", err)
	}
	box.Network = false
	// Simulate the old JSON which omitted network, then reopen with the new default.
	data, _ := json.Marshal(binding{Dir: project, Identity: box.project})
	if err := os.WriteFile(p.file(id), data, 0600); err != nil {
		t.Fatal(err)
	}
	p.Offline = false
	if err := p.Remove(ctx, id, project); err == nil {
		t.Fatal("accepted legacy binding without ID")
	}
	old, err := p.lookup(id)
	if err != nil || old.Network {
		t.Fatalf("offline task changed: %v", err)
	}
	run("grep kept /root/marker && test ! -e /sys/class/net/eth0")
}

// Opt-in because this downloads a public, pinned fixture (never executes it).
// No container gets the runner's proxy environment, credentials or CA directory.
func TestCoderPublicDependency(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_DOWNLOAD") != "1" {
		t.Skip("needs disposable Podman with public HTTPS")
	}
	p := Projects{State: t.TempDir()}
	project := t.TempDir()
	ctx := t.Context()
	id := project + "-download"
	if _, err := p.Bind(ctx, id, project); err != nil {
		t.Fatal(err)
	}
	cleanupFixture(t, &p, id)
	const cmd = `set -eu
test -z "${HTTP_PROXY:-}${HTTPS_PROXY:-}${SSH_AUTH_SOCK:-}"
test ! -e /var/run/docker.sock
test "$(pwd)" = /work
curl --version | head -1
getent ahosts registry.npmjs.org >/dev/null
curl -fsS --max-time 25 --proto '=https' https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz -o package.tgz
echo '7b75c1057198cf97696909a9bee176c9c5e9bcb5b03bf3ecef2f484defadd51e  package.tgz' | sha256sum -c -`
	out, code, err := proctest.Run(t, &p, id, "/work", cmd, false)
	if err != nil || code != 0 || !strings.Contains(out, "package.tgz: OK") {
		t.Fatalf("%v %s", err, out)
	}
	t.Log(out)
	if _, err := os.Stat(project + "/package.tgz"); err != nil {
		t.Fatal(err)
	}
}

func cleanupFixture(t *testing.T, p *Projects, id string) {
	t.Helper()
	raw, err := os.ReadFile(p.file(id))
	var b binding
	if err != nil || json.Unmarshal(raw, &b) != nil || !validID(b.ContainerID) {
		t.Fatal("missing fixture ID")
	}
	t.Cleanup(func() {
		if out, e := p.box(id, b).podman(context.Background(), "rm", "-f", "-t", "1", "--ignore", b.ContainerID); e != nil {
			t.Error(e, string(out))
		}
	})
}
func TestStoppedProjectCleanup(t *testing.T) {
	if os.Getenv("RAYGENT_TEST_CODER_PODMAN") != "1" {
		t.Skip("disposable Podman")
	}
	p := Projects{State: t.TempDir(), Offline: true}
	ctx := t.Context()
	project := t.TempDir()
	id := project + "-cleanup"
	if err := os.WriteFile(project+"/AGENTS.md", []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Bind(ctx, id, project); err != nil {
		t.Fatal(err)
	}
	cleanupFixture(t, &p, id)
	box, err := p.lookup(id)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Remove(ctx, id, project); err == nil || !strings.Contains(err.Error(), "not stopped") {
		t.Fatalf("removed active container: %v", err)
	}
	if out, err := box.podman(ctx, "stop", "-t", "1", box.containerID); err != nil {
		t.Fatal(err, string(out))
	}
	raw, _ := os.ReadFile(p.file(id))
	if err = os.WriteFile(p.file(id+"other"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = p.Remove(ctx, id, project+"other"); err == nil {
		t.Fatal("wrong project")
	}
	if err = p.Remove(ctx, id+"other", project); err == nil {
		t.Fatal("removed unrelated task")
	}
	// A runner upgrade can change the expected image. This old box can
	// no longer start under that policy. Its owner can still dispose of it.
	rawInspect, err := box.podman(ctx, "container", "inspect", box.containerID)
	if err != nil {
		t.Fatal(err)
	}
	oldImage := strings.ReplaceAll(string(rawInspect), coderImage, "localhost/raygent-coder:previous")
	if _, err := box.validateLaunch([]byte(oldImage), nil); err == nil || !strings.Contains(err.Error(), "different isolation") {
		t.Fatalf("image drift: %v", err)
	}
	p.Offline = false
	if err = p.Remove(ctx, id, project); err != nil {
		t.Fatal(err)
	}
	if _, err = box.podman(ctx, "container", "exists", box.containerID); !missing(err) {
		t.Fatalf("still present: %v", err)
	}
	if data, e := os.ReadFile(project + "/AGENTS.md"); e != nil || string(data) != "keep" {
		t.Fatal("project was altered")
	}
}

func TestTypedProjectFolder(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	p := Projects{State: filepath.Join(dir, "app-state"), Drive: filepath.Join(dir, "SolDrive")}
	parent := filepath.Join(dir, "Projects")
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(parent, "verify")
	missing, err := p.Folder(t.Context(), FolderRequest{Path: "~/Projects/verify"})
	if err != nil || !missing.Missing || missing.Path != dest || missing.Identity == "" {
		t.Fatal(missing, err)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatal("preflight mutated the filesystem")
	}
	for _, tc := range []struct{ path, want string }{
		{"/", "choose one existing project"},
		{dir, "choose one existing project"},
		{filepath.Join(dir, "app-state", "hidden"), "choose one existing project"},
		{filepath.Join(parent, "absent", "child"), "parent directory does not exist"},
	} {
		if _, err := p.Folder(t.Context(), FolderRequest{Path: tc.path}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("path %q: got %v; want %q", tc.path, err, tc.want)
		}
	}
	for _, path := range []string{filepath.Join(parent, "file"), filepath.Join(parent, "link")} {
		if filepath.Base(path) == "file" {
			err = os.WriteFile(path, nil, 0600)
		} else {
			err = os.Symlink(dir, path)
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.Folder(t.Context(), FolderRequest{Path: path}); err == nil || !strings.Contains(err.Error(), "path exists") {
			t.Fatalf("expected existing non-directory: %v", err)
		}
	}
	add := FolderRequest{Path: dest, Create: true, Identity: "wrong"}
	if _, err := p.Folder(t.Context(), add); err == nil {
		t.Fatal("accepted a stale parent")
	}
	add.Identity = missing.Identity
	created, err := p.Folder(t.Context(), add)
	if err != nil || created.Missing || created.Path != dest {
		t.Fatal(created, err)
	}
	if _, err := p.Folder(t.Context(), add); err == nil {
		t.Fatal("duplicate should not report creation")
	}
	selected, err := p.Folder(t.Context(), FolderRequest{Path: dest})
	if err != nil || selected.Missing || selected.Path != dest {
		t.Fatal(selected, err)
	}
	replacement := filepath.Join(parent, "stale")
	pending, err := p.Folder(t.Context(), FolderRequest{Path: replacement})
	if err != nil || pending.Identity != missing.Identity {
		t.Fatal(pending, err)
	}
	if err := os.Rename(parent, parent+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(parent, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Folder(t.Context(), FolderRequest{Path: replacement, Create: true, Identity: pending.Identity}); err == nil {
		t.Fatal("created in a replacement parent")
	}
}

// A folder for work on the device itself may hold anything the user can open. One that is
// missing is made only on request, one level deep.
func TestHostFolder(t *testing.T) {
	home := t.TempDir()
	home, _ = filepath.EvalSymlinks(home)
	t.Setenv("HOME", home)
	p := &Projects{State: t.TempDir()}
	do := func(q FolderRequest) (FolderResult, error) {
		q.Location = "host"
		return p.Folder(t.Context(), q)
	}
	os.MkdirAll(filepath.Join(home, "app"), 0o755)
	os.WriteFile(filepath.Join(home, "app", ".env"), []byte("X=1"), 0o600)
	os.Symlink(filepath.Join(home, "app"), filepath.Join(home, "link"))
	for _, path := range []string{"~/app", "~/link", home + "/app/"} {
		if out, err := do(FolderRequest{Path: path}); err != nil || out.Path != home+"/app" || out.Missing || out.Network != "" {
			t.Fatal(path, out, err)
		}
	}
	if _, err := p.Folder(t.Context(), FolderRequest{Path: "~/app"}); err == nil {
		t.Fatal("a folder with .env was accepted for a container")
	}
	for _, path := range []string{"app", "~/app/.env", "~/none/deeper"} {
		if out, err := do(FolderRequest{Path: path}); err == nil {
			t.Fatal(path, out)
		}
	}
	out, err := do(FolderRequest{Path: "~/new"})
	if _, e := os.Stat(home + "/new"); err != nil || !out.Missing || e == nil {
		t.Fatal(out, err)
	}
	if _, err := do(FolderRequest{Path: out.Path, Create: true, Identity: "other"}); err == nil {
		t.Fatal("made without the parent that was shown")
	}
	if made, err := do(FolderRequest{Path: out.Path, Create: true, Identity: out.Identity}); err != nil || made.Path != home+"/new" {
		t.Fatal(made, err)
	}
	if _, err := do(FolderRequest{Path: out.Path, Create: true, Identity: out.Identity}); err == nil {
		t.Fatal("made twice")
	}
}
