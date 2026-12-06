package sandbox

import (
	"encoding/binary"
	"syscall"
	"testing"
)

// runBPF interprets the subset of classic BPF that buildFilter emits, over a
// seccomp_data built from nr, arch and args. It fails the test on anything
// else, so a filter change that uses a new instruction must extend it.
func runBPF(t *testing.T, prog []syscall.SockFilter, arch, nr uint32, args ...uint64) uint32 {
	t.Helper()
	data := make([]byte, 64)
	binary.LittleEndian.PutUint32(data[0:], nr)
	binary.LittleEndian.PutUint32(data[4:], arch)
	for i, a := range args {
		binary.LittleEndian.PutUint64(data[16+8*i:], a)
	}
	var A uint32
	for pc := 0; pc < len(prog); pc++ {
		in := prog[pc]
		switch in.Code {
		case bpfLD | bpfW | bpfABS:
			if int(in.K)+4 > len(data) {
				t.Fatalf("pc %d: load out of range", pc)
			}
			A = binary.LittleEndian.Uint32(data[in.K:])
		case bpfALU | bpfAND | bpfK:
			A &= in.K
		case bpfJMP | bpfJEQ | bpfK, bpfJMP | bpfJGE | bpfK, bpfJMP | bpfJSET | bpfK:
			var cond bool
			switch in.Code &^ (bpfJMP | bpfK) {
			case bpfJEQ:
				cond = A == in.K
			case bpfJGE:
				cond = A >= in.K
			case bpfJSET:
				cond = A&in.K != 0
			}
			if cond {
				pc += int(in.Jt)
			} else {
				pc += int(in.Jf)
			}
		case bpfRET | bpfK:
			return in.K
		default:
			t.Fatalf("pc %d: unexpected instruction %#x", pc, in.Code)
		}
	}
	t.Fatal("program fell off the end")
	return 0
}

func TestSeccompFilter(t *testing.T) {
	eperm := uint32(retErrno | uint32(syscall.EPERM))
	enosys := uint32(retErrno | uint32(syscall.ENOSYS))
	for _, a := range []seccompArch{archAMD64, archARM64} {
		t.Run(a.name, func(t *testing.T) {
			prog, err := buildFilter(a)
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range deniedSyscalls {
				if got := runBPF(t, prog, a.audit, a.nr[name]); got != eperm {
					t.Errorf("%s: got %#x, want EPERM", name, got)
				}
			}
			// Ordinary calls pass: read/write/openat/execve numbers on each arch.
			ordinary := map[string][]uint32{"amd64": {0, 1, 257, 59, 60}, "arm64": {63, 64, 56, 221, 93}}
			for _, nr := range ordinary[a.name] {
				if got := runBPF(t, prog, a.audit, nr); got != retAllow {
					t.Errorf("nr %d: got %#x, want allow", nr, got)
				}
			}
			// Wrong architecture is killed, not allowed.
			other := archARM64.audit
			if a.name == "arm64" {
				other = archAMD64.audit
			}
			if got := runBPF(t, prog, other, 0); got != retKillProcess {
				t.Errorf("foreign arch: got %#x", got)
			}
			// socket: AF_INET stream and UDP allowed; AF_PACKET and SOCK_RAW refused,
			// including SOCK_RAW with SOCK_CLOEXEC|SOCK_NONBLOCK flags set.
			const afInet, afUnix, sockStream, sockDgram = 2, 1, 1, 2
			sockCases := []struct {
				dom, typ uint64
				want     uint32
			}{
				{afInet, sockStream, retAllow},
				{afInet, sockDgram, retAllow},
				{afUnix, sockStream | 0x80000, retAllow},
				{afPacket, sockDgram, eperm},
				{afInet, sockRaw, eperm},
				{afInet, sockRaw | 0x80000 | 0x800, eperm},
				{10, sockRaw, eperm}, // AF_INET6
			}
			for _, c := range sockCases {
				if got := runBPF(t, prog, a.audit, a.socket, c.dom, c.typ, 0); got != c.want {
					t.Errorf("socket(%d, %#x): got %#x, want %#x", c.dom, c.typ, got, c.want)
				}
			}
			// clone: a plain fork/thread is fine, any namespace flag is refused.
			const sigchld, threadFlags = 17, 0x003d0f00
			if got := runBPF(t, prog, a.audit, a.clone, sigchld); got != retAllow {
				t.Errorf("fork-like clone: %#x", got)
			}
			if got := runBPF(t, prog, a.audit, a.clone, threadFlags); got != retAllow {
				t.Errorf("thread clone: %#x", got)
			}
			for _, f := range []uint64{0x10000000, 0x40000000, 0x20000000, 0x00020000, 0x00000080} {
				if got := runBPF(t, prog, a.audit, a.clone, sigchld|f); got != eperm {
					t.Errorf("clone with %#x: got %#x", f, got)
				}
			}
			if got := runBPF(t, prog, a.audit, a.clone3); got != enosys {
				t.Errorf("clone3: got %#x, want ENOSYS", got)
			}
			if a.x32Bit != 0 {
				if got := runBPF(t, prog, a.audit, a.x32Bit|1); got != eperm {
					t.Errorf("x32 write: got %#x", got)
				}
			}
		})
	}
}

func TestSeccompAllowOverride(t *testing.T) {
	prog, err := buildFilter(archAMD64, "chroot")
	if err != nil {
		t.Fatal(err)
	}
	if got := runBPF(t, prog, archAMD64.audit, archAMD64.nr["chroot"]); got != retAllow {
		t.Fatalf("chroot with override: %#x", got)
	}
	if got := runBPF(t, prog, archAMD64.audit, archAMD64.nr["mount"]); got == retAllow {
		t.Fatal("mount allowed by an unrelated override")
	}
}

func TestSeccompTablesComplete(t *testing.T) {
	for _, a := range []seccompArch{archAMD64, archARM64} {
		seen := map[uint32]string{}
		for _, name := range deniedSyscalls {
			nr, ok := a.nr[name]
			if !ok {
				t.Errorf("%s: %s missing", a.name, name)
			}
			if prev, dup := seen[nr]; dup {
				t.Errorf("%s: %s and %s share number %d", a.name, prev, name, nr)
			}
			seen[nr] = name
		}
		if len(a.nr) != len(deniedSyscalls) {
			t.Errorf("%s: table has %d entries, deny list %d", a.name, len(a.nr), len(deniedSyscalls))
		}
	}
}
