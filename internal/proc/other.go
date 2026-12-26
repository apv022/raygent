//go:build !linux && !darwin

package proc

import (
	"context"
	"io"
)

func helperMain(string, []string) error { return ErrUnsupported }

// Supported reports whether keepers can run on this system.
func Supported() bool { return false }

// HostBox runs commands directly on this machine.
type HostBox struct {
	Dir      string
	Environ  []string
	UID, GID int
}

func (h *HostBox) Key() string      { return "host" }
func (h *HostBox) Env() []string    { return h.Environ }
func (h *HostBox) User() (int, int) { return h.UID, h.GID }
func (h *HostBox) Connect(context.Context, bool) (io.ReadWriteCloser, error) {
	return nil, ErrUnsupported
}
