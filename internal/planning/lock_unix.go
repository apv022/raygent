//go:build linux || darwin

package planning

import (
	"os"
	"syscall"
)

// One process owns the runner queue. A crash releases the lock.
func lockDir(dir string) (*os.File, error) {
	info, e := os.Lstat(dir)
	if e != nil || !info.IsDir() {
		return nil, ErrUnavailable
	}
	f, e := os.Open(dir)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
