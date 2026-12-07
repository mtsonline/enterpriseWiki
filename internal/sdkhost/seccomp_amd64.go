//go:build linux

package sdkhost

import "golang.org/x/sys/unix"

// seccompArch is the architecture the filter accepts; seccompForeignABI
// marks system calls of the x32 ABI, which the filter refuses.
const (
	seccompArch       = unix.AUDIT_ARCH_X86_64
	seccompForeignABI = 0x40000000
)
