package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
)

// Host runs commands directly on this machine with /bin/sh: no isolation at all.
// It is the `--dev-unsandboxed` mode of milestone M1. Commands can touch every
// file the process can, so run Raygent inside a throwaway container or VM when
// using it (see scripts/raygent-box.sh).
type Host struct {
	// Workspace replaces the sandbox path /workspace in Request.Dir, so the
	// tools' default working directory lands in the agent's workspace.
	Workspace string
	// DefaultTimeout applies when a request has none. Default 2 minutes.
	DefaultTimeout time.Duration
	// MaxOutput caps captured output in bytes. Default 4 MiB.
	MaxOutput int
	// UID and GID, when UID > 0, are the user commands run as (the core runs as root in the
	// box and drops to this user for every command, with no capabilities).
	UID, GID int
	// Env is the environment for commands; nil means a minimal one
	// (PATH, HOME, LANG, TERM) so the core's own secrets are not inherited.
	Env []string
}

var _ Runner = (*Host)(nil)

func (h *Host) Status() Status {
	if h.UID > 0 {
		return Status{Available: true, Reason: "shell runs as its own user, without access to keys, rules or sessions"}
	}
	return Status{Available: true, Reason: "UNSANDBOXED: shell runs directly on the host (--dev-unsandboxed)"}
}

func (h *Host) Run(ctx context.Context, r Request) (Result, error) {
	timeout := r.Timeout
	if timeout == 0 {
		timeout = h.DefaultTimeout
	}
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	dir := r.Dir
	if h.Workspace != "" {
		if dir == "" || dir == "/workspace" {
			dir = h.Workspace
		} else if len(dir) > len("/workspace/") && dir[:len("/workspace/")] == "/workspace/" {
			dir = h.Workspace + dir[len("/workspace"):]
		}
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		dir = h.Workspace
	}

	cmd := exec.Command(shellPath(), "-c", r.Command)
	cmd.Dir = dir
	cmd.Env = h.Env
	if cmd.Env == nil {
		cmd.Env = minimalEnv()
	}
	cmd.Stdin = nil
	limit := h.MaxOutput
	if limit == 0 {
		limit = 4 << 20
	}
	out := &capped{max: limit}
	cmd.Stdout, cmd.Stderr = out, out
	// Own process group, so a timeout kills the whole tree.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if h.UID > 0 {
		cmd.SysProcAttr.Credential = &syscall.Credential{Uid: uint32(h.UID), Gid: uint32(h.GID), Groups: []uint32{}}
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return Result{}, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var err error
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		err = <-done
	}
	res := Result{Output: out.Bytes(), Duration: time.Since(start), TimedOut: errors.Is(ctx.Err(), context.DeadlineExceeded)}
	var ee *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &ee):
		res.ExitCode = ee.ExitCode()
		if res.ExitCode < 0 {
			res.ExitCode = 128 + int(syscall.SIGKILL)
		}
	default:
		return res, err
	}
	return res, nil
}

func minimalEnv() []string {
	env := []string{"PATH=" + firstNonEmpty(os.Getenv("PATH"), "/usr/local/bin:/usr/bin:/bin:/system/bin"), "LANG=C.UTF-8", "TERM=dumb"}
	if h := os.Getenv("HOME"); h != "" {
		env = append(env, "HOME="+h)
	}
	return env
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// capped is a buffer that keeps the first max bytes and notes the rest was cut.
type capped struct {
	buf bytes.Buffer
	max int
	cut bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		if len(p) > room {
			c.buf.Write(p[:room])
			c.cut = true
		} else {
			c.buf.Write(p)
		}
	} else if len(p) > 0 {
		c.cut = true
	}
	return len(p), nil
}

func (c *capped) Bytes() []byte {
	if c.cut {
		return append(c.buf.Bytes(), []byte("\n[output cut at the runner's limit]\n")...)
	}
	return c.buf.Bytes()
}

// shellPath is /bin/sh, or Android's /system/bin/sh where there is no /bin/sh.
func shellPath() string {
	if _, err := os.Stat("/bin/sh"); err != nil {
		if _, err := os.Stat("/system/bin/sh"); err == nil {
			return "/system/bin/sh"
		}
	}
	return "/bin/sh"
}
