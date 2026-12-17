package runner

import (
	"fmt"
	"os"
	"syscall"
)

func fileIdentity(fi os.FileInfo) (string, error) {
	st := fi.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d:%d", st.Dev, st.Ino), nil
}
