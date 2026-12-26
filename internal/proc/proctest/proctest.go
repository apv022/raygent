// Package proctest gives tests a box for commands without a container: the real process keeper
// on this machine, started in a folder of the test. Only tests import it.
package proctest

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/apv022/raygent/internal/proc"
	"github.com/apv022/raygent/internal/sandbox"
)

// Place stands in for a container (Coder's sandbox.Runner). Dir is its working folder.
type Place struct {
	Dir string
	// Down, when set, is why nothing can run.
	Down error
	// Host makes the box count as this machine itself, so the file tools run in-process.
	Host bool

	mu   sync.Mutex
	keep string
	used int
}

// New returns a box that works in dir ("" makes a folder).
func New(t testing.TB, dir string) *Place {
	t.Helper()
	if !proc.Supported() {
		t.Skip("commands cannot run on this system")
	}
	if dir == "" {
		dir = t.TempDir()
	}
	return &Place{Dir: dir, keep: t.TempDir()}
}

func (b *Place) Status() sandbox.Status {
	if b.Down != nil {
		return sandbox.Status{Reason: b.Down.Error()}
	}
	return sandbox.Status{Available: true}
}

func (b *Place) Box(context.Context, string) (proc.Box, error) {
	if b.Down != nil {
		return nil, b.Down
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.used++
	return &proc.HostBox{Dir: filepath.Join(b.keep, "k"), Environ: []string{"PATH=" + os.Getenv("PATH"), "HOME=" + b.Dir}}, nil
}

// Again is the box of a command from before a restart.
func (b *Place) Again(string, string) proc.Box { x, _ := b.Box(context.Background(), ""); return x }

// Used counts how often something ran or was read in the box.
func (b *Place) Used() int { b.mu.Lock(); defer b.mu.Unlock(); return b.used }

func (b *Place) Mount(string) string {
	if b.Host {
		return sandbox.HostMount
	}
	return ""
}

func (b *Place) Start() string { return b.Dir }

// Chat is the same box as Chat's runner.Runner.
type Chat struct{ *Place }

func (c Chat) Status(context.Context) error { return c.Down }

// Manager starts a process manager that stops everything when the test ends.
func Manager(t testing.TB, sessions ...string) *proc.Manager {
	t.Helper()
	m, err := proc.New(proc.Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	m.Reattach(func(proc.Info) proc.Box { return nil })
	t.Cleanup(func() {
		for _, s := range sessions {
			_ = m.Forget(context.Background(), s)
		}
		m.Close()
	})
	return m
}

// Run runs one command in a box and returns its output and exit status. ReadOnly commands use
// the box's read-only view where it has one and the kernel cannot do it.
func Run(t testing.TB, at interface {
	Box(context.Context, string) (proc.Box, error)
}, session, dir, cmd string, readOnly bool) (string, int, error) {
	t.Helper()
	m := Manager(t, session)
	ctx, stop := context.WithTimeout(context.Background(), 5*time.Minute)
	defer stop()
	box, err := at.Box(ctx, session)
	if err != nil {
		return "", -1, err
	}
	spec := proc.Spec{Session: session, Command: cmd, Dir: dir, ReadOnly: readOnly}
	p, err := m.Start(ctx, box, spec)
	if v, ok := at.(interface {
		View(context.Context, string) (proc.Box, error)
	}); ok && errors.Is(err, proc.ErrNoReadOnly) {
		if box, err = v.View(ctx, session); err == nil {
			spec.ReadOnly = false
			p, err = m.Start(ctx, box, spec)
		}
	}
	if err != nil {
		return "", -1, err
	}
	p.Watch(ctx, 0, func(i proc.Info, _ int64) bool { return i.Done() })
	i := p.Report()
	b, _ := p.Out().Range(0, p.Out().Size())
	if i.ExitCode == nil {
		return string(b), -1, errors.New(i.Reason)
	}
	return string(b), *i.ExitCode, nil
}
