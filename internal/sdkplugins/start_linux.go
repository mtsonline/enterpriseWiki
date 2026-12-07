//go:build linux

package sdkplugins

import (
	"log/slog"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
)

func start(spec sdkhost.Spec, log *slog.Logger) (runner, error) {
	return sdkhost.Start(spec, log)
}
