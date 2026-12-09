//go:build linux

package toolrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"unsafe"

	"golang.org/x/sys/unix"
)

// launch sets the limits (they hold for the tool from its first
// instruction, and for everything it starts) and executes the tool.
// Everything execve needs is prepared before the limits: once the address
// space is limited, the Go runtime (above all with the race detector,
// which reserves much address space) must not need new memory, or it dies
// before the tool starts.
func launch(args []string) error {
	if len(args) < 4 || !filepath.IsAbs(args[3]) {
		return errors.New("usage: memory cpu-seconds file-bytes /path/to/tool [arguments]")
	}
	var nums [3]uint64
	for i, a := range args[:3] {
		n, err := strconv.ParseUint(a, 10, 64)
		if err != nil || n == 0 {
			return fmt.Errorf("limit %q: a positive number", a)
		}
		nums[i] = n
	}
	path, err := unix.BytePtrFromString(args[3])
	if err != nil {
		return err
	}
	argv, err := cStrings(args[3:])
	if err != nil {
		return err
	}
	envv, err := cStrings(os.Environ())
	if err != nil {
		return err
	}
	limits := [...]struct {
		resource int
		value    unix.Rlimit
	}{
		{unix.RLIMIT_CORE, unix.Rlimit{}},
		{unix.RLIMIT_FSIZE, unix.Rlimit{Cur: nums[2], Max: nums[2]}},
		{unix.RLIMIT_CPU, unix.Rlimit{Cur: nums[1], Max: nums[1]}},
		{unix.RLIMIT_AS, unix.Rlimit{Cur: nums[0], Max: nums[0]}}, // last: no allocation after it
	}
	runtime.LockOSThread()
	debug.SetGCPercent(-1)
	for i := range limits {
		if err := unix.Setrlimit(limits[i].resource, &limits[i].value); err != nil {
			return fmt.Errorf("resource limit %d: %w", limits[i].resource, err)
		}
	}
	_, _, errno := unix.RawSyscall(unix.SYS_EXECVE, uintptr(unsafe.Pointer(path)), // #nosec G103 -- execve of a fixed tool found on the PATH by the wiki
		uintptr(unsafe.Pointer(&argv[0])), uintptr(unsafe.Pointer(&envv[0]))) // #nosec G103 -- the prepared argument and environment arrays
	return fmt.Errorf("executing %s: %w", args[3], errno)
}

// cStrings is ss as the NULL-terminated array of C strings execve takes.
func cStrings(ss []string) ([]*byte, error) {
	out := make([]*byte, len(ss)+1)
	for i, s := range ss {
		p, err := unix.BytePtrFromString(s)
		if err != nil {
			return nil, err
		}
		out[i] = p
	}
	return out, nil
}
