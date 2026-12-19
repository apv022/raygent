package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Layout is the Chat Workbox v2 (docs/CHAT-ACCESS.md): the runner's SolDrive root is WorkDir,
// mounted at /work, with Raygent's trusted files and Sol's own state protected by narrower
// mounts on top, and everything the container itself needs (home, caches, job scripts) kept on
// runner-local storage outside /work.
//
// A Workbox v2 is a new container ("raygent-workbox-v2", "-net" with networking): the v1 box
// that mounted only SolDrive/Raygent/Workspace keeps its name, its packages and its data, and is
// never removed or changed by this code.
type Layout struct {
	// Scratch is a runner-local folder mounted at /scratch. Job scripts and input files are
	// written there, never into the synced /work.
	Scratch string
	// Empty is a runner-local, empty folder; EmptyFile an empty file. Hidden paths are replaced
	// by them, read-only.
	Empty, EmptyFile string
	// ReadOnly are paths under WorkDir mounted read-only: Raygent's rules, memory, skills,
	// AGENT.md and config.toml. They are created if missing only when listed in Ensure.
	ReadOnly []string
	// Writable are paths under a read-only path opened read-write again (Raygent/Workspace).
	Writable []string
	// Hidden are paths under WorkDir replaced by an empty read-only folder or file: Sol's own
	// state, vaults and any of Raygent's node-local folders that happen to live in SolDrive.
	Hidden []string
	// Ensure are paths of ReadOnly, Writable or Hidden folders created before the first mount
	// when missing, so their protection never depends on whether they exist yet. Every other
	// protected path is protected when it exists; if one appears later, the Workbox is
	// recreated (its /work files are untouched) before the next job.
	Ensure []string
}

// mount is one bind mount of a Workbox.
type mount struct {
	Source, Destination string
	RW                  bool
}

// errProtectedChanged says the protected paths of an existing v2 box no longer match.
var errProtectedChanged = errors.New("protected folders changed")

func (p *Podman) readName() string { return p.name() + "-read" }

// layoutMounts lists the mounts of the read-write box (read false) or the read-only view (read
// true) as the filesystem is now. A protected path that is a link, or is replaced by one, is
// refused: a synchronized link must never pick what is mounted.
func (p *Podman) layoutMounts(read bool) ([]mount, error) {
	l := p.Layout
	ms := []mount{{p.WorkDir, "/work", !read}, {l.Scratch, "/scratch", !read}}
	add := func(rel string, kind byte) error {
		rel = filepath.Clean(rel)
		if !filepath.IsLocal(rel) {
			return fmt.Errorf("%w: protected path %q is not inside SolDrive", ErrUnavailable, rel)
		}
		src := filepath.Join(p.WorkDir, rel)
		fi, err := os.Lstat(src)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s is a link; protected SolDrive folders must be plain folders", ErrUnavailable, rel)
		}
		dst := "/work/" + filepath.ToSlash(rel)
		switch kind {
		case 'h':
			if fi.IsDir() {
				ms = append(ms, mount{l.Empty, dst, false})
			} else {
				ms = append(ms, mount{l.EmptyFile, dst, false})
			}
		case 'r':
			if !read { // the whole view is read-only already
				ms = append(ms, mount{src, dst, false})
			}
		case 'w':
			if !read {
				ms = append(ms, mount{src, dst, true})
			}
		}
		return nil
	}
	for _, r := range l.ReadOnly {
		if err := add(r, 'r'); err != nil {
			return nil, err
		}
	}
	for _, r := range l.Writable {
		if err := add(r, 'w'); err != nil {
			return nil, err
		}
	}
	for _, r := range l.Hidden {
		if err := add(r, 'h'); err != nil {
			return nil, err
		}
	}
	// Parents first, so a narrower mount always lands on top of a wider one.
	sort.SliceStable(ms, func(i, j int) bool {
		return strings.Count(ms[i].Destination, "/") < strings.Count(ms[j].Destination, "/")
	})
	return ms, nil
}

// prepareLayout checks the root and creates the runner-local folders and the protected
// folders that must always exist.
func (p *Podman) prepareLayout() error {
	l := p.Layout
	if l.Scratch == "" || l.Empty == "" || l.EmptyFile == "" {
		return fmt.Errorf("%w: the Workbox has no runner-local scratch folder", ErrUnavailable)
	}
	root := filepath.Clean(p.WorkDir)
	if real, err := filepath.EvalSymlinks(root); err != nil || real != root {
		return fmt.Errorf("%w: the SolDrive root must be a plain folder, not a link", ErrUnavailable)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(root, home); root == "/" || err == nil && filepath.IsLocal(rel) || root == filepath.Clean(home) {
			return fmt.Errorf("%w: refusing to mount the home folder or one of its parents", ErrUnavailable)
		}
	}
	for _, local := range []string{l.Scratch, l.Empty} {
		if within(local, root) || within(root, local) || local == root {
			return fmt.Errorf("%w: runner-local Workbox folders must be outside SolDrive", ErrUnavailable)
		}
		if err := os.MkdirAll(local, 0o700); err != nil {
			return err
		}
	}
	if within(l.EmptyFile, root) {
		return fmt.Errorf("%w: runner-local Workbox folders must be outside SolDrive", ErrUnavailable)
	}
	if ents, err := os.ReadDir(l.Empty); err != nil || len(ents) > 0 {
		return fmt.Errorf("%w: the Workbox mask folder %s must stay empty", ErrUnavailable, l.Empty)
	}
	if fi, err := os.Lstat(l.EmptyFile); os.IsNotExist(err) {
		if err := os.WriteFile(l.EmptyFile, nil, 0o400); err != nil {
			return err
		}
	} else if err != nil || !fi.Mode().IsRegular() || fi.Size() != 0 {
		return fmt.Errorf("%w: the Workbox mask file %s must stay empty", ErrUnavailable, l.EmptyFile)
	}
	if err := os.MkdirAll(filepath.Join(l.Scratch, "jobs"), 0o700); err != nil {
		return err
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, rel := range l.Ensure {
		// Walk component by component inside the root: no link is followed on the way.
		cur := ""
		for _, c := range strings.Split(filepath.ToSlash(filepath.Clean(rel)), "/") {
			cur = filepath.Join(cur, c)
			fi, err := r.Lstat(cur)
			switch {
			case os.IsNotExist(err):
				if err := r.Mkdir(cur, 0o755); err != nil && !os.IsExist(err) {
					return err
				}
			case err != nil:
				return err
			case !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0:
				return fmt.Errorf("%w: %s must be a plain folder", ErrUnavailable, cur)
			}
		}
	}
	return nil
}

// layoutArgs are the podman create arguments of the read-write box or the read-only view.
func (p *Podman) layoutArgs(read bool, ms []mount) []string {
	name, label, net := p.name(), "v2", "--network=none"
	if read {
		name, label = p.readName(), "v2-read"
	} else if p.Network {
		net = "--network=pasta"
	}
	args := []string{"create", "--name", name, "--label", "app=raygent-workbox", "--label", "raygent.layout=" + label,
		net, "--http-proxy=false", "--cap-drop=all", "--security-opt", "no-new-privileges",
		// SolDrive is never relabeled recursively; namespaces, capabilities and seccomp still apply.
		"--security-opt", "label=disable"}
	if read {
		args = append(args, "--pids-limit=256", "--memory=1g", "--read-only", "--tmpfs", "/tmp:rw,nosuid,nodev,size=64m",
			"--env", "HOME=/tmp")
	} else {
		args = append(args, "--pids-limit=1024", "--memory=2g",
			"--env", "HOME=/root", "--env", "XDG_CACHE_HOME=/root/.cache", "--env", "PIP_CACHE_DIR=/root/.cache/pip",
			"--env", "npm_config_cache=/root/.cache/npm", "--env", "PYTHONDONTWRITEBYTECODE=1")
	}
	if p.Image == "" {
		args = append(args, "--pull=never", "--user=0:0")
		if !read {
			args = append(args, "--cap-add=CHOWN,DAC_OVERRIDE,FOWNER,SETUID,SETGID")
		}
	} else {
		args = append(args, "--userns=keep-id")
	}
	args = append(args, "--workdir", "/work")
	for _, m := range ms {
		mode := "ro"
		if m.RW {
			mode = "rw"
		}
		args = append(args, "-v", m.Source+":"+m.Destination+":"+mode)
	}
	return append(args, p.image(), "sleep", "infinity")
}

// inspectLayout verifies that an existing container is our v2 box (or view) with exactly the
// expected mounts.
func (p *Podman) inspectLayout(ctx context.Context, name string, read bool, want []mount) error {
	data, err := p.podman(ctx, "container", "inspect", name)
	var boxes []struct {
		ImageName  string
		Config     struct{ Labels map[string]string }
		State      struct{ Running bool }
		HostConfig struct {
			NetworkMode string
			Privileged  bool
		}
		Mounts []struct {
			Type, Source, Destination string
			RW                        bool
		}
	}
	if err != nil || json.Unmarshal(data, &boxes) != nil || len(boxes) != 1 {
		return fmt.Errorf("%w: cannot verify container %s", ErrUnavailable, name)
	}
	b := boxes[0]
	label := "v2"
	if read {
		label = "v2-read"
	}
	wantNet := "none"
	if !read && p.Network {
		wantNet = "pasta"
	}
	netOK := b.HostConfig.NetworkMode == wantNet
	if b.Config.Labels["app"] != "raygent-workbox" || b.Config.Labels["raygent.layout"] != label || b.HostConfig.Privileged || !netOK ||
		(p.Image == "" && b.ImageName != p.image()) {
		return fmt.Errorf("%w: %s has different isolation or image settings. Inspect it with podman container inspect and rename it to preserve it before retrying", ErrUnavailable, name)
	}
	var got []mount
	for _, m := range b.Mounts {
		if m.Type == "bind" {
			got = append(got, mount{filepath.Clean(m.Source), m.Destination, m.RW})
		}
	}
	key := func(ms []mount) []string {
		var out []string
		for _, m := range ms {
			out = append(out, fmt.Sprintf("%s\x00%s\x00%v", filepath.Clean(m.Source), m.Destination, m.RW))
		}
		sort.Strings(out)
		return out
	}
	g, w := key(got), key(want)
	if strings.Join(g, "\n") == strings.Join(w, "\n") {
		return nil
	}
	// Same root and scratch: only the protected set moved (a protected folder appeared).
	if len(got) > 0 && slicesContain(g, key(want[:2])) {
		return errProtectedChanged
	}
	return fmt.Errorf("%w: %s mounts a different SolDrive or scratch folder. Inspect it with podman container inspect and rename it to preserve it before retrying", ErrUnavailable, name)
}

func slicesContain(have, want []string) bool {
	for _, w := range want {
		found := false
		for _, h := range have {
			found = found || h == w
		}
		if !found {
			return false
		}
	}
	return true
}

// ensureLayoutLocked creates and starts the v2 box (read false) or its read-only view (read
// true). p.mu held. A box whose protected set changed is recreated when no job of this runner
// is running in it; its /work and /scratch content is untouched, its packages start fresh.
func (p *Podman) ensureLayoutLocked(ctx context.Context, read bool) error {
	if err := p.statusLocked(ctx); err != nil {
		return err
	}
	if err := p.prepareLayout(); err != nil {
		return err
	}
	ms, err := p.layoutMounts(read)
	if err != nil {
		return err
	}
	name := p.name()
	if read {
		name = p.readName()
	}
	create := func() error {
		if err := p.prepareImage(ctx); err != nil {
			return err
		}
		if out, err := p.podman(ctx, p.layoutArgs(read, ms)...); err != nil {
			return fmt.Errorf("%w: creating the Workbox: %s", ErrUnavailable, lastLine(out, err))
		}
		return nil
	}
	out, err := p.podman(ctx, "container", "exists", name)
	switch {
	case missing(err):
		if err := create(); err != nil {
			return err
		}
	case err != nil:
		return fmt.Errorf("%w: podman container exists: %s", ErrUnavailable, lastLine(out, err))
	}
	if err := p.inspectLayout(ctx, name, read, ms); errors.Is(err, errProtectedChanged) {
		if p.active.Load() > 0 {
			return fmt.Errorf("%w: a protected SolDrive folder appeared; the Workbox is recreated once the running jobs end. Retry then", ErrUnavailable)
		}
		if out, err := p.podman(ctx, "rm", "-f", "-t", "1", name); err != nil {
			return fmt.Errorf("%w: recreating the Workbox: %s", ErrUnavailable, lastLine(out, err))
		}
		if err := create(); err != nil {
			return err
		}
		if !read {
			p.note = "The Workbox was recreated because a protected SolDrive folder appeared; files in /work are unchanged, installed packages start fresh."
			p.ready = false
		}
		if err := p.inspectLayout(ctx, name, read, ms); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if out, err := p.podman(ctx, "start", name); err != nil {
		return fmt.Errorf("%w: starting the Workbox: %s", ErrUnavailable, lastLine(out, err))
	}
	if read {
		return nil
	}
	if !p.ready && p.Image == "" {
		const initAPT = `if [ "$(awk '{n+=$3} END {print n}' /proc/self/uid_map)" = 1 ]; then printf '%s\n' 'APT::Sandbox::User "root";' > /etc/apt/apt.conf.d/99raygent-single-id; fi`
		if out, err := p.podman(ctx, "exec", name, "sh", "-ec", initAPT); err != nil {
			return fmt.Errorf("%w: preparing apt: %s", ErrUnavailable, lastLine(out, err))
		}
	}
	p.ready = true
	return nil
}

// Stop stops the Chat Workbox and its read-only view, ending every job running in them. Their
// filesystems (installed packages, /root) are kept; the next job starts them again. It is what
// revoking or narrowing Chat access does to jobs that are still running.
func (p *Podman) Stop(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ready = false
	if err := p.statusLocked(ctx); err != nil {
		return nil // nothing can be running
	}
	names := []string{p.name()}
	if p.Layout != nil {
		names = append(names, p.readName())
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	out, err := p.podman(ctx, append([]string{"stop", "--ignore", "-t", "1"}, names...)...)
	if err != nil {
		return fmt.Errorf("stopping the Workbox: %s", lastLine(out, err))
	}
	return nil
}

// Root is the host folder mounted at /work, for the Chat access panel.
func (p *Podman) Root() string { return p.WorkDir }

// Protected lists the protected paths as the Chat access panel shows them.
func (p *Podman) Protected() (readOnly, hidden []string) {
	if p.Layout == nil {
		return nil, nil
	}
	return append([]string(nil), p.Layout.ReadOnly...), append([]string(nil), p.Layout.Hidden...)
}

// pruneJobs removes job folders older than a day from the runner-local scratch folder.
func (p *Podman) pruneJobs() {
	dir := filepath.Join(p.Layout.Scratch, "jobs")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	cut := time.Now().Add(-24 * time.Hour)
	for _, e := range ents {
		if info, err := e.Info(); err == nil && e.IsDir() && info.ModTime().Before(cut) {
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// allowedProject refuses a project folder inside a read-only or hidden path (unless inside a
// path opened read-write again): the core creates project folders on the host, so the mount
// masks alone would not stop it.
func (p *Podman) allowedProject(rel string) error {
	if p.Layout == nil || rel == "" {
		return nil
	}
	in := func(list []string) bool {
		for _, x := range list {
			x = filepath.ToSlash(filepath.Clean(x))
			if rel == x || strings.HasPrefix(rel, x+"/") {
				return true
			}
		}
		return false
	}
	if in(p.Layout.Hidden) || in(p.Layout.ReadOnly) && !in(p.Layout.Writable) {
		return fmt.Errorf("project %q is in a protected SolDrive folder; choose another folder under /work", rel)
	}
	return nil
}

// ContainerName is the read-write Workbox's container name.
func (p *Podman) ContainerName() string { return p.name() }
