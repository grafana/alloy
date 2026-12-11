package postgres

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestEmbeddedExporterCollectorOptions(t *testing.T) {
	_, err := newEmbeddedExporterCollector(
		logging.NewSlogNop(), resolveExporterArgs(nil), "postgresql://localhost/app",
		pg_collector.WithCollectionTimeout("0s"),
	)
	require.ErrorContains(t, err, "timeout must be greater than 1ms")
}

func TestEmbeddedExporterCollectorNames(t *testing.T) {
	tests := []struct {
		name string
		user *PrometheusExporterArguments
		want []string
	}{
		{name: "preserves current defaults and implicit legacy groups", want: []string{"database", "database_wraparound", "postmaster", "replication", "stat_bgwriter", "stat_checkpointer", "stat_statements", "wal", "stat_activity", "stat_archiver", "stat_replication", "replication_slots", "settings"}},
		{name: "explicit standalone list does not remove legacy groups", user: &PrometheusExporterArguments{EnabledCollectors: []string{"wal"}}, want: []string{"wal", "stat_activity", "stat_archiver", "stat_replication", "replication_slots", "settings"}},
		{name: "settings remains independent of disabled defaults", user: &PrometheusExporterArguments{DisableDefaultMetrics: true}, want: []string{"settings"}},
		{name: "both disabled", user: &PrometheusExporterArguments{DisableDefaultMetrics: true, DisableSettingsMetrics: true}, want: []string{}},
		{name: "settings toggle overrides explicit selection", user: &PrometheusExporterArguments{DisableSettingsMetrics: true, EnabledCollectors: []string{"settings", "stat_statements", "stat_activity"}}, want: []string{"stat_statements", "stat_activity", "stat_archiver", "stat_replication", "replication_slots"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := resolveExporterArgs(tt.user)
			require.Equal(t, tt.want, embeddedExporterCollectorNames(logging.NewSlogNop(), args))
		})
	}
}

func TestEmbeddedExporterCustomQueryOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queries.yml")
	require.NoError(t, os.WriteFile(path, []byte("pg_stat_activity:\n  query: SELECT 1\n  metrics: []\n"), 0600))
	args := resolveExporterArgs(nil)
	args.CustomQueriesConfigPath = path
	require.NotContains(t, embeddedExporterCollectorNames(logging.NewSlogNop(), args), "stat_activity")
	require.Contains(t, embeddedExporterCollectorNames(logging.NewSlogNop(), args), "stat_archiver")
	args.CustomQueriesConfigPath = filepath.Join(t.TempDir(), "missing.yml")
	require.Contains(t, embeddedExporterCollectorNames(logging.NewSlogNop(), args), "stat_activity", "the exporter reports missing query files; defaults must remain enabled")
	require.NoError(t, os.WriteFile(path, []byte("pg_stat_activity:\n  query: [invalid"), 0600))
	args.CustomQueriesConfigPath = path
	require.Contains(t, embeddedExporterCollectorNames(logging.NewSlogNop(), args), "stat_activity")
}

func TestEmbeddedExporterCollectorAlias(t *testing.T) {
	for _, names := range [][]string{
		{"replication_slot"},
		{"replication_slot", "replication_slots"},
		{"replication_slots", "replication_slot"},
	} {
		t.Run(strings.Join(names, ","), func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			args := resolveExporterArgs(&PrometheusExporterArguments{EnabledCollectors: names})
			before := append([]string(nil), args.EnabledCollectors...)
			resolved := embeddedExporterCollectorNames(logger, args)
			require.Equal(t, []string{"replication_slots", "stat_activity", "stat_archiver", "stat_replication", "settings"}, resolved)
			logs.Reset()
			col, err := newEmbeddedExporterCollector(logger, args, "postgresql://localhost/app")
			require.NoError(t, err)
			require.NotNil(t, col)
			require.Equal(t, before, args.EnabledCollectors)
			require.Equal(t, 1, strings.Count(logs.String(), "level=WARN"))
			require.Contains(t, logs.String(), "use replication_slots in enabled_collectors instead")

			path := filepath.Join(t.TempDir(), "queries.yml")
			require.NoError(t, os.WriteFile(path, []byte("pg_replication_slots:\n  query: SELECT 1\n  metrics: []\n"), 0600))
			args.CustomQueriesConfigPath = path
			require.NotContains(t, embeddedExporterCollectorNames(logger, args), "replication_slots", "custom queries must override the aliased collector too")
		})
	}
}
