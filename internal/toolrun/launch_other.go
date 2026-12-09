//go:build !linux

package toolrun

import "errors"

// launch: the kernel's limits are set on Linux only, where the wiki runs.
func launch([]string) error {
	return errors.New("tool limits exist only on Linux")
}
