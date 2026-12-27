//go:build unix

package sandbox

import (
	"os/exec"
	"syscall"
)

// ownSession keeps an interactive shell away from Raygent's own terminal.
func ownSession(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
