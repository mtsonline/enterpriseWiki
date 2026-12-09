//go:build linux

package toolrun

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// launch sets the limits (they hold for the tool from its first
// instruction, and for everything it starts) and executes the tool.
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
	for _, rl := range []struct {
		resource int
		value    uint64
	}{
		{unix.RLIMIT_AS, nums[0]},
		{unix.RLIMIT_CPU, nums[1]},
		{unix.RLIMIT_FSIZE, nums[2]},
		{unix.RLIMIT_CORE, 0},
	} {
		if err := unix.Setrlimit(rl.resource, &unix.Rlimit{Cur: rl.value, Max: rl.value}); err != nil {
			return fmt.Errorf("resource limit %d: %w", rl.resource, err)
		}
	}
	return unix.Exec(args[3], args[3:], os.Environ()) // #nosec G204 -- a fixed tool found on the PATH by the wiki
}
