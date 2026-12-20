package runner

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/apv022/raygent/internal/sandbox"
)

// CoderShell uses the same device-local container as Chat. No model command
// is interpreted by a host shell or saved into a synchronized script file.
type CoderShell struct{ Box *Podman }

func (c CoderShell) Status() sandbox.Status {
	return sandbox.Status{Available: true, Reason: "Rootless Workbox at /work. Commands require Podman."}
}

func (c CoderShell) Run(ctx context.Context, r sandbox.Request) (sandbox.Result, error) {
	dir := path.Clean(r.Dir)
	if dir != "/work" && !strings.HasPrefix(dir, "/work/") {
		dir = "/work"
	}
	p := c.Box
	if r.Timeout <= 0 {
		r.Timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, r.Timeout)
	defer cancel()
	p.mu.Lock()
	err := p.ensureLocked(ctx)
	p.mu.Unlock()
	if err != nil {
		return sandbox.Result{}, err
	}
	cmd := exec.CommandContext(ctx, p.bin(), "exec", "-i", "--workdir", dir, p.target(), "sh", "-c", r.Command)
	cmd.Env = append(os.Environ(), p.Env...)
	var out cappedOutput
	cmd.Stdout, cmd.Stderr = &out, &out
	start := time.Now()
	err = cmd.Run()
	if p.project != "" && ctx.Err() != nil {
		// Killing a Podman client alone leaves the command alive. Only stop the
		// dedicated task container, preserving its filesystem for the next turn.
		stop, cancelStop := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelStop()
		if _, stopErr := p.podman(stop, "stop", "--time", "1", p.target()); stopErr != nil {
			return sandbox.Result{}, errors.New("Coder interruption requested but container stop is unconfirmed")
		}
	}
	result := sandbox.Result{Output: out, Duration: time.Since(start)}
	var ee *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		result.TimedOut = true
		result.ExitCode = -1
	case ctx.Err() != nil:
		return result, ctx.Err()
	case errors.As(err, &ee):
		result.ExitCode = ee.ExitCode()
	case err != nil:
		return result, err
	}
	return result, nil
}

type cappedOutput []byte

func (b *cappedOutput) Write(p []byte) (int, error) {
	*b = append(*b, p[:min(len(p), (4<<20)-len(*b))]...)
	return len(p), nil
}
