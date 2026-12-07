//go:build !linux

package sdkhost

import (
	"fmt"
	"os"
)

// SandboxMain exists only on Linux, where SDK plugins run.
func SandboxMain([]string) int {
	fmt.Fprintln(os.Stderr, "sandbox: SDK plugins run only on Linux")
	return 3
}
