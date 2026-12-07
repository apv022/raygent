//go:build linux

package tools

import (
	"runtime"
	"syscall"
)

// asUser runs f with this thread's filesystem uid and gid set to uid and gid, so the kernel
// checks f's file operations (and owns the files it creates) as that user. The core may run
// as root beside a shell running as another user; every path the shell can change is touched
// this way, so swapping a folder for a symlink cannot turn a core write into a root write.
func asUser(uid, gid int, f func() error) error {
	if uid <= 0 {
		return f()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	oldGID, _, _ := syscall.RawSyscall(syscall.SYS_SETFSGID, uintptr(gid), 0, 0)
	oldUID, _, _ := syscall.RawSyscall(syscall.SYS_SETFSUID, uintptr(uid), 0, 0)
	defer func() {
		syscall.RawSyscall(syscall.SYS_SETFSUID, oldUID, 0, 0)
		syscall.RawSyscall(syscall.SYS_SETFSGID, oldGID, 0, 0)
	}()
	// setfsuid reports the previous value and never fails loudly: check it took.
	if cur, _, _ := syscall.RawSyscall(syscall.SYS_SETFSUID, ^uintptr(0), 0, 0); int(cur) != uid {
		return syscall.EPERM
	}
	return f()
}
