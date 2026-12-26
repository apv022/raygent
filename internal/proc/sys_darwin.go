package proc

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// macOS has no subreaper, no /proc and no Landlock: a command's processes are found by their
// session and parents, and read-only commands are refused with ErrNoReadOnly.

func adopt() {}

func selfPath(p string) string { return p }

func landlockABI() int { return 0 }

func readOnlyExec([]string) error { return ErrNoReadOnly }

type procStat struct {
	pid, ppid, sid int
	zombie         bool
}

func allProcs() []procStat {
	b, err := exec.Command("/bin/ps", "-axo", "pid=,ppid=,pgid=,stat=").Output()
	if err != nil {
		return nil
	}
	var out []procStat
	for l := range strings.Lines(string(b)) {
		f := strings.Fields(l)
		if len(f) < 4 {
			continue
		}
		pid, _ := strconv.Atoi(f[0])
		ppid, _ := strconv.Atoi(f[1])
		sid, _ := strconv.Atoi(f[2])
		if s, err := unix.Getsid(pid); err == nil && s > 0 {
			sid = s
		}
		out = append(out, procStat{pid, ppid, sid, strings.HasPrefix(f[3], "Z")})
	}
	return out
}

func marked(int, []byte) bool { return false }

func openPTY(cols, rows int) (master, slave *os.File, err error) {
	fd, err := unix.Open("/dev/ptmx", unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, nil, err
	}
	master = os.NewFile(uintptr(fd), "ptmx")
	fail := func(err error) (*os.File, *os.File, error) { master.Close(); return nil, nil, err }
	for _, req := range []uint{unix.TIOCPTYGRANT, unix.TIOCPTYUNLK} {
		if err := unix.IoctlSetInt(fd, req, 0); err != nil {
			return fail(err)
		}
	}
	var name [128]byte
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), unix.TIOCPTYGNAME, uintptr(unsafe.Pointer(&name))); e != 0 {
		return fail(e)
	}
	sfd, err := unix.Open(unix.ByteSliceToString(name[:]), unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOCTTY, 0)
	if err != nil {
		return fail(err)
	}
	slave = os.NewFile(uintptr(sfd), "pts")
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 40
	}
	if err := setSize(slave, cols, rows); err != nil {
		slave.Close()
		return fail(err)
	}
	return master, slave, nil
}
