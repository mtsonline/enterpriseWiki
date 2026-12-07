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
	return pluginrunner.NewClient(r.Socket, secret)
}
