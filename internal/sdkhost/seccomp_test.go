//go:build linux

package sdkhost

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"testing"
	"unsafe"

	"golang.org/x/net/bpf"
	"golang.org/x/sys/unix"
)

// seccompProbeArg runs the test program as a process confined by the
// seccomp filter alone (no Landlock), so the filter is tested on its own,
// whatever the kernel's Landlock offers.
const seccompProbeArg = "__seccomp-probe"

// seccompProbeMain confines itself with the filter and tries what it must
// refuse; it prints the error of each probe ("" when it worked).
func seccompProbeMain(args []string) int {
	if len(args) != 3 {
		return 2
	}
	tcpAddr, udpAddr := args[0], args[1]
	parent, _ := strconv.Atoi(args[2])
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return 2
	}
	if err := seccompConfine(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	errText := func(err error) string {
		if err == nil {
			return ""
		}
		return err.Error()
	}
	out := map[string]string{}
	c, err := net.Dial("tcp", tcpAddr)
	if err == nil {
		_ = c.Close()
	}
	out["tcp"] = errText(err)
	if c, err = net.Dial("udp", udpAddr); err == nil {
		_, err = c.Write([]byte("leak"))
		_ = c.Close()
	}
	out["udp"] = errText(err)
	_, err = unix.Socket(unix.AF_INET6, unix.SOCK_RAW, 0)
	out["raw"] = errText(err)
	_, err = unix.Socket(unix.AF_NETLINK, unix.SOCK_RAW, 0)
	out["netlink"] = errText(err)
	out["kill"] = errText(unix.Kill(parent, unix.SIGCONT))
	out["group"] = errText(unix.Kill(0, unix.SIGCONT))
	out["tgkill"] = errText(unix.Tgkill(parent, parent, unix.SIGCONT))
	if _, _, e := unix.Syscall(unix.SYS_TKILL, uintptr(parent), uintptr(unix.SIGCONT), 0); e != 0 {
		out["tkill_raw"] = e.Error()
	} else {
		out["tkill_raw"] = ""
	}
	out["ptrace"] = errText(unix.PtraceAttach(parent))
	var params [120]byte
	if _, _, e := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, uintptr(unsafe.Pointer(&params)), 0); e != 0 { // #nosec G103 -- a probe
		out["uring"] = e.Error()
	} else {
		out["uring"] = ""
	}
	// what must keep working: Unix sockets, signals to itself
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err == nil {
		_ = unix.Close(fds[0])
		_ = unix.Close(fds[1])
	}
	out["unix"] = errText(err)
	out["self"] = errText(unix.Kill(os.Getpid(), unix.SIGCONT))
	_ = json.NewEncoder(os.Stdout).Encode(out)
	return 0
}

// TestSeccomp: the filter alone refuses network sockets, signals and
// ptrace to other processes and io_uring, on every kernel; Unix sockets
// and signals to the process itself still work.
func TestSeccomp(t *testing.T) {
	if seccompArch == 0 {
		t.Skip("no filter for this architecture")
	}
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer lis.Close()
	udp, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(self, seccompProbeArg, lis.Addr().String(), udp.LocalAddr().String(), strconv.Itoa(os.Getpid())) // #nosec G204 -- the test program itself
	raw, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			t.Fatalf("probe: %v: %s", err, ee.Stderr)
		}
		t.Fatalf("probe: %v", err)
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("probe: %s", raw)
	}
	for _, op := range []string{"tcp", "udp", "raw", "netlink", "kill", "group", "tgkill", "tkill_raw", "ptrace", "uring"} {
		if out[op] == "" {
			t.Errorf("%s worked under the filter", op)
		}
	}
	for _, op := range []string{"unix", "self"} {
		if out[op] != "" {
			t.Errorf("%s must work: %s", op, out[op])
		}
	}
}

// TestSeccompProgram: the filter assembles, names a valid process and is
// refused for a bad one.
func TestSeccompProgram(t *testing.T) {
	if seccompArch == 0 {
		t.Skip("no filter for this architecture")
	}
	prog, err := seccompProgram(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bpf.Assemble(prog); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{0, -1, 1 << 31} {
		if _, err := seccompProgram(pid); err == nil {
			t.Errorf("pid %d accepted", pid)
		}
	}
}

// runFilter runs the filter in the BPF machine of the test for one system
// call (number and first argument) of the native architecture.
func runFilter(t *testing.T, prog []bpf.Instruction, nr uint32, arg0 uint64) uint32 {
	t.Helper()
	vm, err := bpf.NewVM(prog)
	if err != nil {
		t.Fatal(err)
	}
	// struct seccomp_data: nr, arch, instruction pointer, six arguments.
	// The kernel loads words in the processor's order, this machine in
	// network order: the words are written so that both read the same.
	data := make([]byte, 64)
	binary.BigEndian.PutUint32(data[offNr:], nr)
	binary.BigEndian.PutUint32(data[offArch:], seccompArch)
	binary.BigEndian.PutUint32(data[argLow(0):], uint32(arg0)) // #nosec G115 -- the filter reads the lower 32 bits
	out, err := vm.Run(data)
	if err != nil {
		t.Fatal(err)
	}
	return uint32(out) // #nosec G115 -- the machine returns the 32-bit value of the program
}

// TestSeccompKernelInterfaces (security review N7): namespaces, mounting,
// BPF, perf events, the keyring, userfaultfd and the other kernel
// interfaces are refused; clone only without a namespace flag; clone3
// answers ENOSYS so C libraries fall back to clone.
func TestSeccompKernelInterfaces(t *testing.T) {
	if seccompArch == 0 {
		t.Skip("no filter for this architecture")
	}
	prog, err := seccompProgram(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	eperm := seccompRetErrno | uint32(unix.EPERM)
	for name, nr := range map[string]uint32{
		"unshare": unix.SYS_UNSHARE, "setns": unix.SYS_SETNS, "mount": unix.SYS_MOUNT, "fsopen": unix.SYS_FSOPEN,
		"open_tree": unix.SYS_OPEN_TREE, "pivot_root": unix.SYS_PIVOT_ROOT, "bpf": unix.SYS_BPF,
		"perf_event_open": unix.SYS_PERF_EVENT_OPEN, "keyctl": unix.SYS_KEYCTL, "add_key": unix.SYS_ADD_KEY,
		"userfaultfd": unix.SYS_USERFAULTFD, "init_module": unix.SYS_INIT_MODULE, "kexec_load": unix.SYS_KEXEC_LOAD,
		"open_by_handle_at": unix.SYS_OPEN_BY_HANDLE_AT, "syslog": unix.SYS_SYSLOG,
	} {
		if got := runFilter(t, prog, nr, 0); got != eperm {
			t.Errorf("%s: %#x, want EPERM", name, got)
		}
	}
	if got := runFilter(t, prog, unix.SYS_CLONE3, 0); got != seccompRetErrno|uint32(unix.ENOSYS) {
		t.Errorf("clone3: %#x, want ENOSYS", got)
	}
	thread := uint64(unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_THREAD | unix.CLONE_SYSVSEM)
	if got := runFilter(t, prog, unix.SYS_CLONE, thread); got != seccompRetAllow {
		t.Errorf("clone of a thread: %#x", got)
	}
	if got := runFilter(t, prog, unix.SYS_CLONE, uint64(unix.SIGCHLD)); got != seccompRetAllow {
		t.Errorf("fork: %#x", got)
	}
	for _, flag := range []uint64{unix.CLONE_NEWUSER, unix.CLONE_NEWNS, unix.CLONE_NEWNET, unix.CLONE_NEWPID} {
		if got := runFilter(t, prog, unix.SYS_CLONE, uint64(unix.SIGCHLD)|flag); got != eperm {
			t.Errorf("clone with namespace flag %#x: %#x", flag, got)
		}
	}
	if got := runFilter(t, prog, unix.SYS_GETPID, 0); got != seccompRetAllow {
		t.Errorf("getpid: %#x", got)
	}
}
