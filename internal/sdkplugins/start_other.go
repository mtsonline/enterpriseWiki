//go:build !linux

package sdkplugins

import (
	"errors"
	"log/slog"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

func start(sdkhost.Spec, *slog.Logger) (runner, error) {
	return nil, errors.New("SDK plugins run only on Linux")
}

func runnerSpawner(config.PluginRunner) (sdkhost.Spawner, error) {
	return nil, errors.New("SDK plugins run only on Linux")
}

// RunnerFiles: SDK plugins and their runner exist only on Linux.
func RunnerFiles(config.PluginRunner) (FileKeeper, error) {
	return nil, errors.New("SDK plugins run only on Linux")
}
