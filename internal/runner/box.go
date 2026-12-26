package runner

import (
	"bufio"
	"context"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/sandbox"
)

// CoderShell is the terminal's Coder: the v1 Workbox on Workspace, shared by its sessions.
type CoderShell struct{ *Podman }

func (c CoderShell) Status() sandbox.Status {
	return sandbox.Status{Available: true, Reason: "Rootless Workbox at /work. Commands require Podman."}
}

// Commands run inside the container under a keeper (internal/proc): one `podman exec` stays
// open per container and carries every command, so a command does not cost an exec, and killing
// that client kills nothing. The keeper is Raygent's own static binary, copied into the
// container once per version. Its files live in the container's own layer, out of /work.

// walkEvery is how often a drive is compared again with the masks of its running box, so a
// private file that appears later is noticed without walking the drive for every command.
const walkEvery = 15 * time.Second

// Box is the read-write container.
func (p *Podman) Box(ctx context.Context, _ string) (proc.Box, error) { return p.box(ctx, false) }

// View is the read-only, offline view of the drive, for a kernel that cannot make a single
// command read-only.
func (p *Podman) View(ctx context.Context, _ string) (proc.Box, error) {
	if p.Layout == nil {
		return nil, errors.New("this Workbox has no read-only view")
	}
	return p.box(ctx, true)
}

// Again is the box of a command that ran before Raygent restarted, nil when it is not here.
func (p *Podman) Again(_, key string) proc.Box {
	for _, c := range []container{{p, false}, {p, true}} {
		if c.Key() == key {
			return c
		}
	}
	return nil
}

// Start is where the shell of a new chat starts: outside the synced drive where there is one.
func (p *Podman) Start() string {
	if p.Layout != nil {
		return "/scratch"
	}
	return "/work"
}

// Mount is the folder mounted at /work.
func (p *Podman) Mount(string) string { return p.WorkDir }

func (p *Podman) box(ctx context.Context, read bool) (proc.Box, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := checkAccess(ctx); err != nil {
		return nil, err
	}
	if p.Layout == nil {
		return container{p, read}, nil
	}
	n := 0
	if read {
		n = 1
	}
	if p.masks[n] == nil {
		if err := p.ensureLayoutLocked(ctx, read); err != nil {
			return nil, err
		}
	} else if time.Since(p.walked) > walkEvery {
		ms, err := p.layoutMounts(read)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(ms, func(m mount) bool { return !slices.Contains(p.masks[n], m) }) {
			// Let the full check say what changed.
			if err := p.ensureLayoutLocked(ctx, read); err != nil {
				p.masks[n] = nil
				return nil, err
			}
		}
		p.walked = time.Now()
	}
	return container{p, read}, nil
}

// container is a box of this package as the process manager sees it.
type container struct {
	p    *Podman
	read bool
}

func (c container) Key() string {
	if c.read {
		return "podman:" + c.p.readName()
	}
	return "podman:" + c.p.target()
}
func (c container) Env() []string    { return nil }
func (c container) User() (int, int) { return 0, 0 }

func (c container) target() string {
	if c.read {
		return c.p.readName()
	}
	return c.p.target()
}

// Connect joins the keeper in the container. Only with start does it create or start one.
func (c container) Connect(ctx context.Context, start bool) (io.ReadWriteCloser, error) {
	p := c.p
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	if c.read {
		n = 1
	}
	if start {
		if err := checkAccess(ctx); err != nil {
			return nil, err
		}
		if p.project != "" {
			if err := checkProjectTree(ctx, p.WorkDir, false); err != nil {
				return nil, err
			}
		}
		if time.Since(p.ensured[n]) > 2*time.Second {
			var err error
			if c.read {
				err = p.ensureLayoutLocked(ctx, true)
			} else {
				err = p.ensureLocked(ctx)
			}
			if err != nil {
				return nil, err
			}
			if err := checkAccess(ctx); err != nil {
				return nil, err
			}
		}
	} else {
		if err := p.statusLocked(ctx); err != nil {
			return nil, err
		}
		out, err := p.podman(ctx, "container", "inspect", "--format", "{{.State.Running}}", c.target())
		if err != nil || strings.TrimSpace(string(out)) != "true" {
			return nil, proc.ErrGone
		}
	}
	p.ensured[n] = time.Time{}
	h, err := boxHelper()
	if err != nil {
		return nil, err
	}
	for try := 0; ; try++ {
		conn, ready, err := p.join(ctx, c.target(), h.Name)
		if err != nil || ready {
			return conn, err
		}
		if try > 0 {
			return nil, errors.New("Raygent's helper could not be copied into the container")
		}
		if err := p.install(ctx, c.target(), h); err != nil {
			return nil, err
		}
	}
}

// boxDir finds a private place in the container that commands may run from.
const boxDir = `for d in /var/lib/raygent-box "/tmp/.raygent-box-$(id -u)"; do mkdir -p -m 700 "$d" 2>/dev/null && [ -w "$d" ] && break; done; cd "$d" || exit 1; `

// join starts the client of the keeper. ready is false when the container lacks this version.
func (p *Podman) join(ctx context.Context, target, helper string) (io.ReadWriteCloser, bool, error) {
	args := proc.ServeArgs("$d/run")
	script := boxDir + `if [ -x "./$1" ]; then echo ready; exec "$d/$1" ` + args[0] + " " + args[1] + ` "$d/run"; else echo missing; fi`
	// No detach keys: the stream is binary and may hold them.
	cmd := exec.Command(p.bin(), "exec", "-i", "--detach-keys=", target, "sh", "-c", script, "sh", helper)
	cmd.Env = append(os.Environ(), p.Env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, false, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	why := &tailBuffer{}
	cmd.Stderr = why
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	c := &execConn{cmd: cmd, in: in, r: bufio.NewReaderSize(out, 64<<10)}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	line, err := c.r.ReadString('\n')
	if !stop() {
		return nil, false, ctx.Err()
	}
	switch strings.TrimSpace(line) {
	case "ready":
		return c, true, nil
	case "missing":
		c.Close()
		return nil, false, nil
	}
	c.Close()
	return nil, false, fmt.Errorf("%w: the container did not take a command: %s", ErrUnavailable, lastLine(why.bytes(), errors.Join(err, errors.New("no answer"))))
}

func (p *Podman) install(ctx context.Context, target string, h proc.HelperFile) error {
	f, err := os.Open(h.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	ctx, stop := context.WithTimeout(ctx, 2*time.Minute)
	defer stop()
	// Older versions go: one that still runs keeps its open file.
	cmd := exec.CommandContext(ctx, p.bin(), "exec", "-i", "--detach-keys=", target, "sh", "-c",
		boxDir+`t=".new-$$"; cat >"$t" && chmod 700 "$t" && { for f in helper-*; do [ -f "$f" ] && rm -f "$f"; done; mv "$t" "$1"; }`, "sh", h.Name)
	cmd.Env = append(os.Environ(), p.Env...)
	cmd.Stdin = f
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: copying Raygent's helper into the container: %s", ErrUnavailable, lastLine(out, err))
	}
	return nil
}

// boxHelper is a Raygent that runs inside a Linux container of this machine: this binary when
// it is static, else raygent-box beside it (what the macOS packages carry).
var boxHelper = sync.OnceValues(func() (proc.HelperFile, error) {
	self, err := os.Executable()
	if err != nil {
		return proc.HelperFile{}, err
	}
	if runtime.GOOS == "linux" && static(self) {
		return proc.Helper(self)
	}
	// Beside it from `make package`, with the voice engines in a release.
	for _, p := range []string{"raygent-box", "voice/raygent-box"} {
		if p = filepath.Join(filepath.Dir(self), p); static(p) {
			return proc.Helper(p)
		}
	}
	return proc.HelperFile{}, fmt.Errorf("%w: this Raygent cannot run inside the container. Install the released package, build it with CGO_ENABLED=0, or put a static Linux build beside it as raygent-box", ErrUnavailable)
})

// static reports whether p is a Linux program that needs no loader.
func static(p string) bool {
	f, err := elf.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	return !slices.ContainsFunc(f.Progs, func(x *elf.Prog) bool { return x.Type == elf.PT_INTERP })
}

// execConn is the stream of a `podman exec`.
type execConn struct {
	cmd  *exec.Cmd
	in   io.WriteCloser
	r    *bufio.Reader
	once sync.Once
}

func (c *execConn) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *execConn) Write(b []byte) (int, error) { return c.in.Write(b) }
func (c *execConn) Close() error {
	c.once.Do(func() {
		c.in.Close()
		_ = c.cmd.Process.Kill()
		go func() { _ = c.cmd.Wait() }()
	})
	return nil
}

// tailBuffer keeps the end of what podman complains about.
type tailBuffer struct {
	mu sync.Mutex
	b  []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > 4096 {
		t.b = t.b[len(t.b)-4096:]
	}
	return len(p), nil
}

func (t *tailBuffer) bytes() []byte {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.b)
}
