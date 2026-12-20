// Package runner runs Python and approved utilities for the `run` grant inside the host's
// workbox: one named, persistent, rootless Podman container per execution host (TASKS.md "Beta
// 8 priority: persistent sandboxed workbox"). It is reused across conversations and restarts
// (no --rm), so installed packages, caches and Python environments survive a stop/start; a job
// is a `podman exec` in it, and cancelling ends the job, not the workbox. Reset removes and
// recreates it.
//
// Chat v2 uses the protected drive layout and separate offline read view in layout.go.
// Coder uses only a project bind. Legacy v1 retains its original Workspace.
// When Podman can't run here, the runner says so with the exact error and runs nothing: never
// on the host, never on another machine.
package runner

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Job is one run in the workbox.
type Job struct {
	// Language is "python" (the script runs with python3) or "sh" (an approved utility line).
	Language string
	Script   string
	// Files are extra input files placed beside the script, name -> content.
	Files   map[string]string
	Timeout time.Duration
	// Project is an optional subfolder of the work directory the job runs in (a relative path,
	// no "..", no hidden or job-internal folders, no links). Empty: the job's own folder.
	Project string
	// ReadOnly runs the job in the Workbox v2's read-only view (/work and /scratch read-only,
	// read-only root filesystem, no network). The caller sets it only for a provable read.
	ReadOnly bool
}

// Result is a finished job.
type Result struct {
	Output   string
	ExitCode int
	TimedOut bool
	// Dir is the job's folder under the work directory, where its script and files stay.
	Dir string
}

// Runner runs jobs.
type Runner interface {
	// Status is nil when jobs can run, else why not (the exact error).
	Status(ctx context.Context) error
	Run(ctx context.Context, j Job) (Result, error)
}

// ErrUnavailable wraps every "can't run here" answer.
var ErrUnavailable = errors.New("the Podman workbox is unavailable; nothing was run (not on this host, not elsewhere)")

// Podman is the rootless Podman workbox of this host.
type Podman struct {
	// Bin is the podman command; empty: RAYGENT_PODMAN, else "podman" on PATH.
	Bin string
	// Name is the workbox container's name; default "raygent-workbox".
	Name string
	// Image is the workbox image; default DefaultImage.
	Image string
	// WorkDir is the host folder mounted at /work (created if missing). Required to run.
	WorkDir string
	// Network turns the workbox's network on (the owner's explicit choice); default none.
	Network bool
	// Preview lets the agent start a preview server (a separate container with one port
	// published on 127.0.0.1); off by default, the owner's explicit choice.
	Preview bool
	// Env is extra environment for podman itself (CONTAINERS_CONF and the like), never for jobs.
	Env []string
	// Layout, when set, makes this the Chat Workbox v2: WorkDir is the runner's SolDrive root,
	// with protected paths and runner-local scratch (layout.go). nil: the v1 box, which mounts
	// WorkDir alone (Workspace) and keeps job scripts in it.
	Layout *Layout

	compat          atomic.Bool // A never-started legacy Chat container still occupies the old name.
	requireExisting bool
	containerID     string
	project         string // Expected identity of an existing Coder project, never created implicitly.
	mu              sync.Mutex
	status          error
	ready           bool
	active          atomic.Int32 // jobs running now
	note            string       // told with the next job's result, once
}

func (p *Podman) bin() string {
	if p.Bin != "" {
		return p.Bin
	}
	if b := os.Getenv("RAYGENT_PODMAN"); b != "" {
		return b
	}
	return "podman"
}

func (p *Podman) name() string {
	if p.Name != "" {
		return p.Name
	}
	if p.Image != "" && p.Layout == nil {
		return "raygent-workbox"
	}
	name := "raygent-workbox-v1"
	if p.Layout != nil {
		name = "raygent-workbox-v2"
	}
	if p.Network {
		name += "-net"
	}
	if p.compat.Load() && p.Layout == nil {
		name += "-rootless"
	}
	return name
}

func (p *Podman) image() string {
	if p.Image != "" {
		return p.Image
	}
	if p.project != "" {
		return coderImage
	}
	return DefaultImage
}

func (p *Podman) podman(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, p.bin(), args...)
	cmd.Env = append(os.Environ(), p.Env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return append(stdout.Bytes(), stderr.Bytes()...), err
	}
	return stdout.Bytes(), nil
}

// Status checks that rootless Podman works here (`podman info`). A failure is kept, so a
// blocked host answers at once; Reset clears it.
func (p *Podman) Status(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statusLocked(ctx)
}

func (p *Podman) statusLocked(ctx context.Context) error {
	if p.status != nil || p.ready {
		return p.status
	}
	if _, err := exec.LookPath(p.bin()); err != nil {
		p.status = fmt.Errorf("%w: %v", ErrUnavailable, err)
		return p.status
	}
	if p.WorkDir == "" {
		p.status = fmt.Errorf("%w: no work directory is set for the workbox", ErrUnavailable)
		return p.status
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := p.podman(ctx, "info", "--format", "{{.Host.Security.Rootless}}")
	if err != nil {
		p.status = fmt.Errorf("%w: podman info: %s", ErrUnavailable, lastLine(out, err))
		return p.status
	}
	if strings.TrimSpace(string(out)) != "true" {
		p.status = fmt.Errorf("%w: podman is not rootless here; the workbox only uses rootless Podman", ErrUnavailable)
	}
	return p.status
}

// CreateArgs are the podman arguments that create the workbox (exported for tests). For a
// Workbox v2 they are the read-write box's, with the protected paths as they are now.
func (p *Podman) CreateArgs() []string {
	if p.Layout != nil {
		ms, err := p.layoutMounts(false)
		if err != nil {
			return nil
		}
		return p.layoutArgs(false, ms)
	}
	net := "--network=none"
	if p.Network {
		net = "--network=pasta"
		if p.project != "" {
			// No automatic forwarding, gateway mapping or host-loopback alias.
			net = "--network=pasta:-t,none,-u,none,-T,none,-U,none,--no-map-gw"
		}
	}
	args := []string{"create", "--name", p.name(), "--label", "app=raygent-workbox",
		net, "--http-proxy=false", "--cap-drop=all", "--security-opt", "no-new-privileges",
		"--pids-limit=1024", "--memory=2g"}
	if p.Image == "" {
		// Rootless Podman's default map already gives container 0:0 the
		// caller's UID/GID on /work. Remapping keep-id to zero can produce
		// an invalid uid_map under runc with subordinate IDs.
		args = append(args, "--pull=never", "--user=0:0", "--cap-add=CHOWN,DAC_OVERRIDE,FOWNER,SETUID,SETGID")
	} else {
		args = append(args, "--userns=keep-id")
	}
	if p.project != "" {
		return append(args, "--label", "raygent.project="+p.Name, "--env", "HOME=/root", "--workdir", "/work", "-v", p.WorkDir+":/work:rw", p.image(), "sleep", "infinity")
	}
	return append(args,
		"--env", "HOME=/work/.home", "--workdir", "/work",
		"-v", p.WorkDir+":/work:rw,Z",
		p.image(), "sleep", "infinity")
}

// ExecArgs run a job that lives in /work/<rel> (exported for tests).
func (p *Podman) ExecArgs(rel string, j Job) []string {
	cmd := []string{"python3", "main.py"}
	if j.Language == "sh" {
		cmd = []string{"sh", "main.sh"}
	}
	base := "/work/"
	if p.Layout != nil {
		base = "/scratch/"
	}
	wd := base + rel
	if j.Project != "" {
		// Run in the project folder; the script itself stays in its job folder.
		cmd[1] = base + rel + "/" + cmd[1]
		wd = "/work/" + j.Project
	}
	name := p.name()
	if p.Layout != nil && j.ReadOnly {
		name = p.readName()
	}
	args := []string{"exec", "-i", "--workdir", wd}
	if p.Layout != nil {
		args = append(args, "--env", "JOB_DIR="+base+rel)
	}
	return append(append(args, name), cmd...)
}

// ensure creates the workbox if it doesn't exist and starts it if it is stopped. p.mu held.
func (p *Podman) ensureLocked(ctx context.Context) error {
	if p.Layout != nil {
		return p.ensureLayoutLocked(ctx, false)
	}
	if err := p.statusLocked(ctx); err != nil {
		return err
	}
	if err := p.workspace(); err != nil {
		return err
	}
	if out, err := p.podman(ctx, "container", "exists", p.name()); err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) || ee.ExitCode() != 1 {
			return fmt.Errorf("%w: podman container exists: %s", ErrUnavailable, lastLine(out, err))
		}
		if p.requireExisting {
			return fmt.Errorf("%w: the project container was removed. Start a new Coder task", ErrUnavailable)
		}
		if err := p.checkLegacy(ctx); err != nil {
			return err
		}
		if err := p.prepareImage(ctx); err != nil {
			return err
		}
		if err := p.workspace(); err != nil {
			return err
		}
		if out, err := p.podman(ctx, p.CreateArgs()...); err != nil {
			return fmt.Errorf("%w: creating the workbox: %s", ErrUnavailable, lastLine(out, err))
		} else if p.project != "" {
			p.containerID = strings.TrimSpace(string(out))
			if !validID(p.containerID) {
				return errors.New("could not record project container ID")
			}
		}
	} else if p.project != "" && !p.requireExisting {
		return errors.New("a container already occupies this task name. Nothing started")
	}
	legacy, err := p.inspectBox(ctx)
	if err != nil {
		return err
	}
	// Podman create persists the old map even when the first start fails.
	// Leave that object untouched and use a stable sibling with the same
	// workspace. Never split a used Workbox or a bound Coder task.
	if legacy && p.Image == "" && p.Name == "" && p.project == "" && !p.requireExisting && !p.compat.Load() {
		p.compat.Store(true)
		return p.ensureLocked(ctx)
	}
	if out, err := p.podman(ctx, "start", p.target()); err != nil {
		return fmt.Errorf("%w: starting the workbox: %s", ErrUnavailable, lastLine(out, err))
	}
	if p.project != "" {
		if err := p.workspace(); err != nil {
			return err
		}
		out, err := p.podman(ctx, "exec", p.target(), "stat", "-c", "%d:%i", "/work")
		if err != nil || strings.TrimSpace(string(out)) != p.project {
			return fmt.Errorf("%w: project mount identity mismatch", ErrUnavailable)
		}
	}
	// Single-ID rootless installations cannot switch to Debian's _apt
	// account. Keep the normal downloader sandbox on multi-ID hosts.
	if !p.ready && p.Image == "" {
		const initAPT = `if [ "$(awk '{n+=$3} END {print n}' /proc/self/uid_map)" = 1 ]; then printf '%s\n' 'APT::Sandbox::User "root";' > /etc/apt/apt.conf.d/99raygent-single-id; fi`
		if out, err := p.podman(ctx, "exec", p.target(), "sh", "-ec", initAPT); err != nil {
			return fmt.Errorf("%w: preparing apt: %s", ErrUnavailable, lastLine(out, err))
		}
	}
	p.ready = true
	return nil
}

// Reset removes the workbox; the next job creates a fresh one. The work directory is kept.
func (p *Podman) Reset(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.ready = nil, false
	if err := p.statusLocked(ctx); err != nil {
		return err
	}
	names := []string{p.name()}
	if p.Layout != nil {
		names = append(names, p.readName())
	}
	out, err := p.podman(ctx, append([]string{"rm", "-f", "--ignore"}, names...)...)
	if err != nil {
		return fmt.Errorf("removing the workbox: %s", lastLine(out, err))
	}
	return nil
}

var safeName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Recheck after acquiring the same lock used by Stop, so a queued job cannot
// restart a revoked Workbox. Never take that lock while holding the access lock.
type accessCheckKey struct{}

func WithAccessCheck(ctx context.Context, check func() error) context.Context {
	return context.WithValue(ctx, accessCheckKey{}, check)
}
func checkAccess(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, ok := ctx.Value(accessCheckKey{}).(func() error); ok {
		return check()
	}
	return nil
}

// Run stages scripts in private runner scratch for v2 and in .raygent-jobs for v1.
func (p *Podman) Run(ctx context.Context, j Job) (Result, error) {
	switch j.Language {
	case "", "python":
		j.Language = "python"
	case "sh":
	default:
		return Result{}, fmt.Errorf("language %q is not offered (python or sh)", j.Language)
	}
	main := "main.py"
	if j.Language == "sh" {
		main = "main.sh"
	}
	for name := range j.Files {
		if !safeName.MatchString(name) || name == main {
			return Result{}, fmt.Errorf("file name %q is not allowed", name)
		}
	}
	project, err := cleanProject(j.Project)
	if err != nil {
		return Result{}, err
	}
	j.Project = project
	if err := p.allowedProject(project); err != nil {
		return Result{}, err
	}
	if j.ReadOnly && (p.Layout == nil || j.Project != "" || len(j.Files) > 0 || j.Language != "sh") {
		return Result{}, errors.New("a read-only job is a plain sh line in the Workbox v2")
	}
	p.mu.Lock()
	if err := checkAccess(ctx); err != nil {
		p.mu.Unlock()
		return Result{}, err
	}
	if p.Layout != nil && j.ReadOnly {
		err = p.ensureLayoutLocked(ctx, true)
	} else {
		err = p.ensureLocked(ctx)
	}
	note := ""
	if err == nil && !j.ReadOnly {
		note, p.note = p.note, ""
	}
	if err == nil {
		err = checkAccess(ctx)
	}
	if err == nil {
		p.active.Add(1)
	}
	p.mu.Unlock()
	if err != nil {
		return Result{}, err
	}
	defer p.active.Add(-1)
	if j.Project != "" {
		if err := p.makeProject(j.Project); err != nil {
			return Result{}, err
		}
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	jobs, prefix := p.WorkDir, ".raygent-jobs"
	if p.Layout != nil {
		p.pruneJobs()
		jobs, prefix = p.Layout.Scratch, "jobs"
	}
	rel := filepath.ToSlash(filepath.Join(prefix, time.Now().UTC().Format("20060102-150405")+"-"+hex.EncodeToString(b)))
	root, err := os.OpenRoot(jobs)
	if err != nil {
		return Result{}, err
	}
	defer root.Close()
	if err := root.MkdirAll(rel, 0o755); err != nil {
		return Result{}, err
	}
	if err := root.WriteFile(filepath.Join(rel, main), []byte(j.Script), 0o644); err != nil {
		return Result{}, err
	}
	for name, body := range j.Files {
		if err := root.WriteFile(filepath.Join(rel, name), []byte(body), 0o644); err != nil {
			return Result{}, err
		}
	}
	if j.Timeout <= 0 {
		j.Timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, j.Timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.bin(), p.ExecArgs(rel, j)...)
	cmd.Env = append(os.Environ(), p.Env...)
	var out cappedOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := checkAccess(ctx); err != nil {
		return Result{}, err
	}
	err = cmd.Run()
	r := Result{Output: string(out), Dir: rel}
	if note != "" {
		r.Output = note + "\n" + r.Output
	}
	var ee *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		r.TimedOut, r.ExitCode = true, -1
	case errors.As(err, &ee):
		r.ExitCode = ee.ExitCode()
	case err != nil:
		return r, err
	}
	return r, nil
}

// cleanProject validates a project subfolder: relative, plain names, at most 4 levels, nothing
// hidden (so never .raygent-jobs or .home) and no "..".
func cleanProject(p string) (string, error) {
	p = strings.Trim(strings.TrimSpace(p), "/")
	if p == "" {
		return "", nil
	}
	parts := strings.Split(p, "/")
	if len(parts) > 4 {
		return "", fmt.Errorf("project %q is nested too deep", p)
	}
	for _, c := range parts {
		if !safeName.MatchString(c) || strings.HasPrefix(c, ".") {
			return "", fmt.Errorf("project %q: folder names are plain letters, digits, dot-inside, dash or underscore", p)
		}
	}
	return strings.Join(parts, "/"), nil
}

// makeProject creates the project folder inside the work directory, refusing any link on the
// way (the folder syncs, so a peer could have planted one to point outside it).
func (p *Podman) makeProject(rel string) error {
	root, err := os.OpenRoot(p.WorkDir)
	if err != nil {
		return err
	}
	defer root.Close()
	cur := ""
	for _, c := range strings.Split(rel, "/") {
		cur = filepath.Join(cur, c)
		fi, err := root.Lstat(cur)
		switch {
		case os.IsNotExist(err):
			if err := root.Mkdir(cur, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		case fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir():
			return fmt.Errorf("project %q: %s is not a plain folder", rel, c)
		}
	}
	return nil
}

func lastLine(out []byte, err error) string {
	s := strings.TrimSpace(string(out))
	if s == "" {
		return err.Error()
	}
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func (p *Podman) workspace() error {
	if p.Layout != nil {
		return p.prepareLayout()
	}
	if p.project != "" {
		if id, err := projectIdentity(p.WorkDir); err != nil || id != p.project {
			return fmt.Errorf("%w: Coder project changed", ErrUnavailable)
		}
		return nil
	}
	// Do not let a synchronized Raygent or Workspace link select a different
	// mount. Check components before creating anything through them.
	if filepath.Base(p.WorkDir) == "Workspace" && filepath.Base(filepath.Dir(p.WorkDir)) == "Raygent" {
		for _, d := range []string{filepath.Dir(filepath.Dir(p.WorkDir)), filepath.Dir(p.WorkDir)} {
			fi, err := os.Lstat(d)
			if err != nil && !os.IsNotExist(err) {
				return err
			}
			if err == nil && !fi.IsDir() {
				return fmt.Errorf("%w: SolDrive and Raygent must be plain directories", ErrUnavailable)
			}
		}
	}

	if err := os.MkdirAll(p.WorkDir, 0755); err != nil {
		return err
	}
	fi, err := os.Lstat(p.WorkDir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%w: workspace must be a plain directory", ErrUnavailable)
	}
	return nil
}

// CheckRecipe runs a fixed synthetic cross-check in the existing offline
// Workbox. No workspace imports, host fallback, generated code or chat data.
func (p *Podman) CheckRecipe(ctx context.Context, steps []string) (string, error) {
	if p.Network || len(steps) == 0 || len(steps) > 8 {
		return "", errors.New("recipe tests require a bounded recipe and an offline Workbox")
	}
	for _, step := range steps {
		switch step {
		case "trim", "collapse_space", "uppercase", "lowercase":
		default:
			return "", errors.New("unsupported recipe step")
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.statusLocked(ctx); err != nil {
		return "", err
	}
	if p.Layout == nil {
		if err := p.checkBox(ctx); err != nil {
			return "", err
		}
	}
	const check = `import sys
s="  RiVer   BeTA  "
for step in sys.argv[1:]:
    s={"trim":s.strip,"collapse_space":lambda:" ".join(s.split()),"lowercase":s.lower,"uppercase":s.upper}[step]()
sys.stdout.write(s)`
	args := []string{"exec", "--workdir", "/", p.name(), "python3", "-I", "-S", "-c", check}
	if p.Layout != nil {
		// No previous Chat code, writable home, drive or project in the validator.
		args = []string{"run", "--rm", "--pull=never", "--network=none", "--http-proxy=false", "--no-hosts", "--cap-drop=all", "--security-opt=no-new-privileges", "--read-only", "--memory=128m", "--pids-limit=32", "--timeout=15", DefaultImage, "python3", "-I", "-S", "-c", check}
	}
	out, err := p.podman(ctx, append(args, steps...)...)
	if err != nil {
		return "", errors.New("synthetic check failed. Check that the offline Workbox is running with Python")
	}
	return string(out), nil
}

// Use the immutable ID for new project tasks, including cancellation.
func (p *Podman) target() string {
	if p.containerID != "" {
		return p.containerID
	}
	return p.name()
}
