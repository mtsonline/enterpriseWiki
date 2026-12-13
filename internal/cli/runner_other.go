//go:build !linux

package cli

import "errors"

// pluginRunner: SDK plugins run only on Linux.
func (e *env) pluginRunner([]string) error {
	return errors.New("the runner of SDK plugins runs only on Linux")
}
