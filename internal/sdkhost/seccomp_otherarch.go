//go:build linux && !amd64 && !arm64

package sdkhost

// No filter is built for other processor architectures: the launcher
// refuses to start a plugin there (only plugins.sandbox: off runs one).
const (
	seccompArch       = 0
	seccompForeignABI = 0
)
