// Package dbo11ypostgres is a stub receiver used to test the module layout.
package dbo11ypostgres

import (
	"context"
	"time"

	"github.com/grafana/alloy/internal/lib/database_observability"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"
	"go.uber.org/zap"
)

var typeStr = component.MustNewType("dbo11ypostgres")

// Config is the receiver configuration.
type Config struct {
	DSN string `mapstructure:"dsn"`
}

// NewFactory returns the receiver factory.
func NewFactory() receiver.Factory {
	return receiver.NewFactory(
		typeStr,
		func() component.Config { return &Config{} },
		receiver.WithLogs(createLogs, component.StabilityLevelDevelopment),
		receiver.WithMetrics(createMetrics, component.StabilityLevelDevelopment),
	)
}

type rcv struct{ logger *zap.Logger }

func (r *rcv) Start(context.Context, component.Host) error {
	rec := database_observability.Record{Op: "stub", Line: `op="stub"`, Timestamp: time.Now()}
	r.logger.Info("dbo11ypostgres started", zap.String("job", database_observability.JobName), zap.String("body", rec.Body()))
	return nil
}

func (r *rcv) Shutdown(context.Context) error { return nil }

func createLogs(_ context.Context, s receiver.Settings, _ component.Config, _ consumer.Logs) (receiver.Logs, error) {
	return &rcv{logger: s.Logger}, nil
}

func createMetrics(_ context.Context, s receiver.Settings, _ component.Config, _ consumer.Metrics) (receiver.Metrics, error) {
	return &rcv{logger: s.Logger}, nil
}
