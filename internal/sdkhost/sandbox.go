//go:build linux

package sdkhost

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The sandbox of a plugin is Linux Landlock: the kernel limits what the
// plugin's process (and everything it starts) may do, whatever user it
// runs as. A Go program cannot run code between fork and exec, so the
// host starts its own launcher (the wiki's program with SandboxArg),
// which restricts itself and then replaces itself with the plugin.
//
// What the plugin may do, depending on what the kernel offers (ABI):
//   - files: everything in its own directory; read and execute in the
//     system's program directories; read a few files in /etc it needs
//     (certificates, time zone, the loader's cache); /dev/null and the
//     random devices. Nothing else: not the wiki's configuration, not
//     /proc of other processes, not other plugins' directories (ABI 1).
//   - network: no TCP at all, neither listening nor connecting (ABI 4);
//     outgoing connections come later through the host's proxy.
//   - no signals to processes outside the sandbox (the wiki) and no
//     abstract Unix sockets outside it (ABI 6);
//   - Unix sockets with a path only in its own directory (ABI 9).
//
// A seccomp filter adds what Landlock locks only on newer kernels or not
// at all here, on every kernel: sockets only of the family AF_UNIX (no
// TCP, no UDP), signals only to the plugin itself, no ptrace, no io_uring
// (see seccomp.go).
//
// Landlock also keeps the plugin from debugging (ptrace) processes outside
// its sandbox, from ABI 1.

// Landlock rights by ABI version.
const (
	fsABI1 = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_READ_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_DIR | unix.LANDLOCK_ACCESS_FS_REMOVE_FILE |
		unix.LANDLOCK_ACCESS_FS_MAKE_CHAR | unix.LANDLOCK_ACCESS_FS_MAKE_DIR | unix.LANDLOCK_ACCESS_FS_MAKE_REG |
		unix.LANDLOCK_ACCESS_FS_MAKE_SOCK | unix.LANDLOCK_ACCESS_FS_MAKE_FIFO | unix.LANDLOCK_ACCESS_FS_MAKE_BLOCK |
		unix.LANDLOCK_ACCESS_FS_MAKE_SYM
	fsRead     = unix.LANDLOCK_ACCESS_FS_READ_FILE | unix.LANDLOCK_ACCESS_FS_READ_DIR
	fsReadExec = fsRead | unix.LANDLOCK_ACCESS_FS_EXECUTE
	// rights that apply to files (a rule on a file may only name these)
	fsFileRights = unix.LANDLOCK_ACCESS_FS_EXECUTE | unix.LANDLOCK_ACCESS_FS_WRITE_FILE | unix.LANDLOCK_ACCESS_FS_READ_FILE |
		unix.LANDLOCK_ACCESS_FS_TRUNCATE | unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
)

// fsRights returns the file rights the kernel of ABI abi knows.
func fsRights(abi int) uint64 {
	r := uint64(fsABI1)
	if abi >= 2 {
		r |= unix.LANDLOCK_ACCESS_FS_REFER
	}
	if abi >= 3 {
		r |= unix.LANDLOCK_ACCESS_FS_TRUNCATE
	}
	if abi >= 5 {
		r |= unix.LANDLOCK_ACCESS_FS_IOCTL_DEV
	}
	if abi >= 9 {
		// connecting to Unix sockets with a path: only in its own
		// directory (the host's sockets are there), not to the database's
		// or Docker's socket elsewhere
		r |= unix.LANDLOCK_ACCESS_FS_RESOLVE_UNIX
	}
	return r
}

// LandlockABI returns the Landlock version of the running kernel; 0 means
// none (too old, or Landlock is not enabled).
func LandlockABI() int {
	v, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(v)
}

// systemReadExec are the program directories a plugin may read and run.
var systemReadExec = []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/lib32", "/libx32"}

// systemRead are the files and directories in /etc a plugin may read.
var systemRead = []string{"/etc/ssl", "/etc/pki", "/etc/ca-certificates", "/etc/localtime",
	"/etc/ld.so.cache", "/etc/ld.so.conf", "/etc/ld.so.conf.d"}

// systemDevices may be read and written.
var systemDevices = []string{"/dev/null", "/dev/zero", "/dev/random", "/dev/urandom"}

// resourceLimit is one limit of the plugin's process.
type resourceLimit struct {
	resource int
	limit    unix.Rlimit
}

// resourceLimits are the limits of a plugin: open files, the data segment
// (its heap and writable mappings, so the memory it can take), the size
// of one file it writes (a full disk), the processes and threads of its
// Linux user (no fork bomb; security review N7), never a core dump (it
// would hold the plugin's memory, with its secrets, in a file) and no
// higher priority than it starts with (RLIMIT_NICE 0). Soft and hard
// limit are the same: the plugin cannot raise them. 0 leaves a limit as
// it is (except core dumps and the priority).
//
// The kernel counts processes per Linux user: without the runner that is
// the wiki's user, so the wiki's own threads count too (the wiki itself
// is not limited by it, only a plugin that wants another one).
func resourceLimits(lim Limits) []resourceLimit {
	out := []resourceLimit{{unix.RLIMIT_CORE, unix.Rlimit{}}, {unix.RLIMIT_NICE, unix.Rlimit{}}}
	for _, l := range []struct {
		resource int
		n        uint64
	}{{unix.RLIMIT_NOFILE, lim.OpenFiles}, {unix.RLIMIT_DATA, lim.MemoryBytes}, {unix.RLIMIT_FSIZE, lim.FileBytes},
		{unix.RLIMIT_NPROC, lim.Processes}} {
		if l.n > 0 {
			out = append(out, resourceLimit{l.resource, unix.Rlimit{Cur: l.n, Max: l.n}})
		}
	}
	return out
}

// pluginNice is the scheduling priority of a plugin (nice value): below
// the wiki's, so a plugin that spins cannot take the CPU from the wiki
// (security review N7). The share of all plugins together is limited by
// the runner's container or systemd unit.
const pluginNice = 10

// SandboxMain is the launcher: it confines itself to the plugin's
// directory and replaces itself with the plugin's program. args are the
// directory, the program and its limits (open files, memory and file
// size in bytes, processes); it returns only on an error.
func SandboxMain(args []string) int {
	if err := sandboxExec(args); err != nil {
		fmt.Fprintln(os.Stderr, "sandbox:", err)
	}
	return 3
}

func sandboxExec(args []string) error {
	if len(args) != 6 || !filepath.IsAbs(args[0]) || !filepath.IsAbs(args[1]) {
		return errors.New("usage: directory program open-files memory-bytes file-bytes processes (paths absolute)")
	}
	dir, program := args[0], args[1]
	var nums [4]uint64
	for i, a := range args[2:] {
		n, err := strconv.ParseUint(a, 10, 64)
		if err != nil {
			return fmt.Errorf("limit %q: %w", a, err)
		}
		nums[i] = n
	}
	// Linux keeps the priority, Landlock and "no new privileges" per
	// thread: everything below runs on the one thread that starts the
	// program, else the program could start on a thread without them
	runtime.LockOSThread()
	// the limits first: they hold for the plugin from its first instruction
	// the priority before the limits: RLIMIT_NICE 0 still allows a lower
	// priority, never a higher one
	if err := unix.Setpriority(unix.PRIO_PROCESS, 0, pluginNice); err != nil {
		return fmt.Errorf("priority: %w", err)
	}
	for _, rl := range resourceLimits(Limits{OpenFiles: nums[0], MemoryBytes: nums[1], FileBytes: nums[2], Processes: nums[3]}) {
		if err := unix.Setrlimit(rl.resource, &rl.limit); err != nil {
			return fmt.Errorf("resource limit %d: %w", rl.resource, err)
		}
	}
	if err := confine(dir, program); err != nil {
		return err
	}
	return unix.Exec(program, []string{program}, os.Environ()) // #nosec G204 -- the program of an installed plugin
}

// confine restricts the calling thread.
func confine(dir, program string) error {
	abi := LandlockABI()
	if abi < 1 {
		return errors.New("the kernel offers no Landlock")
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("no new privileges: %w", err)
	}
	all := fsRights(abi)
	attr := unix.LandlockRulesetAttr{Handled_access_fs: all}
	if abi >= 4 {
		attr.Handled_access_net = unix.LANDLOCK_ACCESS_NET_BIND_TCP | unix.LANDLOCK_ACCESS_NET_CONNECT_TCP
	}
	if abi >= 6 {
		attr.Scoped = unix.LANDLOCK_SCOPE_ABSTRACT_UNIX_SOCKET | unix.LANDLOCK_SCOPE_SIGNAL
	}
	// the size the kernel of this ABI knows: fs only (1–3), with net (4,
	// 5), with scopes (6 and later)
	size := unsafe.Sizeof(attr.Handled_access_fs)
	switch {
	case abi >= 6:
		size = unsafe.Offsetof(attr.Scoped) + unsafe.Sizeof(attr.Scoped)
	case abi >= 4:
		size = unsafe.Offsetof(attr.Handled_access_net) + unsafe.Sizeof(attr.Handled_access_net)
	}
	// #nosec G103 -- the Landlock system call takes a pointer to the ruleset attributes
	fd, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), size, 0)
	if errno != 0 {
		return fmt.Errorf("ruleset: %w", errno)
	}
	ruleset := int(fd)
	defer unix.Close(ruleset)

	if err := allow(ruleset, dir, all, true); err != nil {
		return fmt.Errorf("own directory: %w", err)
	}
	if err := allow(ruleset, program, (unix.LANDLOCK_ACCESS_FS_EXECUTE|unix.LANDLOCK_ACCESS_FS_READ_FILE)&all, true); err != nil {
		return fmt.Errorf("program: %w", err)
	}
	for _, p := range systemReadExec {
		if err := allow(ruleset, p, fsReadExec, false); err != nil {
			return err
		}
	}
	for _, p := range systemRead {
		if err := allow(ruleset, p, fsRead, false); err != nil {
			return err
		}
	}
	for _, p := range systemDevices {
		if err := allow(ruleset, p, unix.LANDLOCK_ACCESS_FS_READ_FILE|unix.LANDLOCK_ACCESS_FS_WRITE_FILE, false); err != nil {
			return err
		}
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, uintptr(ruleset), 0, 0); errno != 0 {
		return fmt.Errorf("restrict: %w", errno)
	}
	// the second lock, on every kernel: network, signals, ptrace, io_uring
	// (see seccomp.go)
	return seccompConfine()
}

// allow adds a rule for path; a missing path is an error only if must.
func allow(ruleset int, path string, rights uint64, must bool) error {
	fd, err := unix.Open(path, unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		if !must && errors.Is(err, unix.ENOENT) {
			return nil
		}
		return fmt.Errorf("%s: %w", path, err)
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		rights &= fsFileRights // the kernel refuses directory rights on a file
	}
	rule := unix.LandlockPathBeneathAttr{Allowed_access: rights, Parent_fd: int32(fd)} // #nosec G115 -- a file descriptor
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, uintptr(ruleset), unix.LANDLOCK_RULE_PATH_BENEATH,
		uintptr(unsafe.Pointer(&rule)), 0, 0, 0); errno != 0 { // #nosec G103 -- the Landlock system call takes a pointer to the rule
		return fmt.Errorf("%s: %w", path, errno)
	}
	return nil
}
