package runner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func testLayout(t *testing.T) (*Podman, string) {
	t.Helper()
	base := t.TempDir()
	drive := filepath.Join(base, "SolDrive")
	for _, d := range []string{"Documents", "Raygent/rules", "Raygent/Workspace", "Shared/alice", "Raypass"} {
		if err := os.MkdirAll(filepath.Join(drive, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	local := filepath.Join(base, "state", "workbox-v2")
	p := &Podman{WorkDir: drive, Layout: &Layout{
		Scratch: filepath.Join(local, "scratch"), Empty: filepath.Join(local, "empty"), EmptyFile: filepath.Join(local, "empty-file"),
		ReadOnly: []string{"Raygent", "Shared", ".solignore"}, Writable: []string{"Raygent/Workspace"},
		Hidden: []string{".sol", "Raypass", ".ssh"}, Ensure: []string{"Raygent", "Raygent/Workspace", ".sol"},
	}}
	return p, drive
}

func TestLayoutArgs(t *testing.T) {
	p, drive := testLayout(t)
	if err := p.prepareLayout(); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(drive, ".sol")); err != nil || !fi.IsDir() {
		t.Fatal("ensured .sol missing")
	}
	args := strings.Join(p.CreateArgs(), " ")
	l := p.Layout
	for _, want := range []string{
		"create --name raygent-workbox-v2 ", "--label raygent.layout=v2", "--network=none", "--cap-drop=all", "--security-opt no-new-privileges",
		"--security-opt label=disable", "--user=0:0", "--pull=never", "--env HOME=/root", "--env XDG_CACHE_HOME=/root/.cache",
		"-v " + drive + ":/work:rw", "-v " + l.Scratch + ":/scratch:rw",
		"-v " + drive + "/Raygent:/work/Raygent:ro", "-v " + drive + "/Shared:/work/Shared:ro",
		"-v " + drive + "/Raygent/Workspace:/work/Raygent/Workspace:rw",
		"-v " + l.Empty + ":/work/.sol:ro", "-v " + l.Empty + ":/work/Raypass:ro",
		DefaultImage + " sleep infinity",
	} {
		if !strings.Contains(args, want) {
			t.Errorf("missing %q in %s", want, args)
		}
	}
	// Absent paths are not mounted (nothing is created for them in SolDrive).
	for _, bad := range []string{"/work/.ssh", "/work/.solignore", "/home", "HOME=/work", ",Z", "SSH_AUTH_SOCK", "podman.sock"} {
		if strings.Contains(args, bad) {
			t.Errorf("unexpected %q in %s", bad, args)
		}
	}
	if _, err := os.Stat(filepath.Join(drive, ".ssh")); !os.IsNotExist(err) {
		t.Fatal("created a hidden path in SolDrive")
	}
	// The Raygent mount comes before the Workspace one: the narrower mount lands on top.
	if strings.Index(args, ":/work/Raygent:ro") > strings.Index(args, ":/work/Raygent/Workspace:rw") {
		t.Fatal("mount order")
	}
	ms, err := p.layoutMounts(true)
	if err != nil {
		t.Fatal(err)
	}
	read := strings.Join(p.layoutArgs(true, ms), " ")
	for _, want := range []string{"--name raygent-workbox-v2-read", "--label raygent.layout=v2-read", "--read-only", "--network=none", "-v " + drive + ":/work:ro", "-v " + l.Scratch + ":/scratch:ro", "-v " + l.Empty + ":/work/Raypass:ro"} {
		if !strings.Contains(read, want) {
			t.Errorf("read view missing %q in %s", want, read)
		}
	}
	if regexp.MustCompile(` -v [^ ]+:rw`).MatchString(read) || strings.Contains(read, "--cap-add") {
		t.Fatalf("read view can write: %s", read)
	}
	p.Network = true
	if p.prepareLayout() == nil {
		t.Fatal("accepted networked Chat layout")
	}
	if !strings.Contains(strings.Join(p.layoutArgs(true, ms), " "), "--network=none") {
		t.Fatal("read view must stay offline")
	}
	// Jobs run from scratch; a read goes to the view.
	ex := strings.Join(p.ExecArgs("jobs/j1", Job{Language: "sh", ReadOnly: true}), " ")
	if ex != "exec -i --workdir /scratch/jobs/j1 --env JOB_DIR=/scratch/jobs/j1 raygent-workbox-v2-net-read sh main.sh" {
		t.Fatal(ex)
	}
}

func TestLayoutRefusals(t *testing.T) {
	p, drive := testLayout(t)
	if err := p.allowedProject("Raygent/rules"); err == nil {
		t.Error("project in a read-only folder")
	}
	if err := p.allowedProject("Raypass/x"); err == nil {
		t.Error("project in a hidden folder")
	}
	if err := p.allowedProject("Raygent/Workspace/demo"); err != nil {
		t.Error(err)
	}
	if err := p.allowedProject("Documents/demo"); err != nil {
		t.Error(err)
	}
	// A protected folder replaced by a link is refused, never followed.
	if err := os.RemoveAll(filepath.Join(drive, "Shared")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(drive, "Shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.layoutMounts(false); err == nil {
		t.Error("followed a linked protected folder")
	}
	// Never the home folder or a parent of it.
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, filepath.Dir(home), "/"} {
		q := &Podman{WorkDir: root, Layout: p.Layout}
		if err := q.prepareLayout(); err == nil {
			t.Errorf("mounted %s", root)
		}
	}
	// Scratch inside SolDrive would sync; refused.
	q := &Podman{WorkDir: drive, Layout: &Layout{Scratch: filepath.Join(drive, "scratch"), Empty: t.TempDir() + "/e", EmptyFile: t.TempDir() + "/f"}}
	if err := q.prepareLayout(); err == nil {
		t.Error("scratch in SolDrive")
	}
	// A mask folder that gained content is refused.
	if err := os.WriteFile(filepath.Join(p.Layout.Empty, "x"), nil, 0o600); err == nil {
		os.Remove(filepath.Join(drive, "Shared"))
		if err := p.prepareLayout(); err == nil {
			t.Error("non-empty mask folder accepted")
		}
	}
}

func TestScratchPruningStaysLocal(t *testing.T) {
	p, drive := testLayout(t)
	if err := os.MkdirAll(p.Layout.Scratch, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(drive, "Documents")
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(marker, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(drive, filepath.Join(p.Layout.Scratch, "jobs")); err != nil {
		t.Fatal(err)
	}
	if err := p.prepareLayout(); err == nil {
		t.Fatal("accepted linked job directory")
	}
	p.pruneJobs()
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("pruned outside runner scratch")
	}
}

func TestChangedProtectionPreservesWorkbox(t *testing.T) {
	for _, read := range []bool{false, true} {
		p, drive := testLayout(t)
		if err := p.prepareLayout(); err != nil {
			t.Fatal(err)
		}
		old, err := p.layoutMounts(read)
		if err != nil {
			t.Fatal(err)
		}
		var mounts []map[string]any
		for _, m := range old {
			mounts = append(mounts, map[string]any{"Type": "bind", "Source": m.Source, "Destination": m.Destination, "RW": m.RW})
		}
		label := "v2"
		name := p.name()
		if read {
			label = "v2-read"
			name = p.readName()
		}
		inspect, err := json.Marshal([]any{map[string]any{"ImageName": p.image(), "Config": map[string]any{"Labels": map[string]string{"app": "raygent-workbox", "raygent.layout": label}}, "HostConfig": map[string]string{"NetworkMode": "none"}, "Mounts": mounts}})
		if err != nil {
			t.Fatal(err)
		}
		tmp := t.TempDir()
		p.Bin = filepath.Join(tmp, "podman")
		t.Setenv("TRACE", tmp+"/calls")
		t.Setenv("INSPECT", string(inspect))
		if err := os.WriteFile(p.Bin, []byte(`#!/bin/sh
echo "$1 $2" >> "$TRACE"
case "$1 $2" in
 "info --format") echo true;;
 "container exists") exit 0;;
 "container inspect") echo "$INSPECT";;
 *) exit 1;;
esac
`), 0700); err != nil {
			t.Fatal(err)
		}
		p.Layout.Hidden = append(p.Layout.Hidden, "Raygent/rules")
		for _, dir := range []string{drive, p.Layout.Scratch} {
			if err := os.WriteFile(filepath.Join(dir, "keep"), []byte("intact"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err = p.ensureLayoutLocked(t.Context(), read)
		if err == nil || !strings.Contains(err.Error(), "Preserved "+name) {
			t.Fatalf("view %s: %v", name, err)
		}
		trace, err := os.ReadFile(tmp + "/calls")
		if err != nil || string(trace) != "info --format\ncontainer exists\ncontainer inspect\n" {
			t.Fatalf("unexpected Podman actions %q: %v", trace, err)
		}
		for _, dir := range []string{drive, p.Layout.Scratch} {
			if b, err := os.ReadFile(filepath.Join(dir, "keep")); err != nil || string(b) != "intact" {
				t.Fatal("lost work")
			}
		}
	}
}
