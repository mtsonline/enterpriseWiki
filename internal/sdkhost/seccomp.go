//go:build linux

package sdkhost

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// The seccomp filter is the second lock of the sandbox, next to Landlock.
// It works on every kernel since Linux 3.5, so what Landlock locks only
// on newer kernels (TCP from 6.7, signals from 6.12) or not yet in this
// host (UDP) is locked on every kernel. The plugin may:
//
//   - open sockets only of the family AF_UNIX: no TCP, no UDP, no raw
//     sockets, no netlink; the way out is the host's proxy on a Unix
//     socket. A refused socket gets EAFNOSUPPORT, as if the family did
//     not exist;
//   - send signals only to its own process (kill, tgkill and
//     rt_(tg)sigqueueinfo with its own process id; Go's runtime signals
//     its own threads with tgkill); tkill and pidfd_send_signal, which
//     cannot be bound to the own process, are refused;
//   - not use ptrace, process_vm_readv/writev or pidfd_getfd;
//   - not use io_uring, whose operations (such as opening a socket) the
//     filter could not see.
//
// Refused calls return EPERM (EAFNOSUPPORT for sockets). A call of
// another architecture's ABI (x32 on amd64) ends the process.
//
// The process id is the launcher's: exec keeps it, so the filter, set
// before the plugin's program replaces the launcher, names the plugin.
// Child processes of the plugin inherit the filter with the plugin's id:
// they can signal the plugin, never anything outside the sandbox.

// seccomp return values and offsets in struct seccomp_data (linux/seccomp.h).
const (
	seccompRetKillProcess = 0x80000000
	seccompRetErrno       = 0x00050000
	seccompRetAllow       = 0x7fff0000
	seccompSetModeFilter  = 1
	seccompFlagTSync      = 1
	offNr                 = 0
	offArch               = 4
	offArgs               = 16
)

// argLow is the offset of the lower 32 bits of argument i (little endian;
// the kernel reads an int argument from these bits only).
func argLow(i int) uint32 { return uint32(offArgs + 8*i) } // #nosec G115 -- i is 0..5

// seccompRules are the system calls the filter refuses or checks.
type seccompRules struct {
	// deny are refused outright with EPERM.
	deny []uint32
	// ownPid are allowed only with the plugin's process id as their
	// first argument.
	ownPid []uint32
	// unixOnly are allowed only with AF_UNIX as their first argument.
	unixOnly []uint32
}

func defaultRules() seccompRules {
	r := seccompRules{
		deny: []uint32{unix.SYS_TKILL, unix.SYS_PIDFD_SEND_SIGNAL, unix.SYS_PIDFD_GETFD, unix.SYS_PTRACE,
			unix.SYS_PROCESS_VM_READV, unix.SYS_PROCESS_VM_WRITEV,
			unix.SYS_IO_URING_SETUP, unix.SYS_IO_URING_ENTER, unix.SYS_IO_URING_REGISTER},
		ownPid:   []uint32{unix.SYS_KILL, unix.SYS_TGKILL, unix.SYS_RT_SIGQUEUEINFO, unix.SYS_RT_TGSIGQUEUEINFO},
		unixOnly: []uint32{unix.SYS_SOCKET, unix.SYS_SOCKETPAIR},
	}
	return r
}

// seccompProgram builds the filter for process pid.
func seccompProgram(pid int) ([]bpf.Instruction, error) {
	if seccompArch == 0 {
		return nil, errors.New("no seccomp filter for this processor architecture")
	}
	r := defaultRules()
	eperm := bpf.RetConstant{Val: seccompRetErrno | uint32(unix.EPERM)}
	prog := []bpf.Instruction{
		// the architecture: anything else ends the process
		bpf.LoadAbsolute{Off: offArch, Size: 4},
		bpf.JumpIf{Cond: bpf.JumpEqual, Val: seccompArch, SkipTrue: 1},
		bpf.RetConstant{Val: seccompRetKillProcess},
		bpf.LoadAbsolute{Off: offNr, Size: 4},
	}
	if seccompForeignABI != 0 {
		// x32 system calls (bit 30) on amd64 would bypass the numbers below
		prog = append(prog,
			bpf.JumpIf{Cond: bpf.JumpBitsNotSet, Val: seccompForeignABI, SkipTrue: 1},
			bpf.RetConstant{Val: seccompRetKillProcess})
	}
	for _, nr := range r.deny {
		prog = append(prog, bpf.JumpIf{Cond: bpf.JumpEqual, Val: nr, SkipFalse: 1}, eperm)
	}
	block := func(nr, want, refuse uint32) []bpf.Instruction {
		return []bpf.Instruction{
			bpf.LoadAbsolute{Off: offNr, Size: 4},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: nr, SkipFalse: 4},
			bpf.LoadAbsolute{Off: argLow(0), Size: 4},
			bpf.JumpIf{Cond: bpf.JumpEqual, Val: want, SkipFalse: 1},
			bpf.RetConstant{Val: seccompRetAllow},
			bpf.RetConstant{Val: refuse},
		}
	}
	if pid <= 0 || pid > 1<<30 {
		return nil, fmt.Errorf("process id %d", pid)
	}
	for _, nr := range r.ownPid {
		prog = append(prog, block(nr, uint32(pid), seccompRetErrno|uint32(unix.EPERM))...) // #nosec G115 -- checked above
	}
	for _, nr := range r.unixOnly {
		prog = append(prog, block(nr, unix.AF_UNIX, seccompRetErrno|uint32(unix.EAFNOSUPPORT))...)
	}
	return append(prog, bpf.RetConstant{Val: seccompRetAllow}), nil
}

// seccompConfine sets the filter for the calling process (all its
// threads); "no new privileges" must already be set.
func seccompConfine() error {
	prog, err := seccompProgram(unix.Getpid())
	if err != nil {
		return err
	}
	raw, err := bpf.Assemble(prog)
	if err != nil {
		return fmt.Errorf("seccomp: %w", err)
	}
	filter := make([]unix.SockFilter, len(raw))
	for i, in := range raw {
		filter[i] = unix.SockFilter{Code: in.Op, Jt: in.Jt, Jf: in.Jf, K: in.K}
	}
	fprog := unix.SockFprog{Len: uint16(len(filter)), Filter: &filter[0]} // #nosec G115 -- a short program
	// #nosec G103 -- the seccomp system call takes a pointer to the program
	if _, _, errno := unix.Syscall(unix.SYS_SECCOMP, seccompSetModeFilter, seccompFlagTSync, uintptr(unsafe.Pointer(&fprog))); errno != 0 {
		return fmt.Errorf("seccomp: %w", errno)
	}
	return nil
}
