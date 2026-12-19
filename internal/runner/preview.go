package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/apv022/raygent/internal/preview"
)

// ErrPreviewOff is returned while previews are not enabled for this host.
var ErrPreviewOff = errors.New("previews are off on this host: a preview needs a network port, which the workbox does not have by default. The owner can turn it on with [runner] preview = true (the port is published on 127.0.0.1 only); nothing was started")

// PreviewName is the container name of the preview on port.
func (p *Podman) previewName(port int) string { return fmt.Sprintf("%s-preview-%d", p.name(), port) }

// PreviewArgs are the podman arguments of a preview container (exported for tests). It is a
// separate, disposable container from the workbox: the Workspace is mounted read-only, the only
// published port is bound to the host's loopback, no capabilities, no extra privileges.
func (p *Podman) PreviewArgs(s preview.Spec, project string) []string {
	wd := "/work"
	if project != "" {
		wd += "/" + project
	}
	a := []string{"run", "--rm", "--name", p.previewName(s.Port), "--label", "app=raygent-preview",
		"--network=pasta", "-p", fmt.Sprintf("127.0.0.1:%d:%d", s.Port, s.Port),
		"--cap-drop=all", "--security-opt", "no-new-privileges",
		"--pids-limit=512", "--memory=1g", "--userns=keep-id",
		"--env", "HOME=/tmp", "--workdir", wd}
	if p.Layout == nil {
		a = append(a, "-v", p.WorkDir+":/work:ro,Z")
	} else {
		// The SolDrive root, read-only, with the same hidden paths as the Workbox.
		a = append(a, "--security-opt", "label=disable")
		ms, err := p.layoutMounts(true)
		if err != nil {
			return nil
		}
		for _, m := range ms {
			if m.Destination != "/scratch" {
				a = append(a, "-v", m.Source+":"+m.Destination+":ro")
			}
		}
	}
	a = append(a, p.image())
	return append(a, s.Command...)
}

// LaunchPreview is a preview.Launcher that runs the command in a preview container. It fails
// closed: previews off, Podman unusable, or a bad project folder start nothing.
func (p *Podman) LaunchPreview(ctx context.Context, s preview.Spec) (preview.Proc, error) {
	if !p.Preview {
		return nil, ErrPreviewOff
	}
	p.mu.Lock()
	err := p.statusLocked(ctx)
	if err == nil {
		err = p.workspace()
	}
	if err == nil {
		err = p.prepareImage(ctx)
	}
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}
	project, err := cleanProject(s.Dir)
	if err == nil {
		err = p.allowedProject(project)
	}
	if err != nil {
		return nil, err
	}
	if project != "" {
		if err := p.makeProject(project); err != nil {
			return nil, err
		}
	}
	args := p.PreviewArgs(s, project)
	if args == nil {
		return nil, fmt.Errorf("%w: a protected SolDrive folder is a link", ErrUnavailable)
	}
	// The process outlives the tool call: it is tied to the preview, not to ctx.
	cmd := exec.Command(p.bin(), args...)
	out := &tailBuf{}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	pr := &previewProc{p: p, name: p.previewName(s.Port), cmd: cmd, out: out, done: make(chan struct{})}
	go func() {
		pr.err = cmd.Wait()
		close(pr.done)
	}()
	return pr, nil
}

type previewProc struct {
	p    *Podman
	name string
	cmd  *exec.Cmd
	out  *tailBuf
	done chan struct{}
	err  error
	once sync.Once
}

func (q *previewProc) Done() <-chan struct{} { return q.done }
func (q *previewProc) Err() error {
	select {
	case <-q.done:
		return q.err
	default:
		return nil
	}
}
func (q *previewProc) Output() string { return q.out.String() }

// Stop stops the container (which removes it) and the podman client.
func (q *previewProc) Stop() error {
	q.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, _ = q.p.podman(ctx, "stop", "-t", "2", q.name)
		select {
		case <-q.done:
		case <-time.After(3 * time.Second):
			_ = q.cmd.Process.Kill()
			<-q.done
		}
	})
	return nil
}

// tailBuf keeps the last 4 KiB of output.
type tailBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (t *tailBuf) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b.Write(p)
	if t.b.Len() > 4096 {
		s := t.b.Bytes()[t.b.Len()-4096:]
		t.b = *bytes.NewBuffer(append([]byte(nil), s...))
	}
	return len(p), nil
}

func (t *tailBuf) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.TrimSpace(t.b.String())
}
