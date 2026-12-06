//go:build unix

package tools

import "syscall"

// oNoFollow makes opening the final path component fail if it is a symlink, so a
// symlink planted after ResolvePath cannot redirect a write.
const oNoFollow = syscall.O_NOFOLLOW
