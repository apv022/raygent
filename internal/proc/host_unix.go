//go:build linux || darwin

package proc

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"
)

// HostBox runs commands directly on this machine: no isolation. Its keeper is a process of its
// own, so commands outlive a restart of Raygent.
type HostBox struct {
	// Dir is the keeper's private, node-local folder.
	Dir string
	// Environ is the whole environment of commands, so none of Raygent's own is inherited.
	Environ []string
	// UID and GID, when UID > 0, are who commands run as.
	UID, GID int
}

func (h *HostBox) Key() string      { return "host" }
func (h *HostBox) Env() []string    { return h.Environ }
func (h *HostBox) User() (int, int) { return h.UID, h.GID }

func (h *HostBox) Connect(ctx context.Context, start bool) (io.ReadWriteCloser, error) {
	dir := h.Dir
	// A Unix socket path is short: a deep state folder gets a private folder elsewhere.
	if len(dir) > 80 {
		dir = filepath.Join(os.TempDir(), "raygent-host-"+shortHash(h.Dir))
	}
	sock := filepath.Join(dir, "keeper.sock")
	if c, err := net.Dial("unix", sock); err == nil {
		return c, nil
	}
	if !start {
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil, ErrGone
		}
		if ents, _ := os.ReadDir(dir); !hasDirs(ents) {
			return nil, ErrGone
		}
		// A new keeper can still tell how the last one's commands ended.
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(self, ServeArgs(dir)...)
	cmd.Dir = "/"
	cmd.Env = h.Environ
	if cmd.Env == nil {
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer null.Close()
	cmd.Stdin, cmd.Stdout = null, null
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	died := make(chan struct{})
	go func() { _ = cmd.Wait(); close(died) }()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if c, err := net.Dial("unix", sock); err == nil {
			return c, nil
		}
		select {
		case <-died:
			if c, err := net.Dial("unix", sock); err == nil {
				return c, nil
			}
			return nil, errors.New("the shell's keeper did not start")
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Millisecond):
		}
	}
	return nil, errors.New("the shell's keeper did not answer")
}

func hasDirs(ents []os.DirEntry) bool {
	for _, e := range ents {
		if e.IsDir() {
			return true
		}
	}
	return false
}
