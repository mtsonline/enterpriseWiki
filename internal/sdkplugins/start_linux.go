//go:build linux

package sdkplugins

import (
	"fmt"
	"log/slog"
	"os"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/pluginrunner"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

func start(spec sdkhost.Spec, log *slog.Logger) (runner, error) {
	return sdkhost.Start(spec, log)
}

// runnerSpawner reaches the runner of plugins.runner with the secret from
// its file (read for every start: a changed secret applies at once).
func runnerSpawner(r config.PluginRunner) (sdkhost.Spawner, error) {
	secret, err := os.ReadFile(r.SecretFile) // #nosec G304 -- a path from config.yaml
	if err != nil {
		return nil, fmt.Errorf("plugins.runner: secret: %w", err)
	}
	c, err := pluginrunner.NewClient(r.Socket, secret)
	if err != nil {
		return nil, err
	}
	c.Check = r.Check
	return c, nil
}

// RunnerFiles reaches the runner for the files of its plugins, which
// belong to the runner's user or the plugin's own (see pluginrunner/files.go).
func RunnerFiles(r config.PluginRunner) (FileKeeper, error) {
	sp, err := runnerSpawner(r)
	if err != nil {
		return nil, err
	}
	c, ok := sp.(*pluginrunner.Client)
	if !ok {
		return nil, fmt.Errorf("plugins.runner: not a runner")
	}
	return c, nil
}
