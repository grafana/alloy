package postgres_exporter

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestCompatibilityCollectorOptions(t *testing.T) {
	var configured int
	_, err := NewCollector(logging.NewSlogNop(), &Config{EnabledCollectors: []string{"wal"}},
		[]string{"postgresql://first/app", "postgresql://second/app"},
		pg_collector.WithCollectionTimeout("1s"),
		func(c *pg_collector.PostgresCollector) error {
			require.Equal(t, time.Second, c.CollectionTimeout)
			configured++
			return nil
		},
	)
	require.NoError(t, err)
	require.Equal(t, 3, configured, "options must reach the standalone collector and both migrated collector instances")
}

func TestCompatibilityCollectorNames(t *testing.T) {
	for _, tt := range []struct {
		name string
		cfg  Config
		want []string
	}{
		{name: "defaults", want: []string{"database", "locks", "replication", "replication_slots", "roles", "stat_bgwriter", "stat_database", "stat_progress_vacuum", "stat_user_tables", "statio_user_tables", "wal", "stat_activity", "stat_archiver", "stat_replication", "settings"}},
		{name: "explicit list retains implicit groups", cfg: Config{EnabledCollectors: []string{"wal"}}, want: []string{"wal", "stat_activity", "stat_archiver", "stat_replication", "replication_slots", "settings"}},
		{name: "disabled settings", cfg: Config{EnabledCollectors: []string{"settings", "wal"}, DisableSettingsMetrics: true}, want: []string{"wal", "stat_activity", "stat_archiver", "stat_replication", "replication_slots"}},
		{name: "disabled defaults retains settings", cfg: Config{DisableDefaultMetrics: true}, want: []string{"settings"}},
		{name: "both disabled", cfg: Config{DisableDefaultMetrics: true, DisableSettingsMetrics: true}, want: []string{}},
		{name: "alias and duplicate implicit collectors", cfg: Config{EnabledCollectors: []string{"replication_slot", "replication_slots", "stat_activity", "settings"}}, want: []string{"replication_slots", "stat_activity", "settings", "stat_archiver", "stat_replication"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := append([]string(nil), tt.cfg.EnabledCollectors...)
			require.Equal(t, tt.want, CollectorNames(logging.NewSlogNop(), &tt.cfg))
			require.Equal(t, before, tt.cfg.EnabledCollectors)
		})
	}
}

func TestCompatibilityCustomQueries(t *testing.T) {
	for _, tt := range []struct {
		name, contents string
		replaced       []string
	}{
		{name: "all migrated namespaces", contents: "pg_stat_activity: {}\npg_stat_archiver: {}\npg_stat_replication: {}\npg_replication_slots: {}\npg_settings: {}\n", replaced: []string{"stat_activity", "stat_archiver", "stat_replication", "replication_slots"}},
		{name: "one namespace", contents: "pg_stat_activity: {}\n", replaced: []string{"stat_activity"}},
		{name: "invalid yaml", contents: "pg_stat_activity: ["},
		{name: "invalid query shape", contents: "pg_stat_activity: not-a-query"},
		{name: "empty file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "queries.yml")
			require.NoError(t, os.WriteFile(path, []byte(tt.contents), 0600))
			cfg := &Config{QueryPath: path, EnabledCollectors: []string{"wal", "replication_slot"}}
			got := CollectorNames(logging.NewSlogNop(), cfg)
			require.Contains(t, got, "wal")
			require.Contains(t, got, "settings", "settings were not part of the overridable query map")
			for _, name := range []string{"stat_activity", "stat_archiver", "stat_replication", "replication_slots"} {
				if slices.Contains(tt.replaced, name) {
					require.NotContains(t, got, name)
				} else {
					require.Contains(t, got, name)
				}
			}
		})
	}
	cfg := &Config{QueryPath: filepath.Join(t.TempDir(), "missing.yml"), EnabledCollectors: []string{"wal"}}
	require.Equal(t, CollectorNames(logging.NewSlogNop(), &Config{EnabledCollectors: []string{"wal"}}), CollectorNames(logging.NewSlogNop(), cfg))
}

func TestCompatibilityCollectorDSNs(t *testing.T) {
	dsns := []string{"postgresql://user:secret@first.example:5433/app", "postgresql://user:secret@second.example/app"}
	for _, autodiscovery := range []bool{false, true} {
		cfg := &Config{EnabledCollectors: []string{"stat_statements"}, AutodiscoverDatabases: autodiscovery, ExcludeDatabases: []string{"app"}, IncludeDatabases: []string{"other"}}
		col, err := NewCollector(logging.NewSlogNop(), cfg, dsns)
		require.NoError(t, err)
		c := col.(*compatibilityCollector)
		require.Len(t, c.standalone.(*pg_collector.PostgresCollector).Collectors, 1)
		require.Contains(t, c.standalone.(*pg_collector.PostgresCollector).Collectors, "stat_statements")
		require.Len(t, c.migrated, 2, "configured DSNs are collected regardless of discovery filters")
		for i, server := range []string{"first.example:5433", "second.example:5432"} {
			descs := make(chan *prometheus.Desc, 2)
			c.migrated[i].Describe(descs)
			close(descs)
			for desc := range descs {
				require.Contains(t, desc.String(), `server="`+server+`"`)
				require.NotContains(t, desc.String(), "secret")
			}
		}
	}
	col, err := NewCollector(logging.NewSlogNop(), &Config{DisableDefaultMetrics: true}, dsns)
	require.NoError(t, err)
	c := col.(*compatibilityCollector)
	require.Nil(t, c.standalone)
	require.Len(t, c.migrated, 2, "settings survive disabled defaults for all configured DSNs")
	col, err = NewCollector(logging.NewSlogNop(), &Config{DisableDefaultMetrics: true, DisableSettingsMetrics: true}, dsns)
	require.NoError(t, err)
	require.Nil(t, col, "disabling everything must not re-enable upstream defaults")
}

func TestCompatibilityCollectorDuplicateDSNs(t *testing.T) {
	first := "postgresql://first.example/app"
	second := "postgresql://second.example/app"
	dsns := []string{first, first, second, first, second}
	for _, tt := range []struct {
		name          string
		autodiscovery bool
	}{
		{name: "autodiscovery enabled", autodiscovery: true},
		{name: "autodiscovery disabled"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := slices.Clone(dsns)
			col, err := NewCollector(logging.NewSlogNop(), &Config{AutodiscoverDatabases: tt.autodiscovery}, dsns)
			require.NoError(t, err)
			c := col.(*compatibilityCollector)
			require.Len(t, c.migrated, 2, "repeated DSNs must not produce duplicate migrated metrics")
			require.Equal(t, before, dsns, "deduplication must not change the configured DSNs")
			for i, server := range []string{"first.example:5432", "second.example:5432"} {
				descs := make(chan *prometheus.Desc, 2)
				c.migrated[i].Describe(descs)
				close(descs)
				for desc := range descs {
					require.Contains(t, desc.String(), `server="`+server+`"`)
				}
			}
		})
	}
}

func TestLegacyServerLabel(t *testing.T) {
	for dsn, want := range map[string]string{
		"postgresql://user:secret@db.example:5433/app?sslmode=disable": "db.example:5433",
		"postgresql://user:secret@db.example/app":                      "db.example:5432",
		"postgresql://": "localhost:5432",
		"host=db.example port=5433 user=test password=secret dbname=app": "db.example:5433",
	} {
		got, err := legacyServerLabel(dsn)
		require.NoError(t, err)
		require.Equal(t, want, got)
		require.NotContains(t, got, "secret")
	}
}

type constCollector []prometheus.Metric

func (c constCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, m := range c {
		ch <- m.Desc()
	}
}

func (c constCollector) Collect(ch chan<- prometheus.Metric) {
	for _, m := range c {
		ch <- m
	}
}

func TestCompatibilityMetricLabels(t *testing.T) {
	metric := func(name string, value float64) prometheus.Metric {
		return prometheus.MustNewConstMetric(prometheus.NewDesc(name, "test metric", nil, nil), prometheus.GaugeValue, value)
	}
	diag := func(name string) prometheus.Metric {
		return prometheus.MustNewConstMetric(prometheus.NewDesc("pg_scrape_collector_success", "test diagnostic", []string{"collector"}, nil), prometheus.GaugeValue, 1, name)
	}
	c := &compatibilityCollector{
		standalone: constCollector{metric("pg_stat_statements_calls_total", 5), diag("stat_statements")},
		migrated: []prometheus.Collector{
			prometheus.WrapCollectorWith(prometheus.Labels{"server": "first:5432"}, constCollector{metric("pg_stat_activity_count", 2), diag("stat_activity")}),
			prometheus.WrapCollectorWith(prometheus.Labels{"server": "second:5432"}, constCollector{metric("pg_stat_activity_count", 3), diag("stat_activity")}),
		},
	}
	registry := prometheus.NewPedanticRegistry()
	require.NoError(t, registry.Register(c))
	require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(`
# HELP pg_stat_statements_calls_total test metric
# TYPE pg_stat_statements_calls_total gauge
pg_stat_statements_calls_total 5
# HELP pg_stat_activity_count test metric
# TYPE pg_stat_activity_count gauge
pg_stat_activity_count{server="first:5432"} 2
pg_stat_activity_count{server="second:5432"} 3
# HELP pg_scrape_collector_success test diagnostic
# TYPE pg_scrape_collector_success gauge
pg_scrape_collector_success{collector="stat_statements"} 1
pg_scrape_collector_success{collector="stat_activity",server="first:5432"} 1
pg_scrape_collector_success{collector="stat_activity",server="second:5432"} 1
`)))
}

func TestCompatibilityCollectorErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		dsns []string
	}{
		{name: "no DSNs"},
		{name: "invalid DSN", dsns: []string{"postgresql://user:%zz@host/app"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewCollector(logging.NewSlogNop(), &Config{}, tt.dsns)
			require.Error(t, err)
		})
	}
}

func TestCompatibilityCollectorCloseServers(t *testing.T) {
	newCollector := func(value float64) *compatibilityCollector {
		metric := func(name string) prometheus.Metric {
			return prometheus.MustNewConstMetric(prometheus.NewDesc(name, "test metric", nil, nil), prometheus.GaugeValue, value)
		}
		return &compatibilityCollector{
			standalone: constCollector{metric("test_standalone")},
			migrated: []prometheus.Collector{
				prometheus.WrapCollectorWith(prometheus.Labels{"server": "first:5432"}, constCollector{metric("test_migrated")}),
				prometheus.WrapCollectorWith(prometheus.Labels{"server": "second:5432"}, constCollector{metric("test_migrated")}),
			},
		}
	}
	registry := prometheus.NewPedanticRegistry()
	col := newCollector(1)
	require.NoError(t, registry.Register(col))
	require.Equal(t, 3, testutil.CollectAndCount(col))

	// Match dbInstance.cleanupExporterCollectors, including the interface check.
	closable, ok := prometheus.Collector(col).(interface{ CloseServers() })
	require.True(t, ok)
	closable.CloseServers()
	require.False(t, registry.Unregister(col), "unchecked collectors remain in the registry")
	closable.CloseServers() // Cleanup is safe to repeat.
	count, err := testutil.GatherAndCount(registry)
	require.NoError(t, err)
	require.Zero(t, count)

	// Reconnecting registers a replacement in the same registry. The retained
	// collector must not emit stale or duplicate series.
	require.NoError(t, registry.Register(newCollector(2)))
	require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(`
# HELP test_standalone test metric
# TYPE test_standalone gauge
test_standalone 2
# HELP test_migrated test metric
# TYPE test_migrated gauge
test_migrated{server="first:5432"} 2
test_migrated{server="second:5432"} 2
`)))
}

type collectFunc func(chan<- prometheus.Metric)

func (collectFunc) Describe(chan<- *prometheus.Desc) {}

func (f collectFunc) Collect(ch chan<- prometheus.Metric) { f(ch) }

func TestCompatibilityCollectorCloseServersDuringCollect(t *testing.T) {
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	blocking := collectFunc(func(chan<- prometheus.Metric) {
		started <- struct{}{}
		<-release
	})
	col := &compatibilityCollector{standalone: blocking, migrated: []prometheus.Collector{blocking}}
	collected := make(chan struct{})
	go func() {
		col.Collect(make(chan prometheus.Metric))
		close(collected)
	}()
	<-started
	<-started

	closed := make(chan struct{})
	go func() {
		col.CloseServers()
		close(closed)
	}()
	select {
	case <-closed:
		t.Error("CloseServers returned before active collection finished")
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	<-closed
	<-collected
	col.Collect(make(chan prometheus.Metric))
	require.Empty(t, started, "closed collectors must not call underlying collectors")
}
