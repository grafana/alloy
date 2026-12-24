package postgres

import (
	"log/slog"

	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	"github.com/prometheus/client_golang/prometheus"

	exporter_postgres "github.com/grafana/alloy/internal/component/prometheus/exporter/postgres"
	"github.com/grafana/alloy/internal/static/integrations/postgres_exporter"
)

// newEmbeddedExporterCollector shares the static integration's compatibility
// handling while retaining DB observability's resolved defaults and filters.
func newEmbeddedExporterCollector(logger *slog.Logger, args exporter_postgres.Arguments, dsn string, options ...pg_collector.Option) (prometheus.Collector, error) {
	return postgres_exporter.NewCollector(logger, embeddedExporterConfig(args), []string{dsn}, options...)
}

func embeddedExporterCollectorNames(logger *slog.Logger, args exporter_postgres.Arguments) []string {
	return postgres_exporter.CollectorNames(logger, embeddedExporterConfig(args))
}

func embeddedExporterConfig(args exporter_postgres.Arguments) *postgres_exporter.Config {
	return &postgres_exporter.Config{
		EnabledCollectors:      args.EnabledCollectors,
		DisableDefaultMetrics:  args.DisableDefaultMetrics,
		DisableSettingsMetrics: args.DisableSettingsMetrics,
		QueryPath:              args.CustomQueriesConfigPath,
		ExcludeDatabases:       args.AutoDiscovery.DatabaseDenylist,
		StatStatementFlags:     args.StatStatementFlags.Convert(),
	}
}
