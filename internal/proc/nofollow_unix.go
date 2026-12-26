//go:build unix

package proc

import "syscall"

const oNoFollow = syscall.O_NOFOLLOW
