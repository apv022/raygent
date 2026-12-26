// Package runner is the containers commands run in: the Chat Workbox (one persistent, rootless
// Podman container per execution host, reused across conversations and restarts) and one
// container per Coder project. internal/proc runs the commands: this package creates, checks and
// starts the container and joins the keeper inside it (box.go).
//
// Chat v2 uses the protected drive layout and separate offline read view in layout.go.
// Coder uses only a project bind. Legacy v1 retains its original Workspace.
// When Podman can't run here, the runner says so with the exact error and runs nothing: never
// on the host, never on another machine.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/apv022/raygent/internal/proc"
)

// Runner is the Chat Workbox.
type Runner interface {
	// Status is nil when commands can run, else why not (the exact error).
	Status(ctx context.Context) error
	// Box is where commands run now. It checks access and the protected folders first.
	Box(ctx context.Context, session string) (proc.Box, error)
	// Mount is the folder of this machine seen at /work, "" when there is none.
	Mount(session string) string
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
	masks           [2][]mount // the protected mounts as last verified: read-write box, read view
	walked          time.Time  // when the drive was last compared with them
	ensured         [2]time.Time
	project         string // Expected identity of an existing Coder project, never created implicitly.
	mu              sync.Mutex
	status          error
	ready           bool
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
	p.status, p.ready, p.masks, p.ensured = nil, false, [2][]mount{}, [2]time.Time{}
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
