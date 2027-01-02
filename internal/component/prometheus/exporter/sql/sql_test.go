package sql

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
	"github.com/stretchr/testify/require"
)

func TestAlloyUnmarshal(t *testing.T) {
	// collector_files patterns are validated against the filesystem, so point them at a real file.
	dir := t.TempDir()
	collectorFile := filepath.Join(dir, "collector.yaml")
	require.NoError(t, os.WriteFile(collectorFile, []byte("collector_name: file_metrics\nmetrics:\n- metric_name: file_rows_total\n  type: gauge\n  help: 'Number of rows.'\n  values: [count]\n  query: \"SELECT COUNT(*) AS count FROM file_rows\""), 0o644))

	alloyConfig := fmt.Sprintf(`
	data_source_name = "postgres://user:pass@localhost:5432/dbname"
	connection_name = "app_db"
	collectors = "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""
	collector_files = [%q]
	scrape_timeout = "30s"
	scrape_timeout_offset = "1s"
	min_interval = "5m"
	max_connections = 10
	max_idle_connections = 5
	max_connection_lifetime = "1h"
	enable_ping = true
	enable_query_metrics = true
	`, collectorFile)

	var args Arguments
	err := syntax.Unmarshal([]byte(alloyConfig), &args)
	require.NoError(t, err)

	require.Equal(t, alloytypes.Secret("postgres://user:pass@localhost:5432/dbname"), args.DataSourceName)
	require.Equal(t, "app_db", args.ConnectionName)
	require.NotEmpty(t, args.Collectors.Value)
	require.Equal(t, []string{collectorFile}, args.CollectorFiles)
	require.Equal(t, 30*time.Second, args.ScrapeTimeout)
	require.Equal(t, time.Second, args.ScrapeTimeoutOffset)
	require.Equal(t, 5*time.Minute, args.MinInterval)
	require.Equal(t, 10, args.MaxConnections)
	require.Equal(t, 5, args.MaxIdleConnections)
	require.Equal(t, time.Hour, args.MaxConnectionLifetime)
	require.True(t, args.EnablePing)
	require.True(t, args.EnableQueryMetrics)
}

func TestAlloyUnmarshalDefaults(t *testing.T) {
	alloyConfig := `
	data_source_name = "postgres://user:pass@localhost:5432/dbname"
	collectors = "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(alloyConfig), &args)
	require.NoError(t, err)

	require.Equal(t, 10*time.Second, args.ScrapeTimeout)
	require.Equal(t, 500*time.Millisecond, args.ScrapeTimeoutOffset)
	require.Equal(t, time.Duration(0), args.MinInterval)
	require.Equal(t, 3, args.MaxConnections)
	require.Equal(t, 3, args.MaxIdleConnections)
	require.Equal(t, time.Duration(0), args.MaxConnectionLifetime)
	require.False(t, args.EnablePing)
	require.False(t, args.EnableQueryMetrics)
}

func TestConvert(t *testing.T) {
	alloyConfig := `
	data_source_name = "postgres://user:pass@localhost:5432/dbname"
	connection_name = "app_db"
	collectors = "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""
	scrape_timeout = "30s"
	scrape_timeout_offset = "1s"
	max_connections = 10
	max_idle_connections = 5
	enable_ping = true
	`

	var args Arguments
	err := syntax.Unmarshal([]byte(alloyConfig), &args)
	require.NoError(t, err)

	// collector_files is validated against the filesystem, so set it after unmarshalling.
	args.CollectorFiles = []string{"/etc/alloy/collectors/*.yaml"}

	res := args.Convert()

	require.Equal(t, "postgres://user:pass@localhost:5432/dbname", res.dataSourceName)
	require.Equal(t, "app_db", res.connectionName)
	require.Equal(t, args.Collectors.Value, res.collectors)
	require.Equal(t, []string{"/etc/alloy/collectors/*.yaml"}, res.collectorFiles)
	require.Equal(t, 30*time.Second, res.scrapeTimeout)
	require.Equal(t, time.Second, res.scrapeTimeoutOffset)
	require.Equal(t, 10, res.maxConnections)
	require.Equal(t, 5, res.maxIdleConnections)
	require.True(t, res.enablePing)
}

func TestArgumentsValidate(t *testing.T) {
	validCollectors := "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""

	tests := []struct {
		name   string
		update func(*Arguments)
		errMsg string
	}{
		{
			name:   "missing data_source_name",
			update: func(a *Arguments) { a.DataSourceName = "" },
			errMsg: "data_source_name is required",
		},
		{
			name:   "missing collectors and collector_files",
			update: func(a *Arguments) { a.Collectors.Value = ""; a.CollectorFiles = nil },
			errMsg: "at least one of collectors or collector_files must be set",
		},
		{
			name:   "invalid scrape_timeout",
			update: func(a *Arguments) { a.ScrapeTimeout = 0 },
			errMsg: "scrape_timeout must be positive",
		},
		{
			name:   "invalid scrape_timeout_offset",
			update: func(a *Arguments) { a.ScrapeTimeoutOffset = 0 },
			errMsg: "scrape_timeout_offset must be positive",
		},
		{
			name:   "invalid max_connections",
			update: func(a *Arguments) { a.MaxConnections = 0 },
			errMsg: "max_connections must be at least 1",
		},
		{
			name:   "invalid max_idle_connections",
			update: func(a *Arguments) { a.MaxIdleConnections = 0 },
			errMsg: "max_idle_connections must be at least 1",
		},
		{
			name:   "invalid max_connection_lifetime",
			update: func(a *Arguments) { a.MaxConnectionLifetime = -1 * time.Second },
			errMsg: "max_connection_lifetime must not be negative",
		},
		{
			name:   "valid",
			update: func(a *Arguments) {},
			errMsg: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := Arguments{
				DataSourceName:      "postgres://user:pass@localhost:5432/dbname",
				Collectors:          alloytypes.OptionalSecret{Value: validCollectors},
				ScrapeTimeout:       10 * time.Second,
				ScrapeTimeoutOffset: 500 * time.Millisecond,
				MaxConnections:      3,
				MaxIdleConnections:  3,
			}
			tt.update(&args)

			err := args.Validate()
			if tt.errMsg == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.EqualError(t, err, tt.errMsg)
			}
		})
	}
}

func TestUnmarshalInvalidCollectorsYaml(t *testing.T) {
	invalidAlloyConfig := `
	data_source_name = "postgres://user:pass@localhost:5432/dbname"
	collectors = "collector_name: app_metrics\nmetrics: ["
	`

	var invalidArgs Arguments
	err := syntax.Unmarshal([]byte(invalidAlloyConfig), &invalidArgs)
	require.Error(t, err)
	require.ErrorContains(t, err, "invalid collectors")
}

func TestUnmarshalInvalidProperty(t *testing.T) {
	invalidAlloyConfig := `
	data_source_name = "postgres://user:pass@localhost:5432/dbname"
	collectors = "- collector_name: app_metrics\n  bad_param: true\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""
	`

	var invalidArgs Arguments
	err := syntax.Unmarshal([]byte(invalidAlloyConfig), &invalidArgs)
	require.Error(t, err)
	require.ErrorContains(t, err, "unknown fields in collector: bad_param")
}

func TestParseCollectors(t *testing.T) {
	validCollector := "collector_name: file_metrics\nmetrics:\n- metric_name: file_rows_total\n  type: gauge\n  help: 'Number of rows.'\n  values: [count]\n  query: \"SELECT COUNT(*) AS count FROM file_rows\""
	validCollectors := "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""

	t.Run("collector files", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "collector.yaml")
		require.NoError(t, os.WriteFile(file, []byte(validCollector), 0o644))

		args := Arguments{CollectorFiles: []string{filepath.Join(dir, "*.yaml")}}
		collectors, err := args.parseCollectors()
		require.NoError(t, err)
		require.Len(t, collectors, 1)
		require.Equal(t, "file_metrics", collectors[0].Name)
	})

	t.Run("collector file with collectors list is rejected", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "collector.yaml")
		require.NoError(t, os.WriteFile(file, []byte("collectors:\n- "+validCollector), 0o644))

		args := Arguments{CollectorFiles: []string{file}}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "'collectors' list")
	})

	t.Run("collector file without name is rejected", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "collector.yaml")
		require.NoError(t, os.WriteFile(file, []byte("metrics:\n- metric_name: m\n  type: gauge\n  help: 'h'\n  values: [count]\n  query: \"SELECT 1 AS count\""), 0o644))

		args := Arguments{CollectorFiles: []string{file}}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "must define a collector with a name")
	})

	t.Run("collector file with unknown field is rejected", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "collector.yaml")
		require.NoError(t, os.WriteFile(file, []byte("bad_param: true\n"+validCollector), 0o644))

		args := Arguments{CollectorFiles: []string{file}}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "unknown fields in collector: bad_param")
	})

	t.Run("unmatched glob is rejected", func(t *testing.T) {
		dir := t.TempDir()

		args := Arguments{CollectorFiles: []string{filepath.Join(dir, "*.yaml")}}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "did not match any files")
	})

	t.Run("duplicate collector names are rejected", func(t *testing.T) {
		dir := t.TempDir()
		file := filepath.Join(dir, "collector.yaml")
		require.NoError(t, os.WriteFile(file, []byte("collector_name: app_metrics\nmetrics:\n- metric_name: file_rows_total\n  type: gauge\n  help: 'Number of rows.'\n  values: [count]\n  query: \"SELECT COUNT(*) AS count FROM file_rows\""), 0o644))

		args := Arguments{
			Collectors:     alloytypes.OptionalSecret{Value: validCollectors},
			CollectorFiles: []string{file},
		}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "duplicate collector name")
	})

	t.Run("inline collectors", func(t *testing.T) {
		args := Arguments{Collectors: alloytypes.OptionalSecret{Value: validCollectors}}
		collectors, err := args.parseCollectors()
		require.NoError(t, err)
		require.Len(t, collectors, 1)
		require.Equal(t, "app_metrics", collectors[0].Name)
	})

	t.Run("empty inline collectors are rejected", func(t *testing.T) {
		args := Arguments{Collectors: alloytypes.OptionalSecret{Value: "[]"}}
		_, err := args.parseCollectors()
		require.Error(t, err)
		require.ErrorContains(t, err, "must define at least one collector")
	})
}

func TestNewIntegration(t *testing.T) {
	validCollectors := "- collector_name: app_metrics\n  metrics:\n  - metric_name: app_rows_total\n    type: gauge\n    help: 'Number of rows.'\n    values: [count]\n    query: \"SELECT COUNT(*) AS count FROM app_rows\""

	c := &sqlConfig{
		dataSourceName:      "postgres://user:pass@localhost:5432/dbname",
		collectors:          validCollectors,
		scrapeTimeout:       10 * time.Second,
		scrapeTimeoutOffset: 500 * time.Millisecond,
		maxConnections:      3,
		maxIdleConnections:  3,
	}

	integration, err := c.NewIntegration(util.TestAlloyLogger(t).Slog())
	require.NoError(t, err)
	require.NotNil(t, integration)
}

func TestInstanceKey(t *testing.T) {
	c := &sqlConfig{}
	key, err := c.InstanceKey("prometheus.exporter.sql.test")
	require.NoError(t, err)
	require.Equal(t, "prometheus.exporter.sql.test", key)
}
