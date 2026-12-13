//go:build linux

package sdkhost

import "golang.org/x/sys/unix"

// seccompArch is the architecture the filter accepts; arm64 has no second
// ABI to refuse.
const (
	seccompArch       = unix.AUDIT_ARCH_AARCH64
	seccompForeignABI = 0
)
