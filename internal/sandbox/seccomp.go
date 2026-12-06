package sandbox

import (
	"fmt"
	"syscall"
)

// This file assembles the seccomp BPF program. It is plain data and builds on
// every OS so its tests run everywhere; only installing it is Linux-specific.

// BPF instruction classes and fields (linux/filter.h).
const (
	bpfLD   = 0x00
	bpfALU  = 0x04
	bpfJMP  = 0x05
	bpfRET  = 0x06
	bpfW    = 0x00
	bpfABS  = 0x20
	bpfAND  = 0x50
	bpfJEQ  = 0x10
	bpfJGE  = 0x30
	bpfJSET = 0x40
	bpfK    = 0x00
)

// seccomp return actions (linux/seccomp.h).
const (
	retKillProcess = 0x80000000
	retErrno       = 0x00050000
	retAllow       = 0x7fff0000
)

// Offsets into struct seccomp_data: int nr; u32 arch; u64 ip; u64 args[6].
// Arguments are read as their low 32 bits, which on little-endian machines sit
// at the start of each 64-bit slot. Both supported arches are little-endian.
const (
	offNr   = 0
	offArch = 4
	offArg0 = 16
	offArg1 = 24
)

// Socket and clone constants used in argument checks.
const (
	afPacket     = 17
	sockRaw      = 3
	sockTypeMask = 0xf
	// Every CLONE_NEW* flag: clone with any of them is as good as unshare.
	cloneNSFlags = 0x00000080 | // CLONE_NEWTIME
		0x00020000 | // CLONE_NEWNS
		0x02000000 | // CLONE_NEWCGROUP
		0x04000000 | // CLONE_NEWUTS
		0x08000000 | // CLONE_NEWIPC
		0x10000000 | // CLONE_NEWUSER
		0x20000000 | // CLONE_NEWPID
		0x40000000 // CLONE_NEWNET
)

// seccompArch describes one architecture's syscall table, only for the calls
// the filter names. Numbers are written out because the frozen syscall package
// lacks the newer ones (bpf, userfaultfd, clone3, the mount API).
type seccompArch struct {
	name   string
	audit  uint32 // AUDIT_ARCH_* value in seccomp_data.arch
	x32Bit uint32 // non-zero on amd64: syscalls with this bit set use the x32 ABI
	nr     map[string]uint32
	socket uint32
	clone  uint32
	clone3 uint32
}

// deniedSyscalls is the fixed deny list; each returns EPERM. The task's list,
// plus calls that give the same power by another door: kexec_file_load,
// process_vm_readv/writev (ptrace's memory access), and the new mount API
// (open_tree, move_mount, fsopen, fsconfig, fsmount, fspick, mount_setattr).
// io_uring is denied as kernel attack surface the shell does not need.
var deniedSyscalls = []string{
	"ptrace", "process_vm_readv", "process_vm_writev",
	"mount", "umount2", "pivot_root", "chroot",
	"open_tree", "move_mount", "fsopen", "fsconfig", "fsmount", "fspick", "mount_setattr",
	"bpf", "perf_event_open", "userfaultfd",
	"keyctl", "add_key", "request_key",
	"unshare", "setns",
	"reboot", "kexec_load", "kexec_file_load",
	"init_module", "finit_module", "delete_module",
	"open_by_handle_at",
	"io_uring_setup", "io_uring_enter", "io_uring_register",
}

var archAMD64 = seccompArch{
	name: "amd64", audit: 0xc000003e, x32Bit: 0x40000000,
	socket: 41, clone: 56, clone3: 435,
	nr: map[string]uint32{
		"ptrace": 101, "process_vm_readv": 310, "process_vm_writev": 311,
		"mount": 165, "umount2": 166, "pivot_root": 155, "chroot": 161,
		"open_tree": 428, "move_mount": 429, "fsopen": 430, "fsconfig": 431, "fsmount": 432, "fspick": 433, "mount_setattr": 442,
		"bpf": 321, "perf_event_open": 298, "userfaultfd": 323,
		"keyctl": 250, "add_key": 248, "request_key": 249,
		"unshare": 272, "setns": 308,
		"reboot": 169, "kexec_load": 246, "kexec_file_load": 320,
		"init_module": 175, "finit_module": 313, "delete_module": 176,
		"open_by_handle_at": 304,
		"io_uring_setup":    425, "io_uring_enter": 426, "io_uring_register": 427,
	},
}

var archARM64 = seccompArch{
	name: "arm64", audit: 0xc00000b7,
	socket: 198, clone: 220, clone3: 435,
	nr: map[string]uint32{
		"ptrace": 117, "process_vm_readv": 270, "process_vm_writev": 271,
		"mount": 40, "umount2": 39, "pivot_root": 41, "chroot": 51,
		"open_tree": 428, "move_mount": 429, "fsopen": 430, "fsconfig": 431, "fsmount": 432, "fspick": 433, "mount_setattr": 442,
		"bpf": 280, "perf_event_open": 241, "userfaultfd": 282,
		"keyctl": 219, "add_key": 217, "request_key": 218,
		"unshare": 97, "setns": 268,
		"reboot": 142, "kexec_load": 104, "kexec_file_load": 294,
		"init_module": 105, "finit_module": 273, "delete_module": 106,
		"open_by_handle_at": 265,
		"io_uring_setup":    425, "io_uring_enter": 426, "io_uring_register": 427,
	},
}

func seccompArchFor(goarch string) (seccompArch, error) {
	switch goarch {
	case "amd64":
		return archAMD64, nil
	case "arm64":
		return archARM64, nil
	}
	return seccompArch{}, fmt.Errorf("no seccomp syscall table for %s", goarch)
}

func stmt(code uint16, k uint32) syscall.SockFilter {
	return syscall.SockFilter{Code: code, K: k}
}

func jump(code uint16, k uint32, jt, jf uint8) syscall.SockFilter {
	return syscall.SockFilter{Code: code, Jt: jt, Jf: jf, K: k}
}

// buildFilter assembles the program for arch. allow names calls from the deny
// list to let through anyway (setup mode lets apk's scripts chroot).
//
// Layout: wrong arch -> kill (a foreign-ABI syscall number would mean something
// else); x32 -> EPERM; each denied number -> EPERM; clone3 -> ENOSYS so libc
// falls back to clone, whose flags we can inspect (clone3 passes them in memory
// that BPF cannot read); socket(AF_PACKET) or socket(SOCK_RAW) -> EPERM;
// clone with a CLONE_NEW* flag -> EPERM; everything else allowed.
// Every check is "jeq k, 0, 1; ret", so no jump offset ever exceeds 1 except
// the two fixed-size argument blocks.
func buildFilter(a seccompArch, allow ...string) ([]syscall.SockFilter, error) {
	skip := map[string]bool{}
	for _, s := range allow {
		skip[s] = true
	}
	eperm := uint32(retErrno | uint32(syscall.EPERM))
	p := []syscall.SockFilter{
		stmt(bpfLD|bpfW|bpfABS, offArch),
		jump(bpfJMP|bpfJEQ|bpfK, a.audit, 1, 0),
		stmt(bpfRET|bpfK, retKillProcess),
		stmt(bpfLD|bpfW|bpfABS, offNr),
	}
	if a.x32Bit != 0 {
		p = append(p, jump(bpfJMP|bpfJGE|bpfK, a.x32Bit, 0, 1), stmt(bpfRET|bpfK, eperm))
	}
	for _, name := range deniedSyscalls {
		if skip[name] {
			continue
		}
		nr, ok := a.nr[name]
		if !ok {
			return nil, fmt.Errorf("seccomp: no number for %s on %s", name, a.name)
		}
		p = append(p, jump(bpfJMP|bpfJEQ|bpfK, nr, 0, 1), stmt(bpfRET|bpfK, eperm))
	}
	p = append(p,
		jump(bpfJMP|bpfJEQ|bpfK, a.clone3, 0, 1),
		stmt(bpfRET|bpfK, retErrno|uint32(syscall.ENOSYS)),
	)
	// socket(domain, type, protocol)
	p = append(p,
		jump(bpfJMP|bpfJEQ|bpfK, a.socket, 0, 8),
		stmt(bpfLD|bpfW|bpfABS, offArg0),
		jump(bpfJMP|bpfJEQ|bpfK, afPacket, 0, 1),
		stmt(bpfRET|bpfK, eperm),
		stmt(bpfLD|bpfW|bpfABS, offArg1),
		stmt(bpfALU|bpfAND|bpfK, sockTypeMask),
		jump(bpfJMP|bpfJEQ|bpfK, sockRaw, 0, 1),
		stmt(bpfRET|bpfK, eperm),
		stmt(bpfRET|bpfK, retAllow), // A now holds the socket type: never fall through
	)
	// clone(flags, ...): flags is the first argument on both amd64 and arm64.
	p = append(p,
		jump(bpfJMP|bpfJEQ|bpfK, a.clone, 0, 3),
		stmt(bpfLD|bpfW|bpfABS, offArg0),
		jump(bpfJMP|bpfJSET|bpfK, cloneNSFlags, 0, 1),
		stmt(bpfRET|bpfK, eperm),
		stmt(bpfRET|bpfK, retAllow),
	)
	if len(p) > 4096 {
		return nil, fmt.Errorf("seccomp program too long: %d", len(p))
	}
	return p, nil
}
