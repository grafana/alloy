//go:build linux

package alloycli

import (
	"log/slog"

	"github.com/KimMachineGun/automemlimit/memlimit"

	"github.com/grafana/alloy/internal/runtime/logging"
)

func applyAutoMemLimit(l *logging.Logger) error {
	provider := providerFromEnv(memlimit.FromCgroup)
	_, err := memlimit.Set(memlimit.WithProvider(provider), memlimit.WithLogger(slog.New(l.Handler())))
	return err
}
