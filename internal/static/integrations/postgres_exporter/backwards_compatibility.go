package postgres_exporter

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"sync"

	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	pg_exporter "github.com/prometheus-community/postgres_exporter/exporter"
	"github.com/prometheus/client_golang/prometheus"
	"gopkg.in/yaml.v2"
)

const settingsCollector = "settings"

// CollectorNames preserves the v0.19.1 fork's distinction between standalone
// collectors and implicit legacy metric groups. Since v0.20.1 the latter are
// standalone collectors too (upstream PRs #1303 through #1307).
// Keep settings independent of disable_default_metrics and let custom query
// namespaces replace migrated groups, as the legacy exporter did.
func CollectorNames(logger *slog.Logger, cfg *Config) []string {
	names := NormalizeCollectorNames(logger, cfg.EnabledCollectors)
	if cfg.DisableDefaultMetrics {
		names = nil
	} else {
		if len(names) == 0 {
			names = []string{
				"database", "locks", "replication", "replication_slots", "roles",
				"stat_bgwriter", "stat_database", "stat_progress_vacuum",
				"stat_user_tables", "statio_user_tables", "wal",
			}
		}
		names = append(names, "stat_activity", "stat_archiver", "stat_replication", "replication_slots")
	}
	if !cfg.DisableSettingsMetrics {
		names = append(names, settingsCollector)
	}

	var overrides pg_exporter.UserQueries
	if cfg.QueryPath != "" {
		if data, err := os.ReadFile(cfg.QueryPath); err == nil {
			// The legacy exporter reports load errors through its error metric.
			// Unreadable or invalid files must not disable built-in collection.
			if err := yaml.Unmarshal(data, &overrides); err != nil {
				overrides = nil
			}
		}
	}
	result := make([]string, 0, len(names))
	for _, name := range names {
		if name == settingsCollector && cfg.DisableSettingsMetrics {
			continue
		}
		if isMigratedCollector(name) && name != settingsCollector {
			if _, replaced := overrides["pg_"+name]; replaced {
				continue
			}
		}
		if !slices.Contains(result, name) {
			result = append(result, name)
		}
	}
	return result
}

func isMigratedCollector(name string) bool {
	switch name {
	case settingsCollector, "stat_activity", "stat_archiver", "stat_replication", "replication_slots":
		return true
	default:
		return false
	}
}

// NewCollector builds the compatibility collectors for the configured DSNs.
// Migrated legacy groups retain their server label and run once per unique
// configured DSN, independently of autodiscovery filters. The legacy exporter runs those
// groups only on configured ("master") DSNs, not on discovered databases.
// Pre-existing standalone collectors retain their labels and first-DSN scope.
// Upstream's combined replication_slots collector and metric names are retained.
func NewCollector(logger *slog.Logger, cfg *Config, dsns []string, options ...pg_collector.Option) (prometheus.Collector, error) {
	var standalone, migrated []string
	for _, name := range CollectorNames(logger, cfg) {
		if isMigratedCollector(name) {
			migrated = append(migrated, name)
		} else {
			standalone = append(standalone, name)
		}
	}
	if len(standalone) == 0 && len(migrated) == 0 {
		// An empty upstream allowlist enables defaults; never pass it through.
		return nil, nil
	}
	if len(dsns) == 0 {
		return nil, fmt.Errorf("no PostgreSQL data source names configured")
	}
	opts := []pg_collector.Option{pg_collector.WithCollectionTimeout("10s")}
	if flags := cfg.StatStatementFlags; flags != nil {
		opts = append(opts, pg_collector.WithStatStatementsConfig(pg_collector.StatStatementsConfig{
			IncludeQuery: flags.IncludeQuery, QueryLength: flags.QueryLength, Limit: flags.Limit,
			ExcludeDatabases: flags.ExcludeDatabases, ExcludeUsers: flags.ExcludeUsers,
		}))
	}
	// Component-specific filter options override the integration defaults.
	opts = append(opts, options...)
	result := &compatibilityCollector{}
	if len(standalone) != 0 {
		col, err := pg_collector.NewPostgresCollector(logger, cfg.ExcludeDatabases, dsns[0], standalone, opts...)
		if err != nil {
			return nil, err
		}
		result.standalone = col
	}
	if len(migrated) != 0 {
		seen := make(map[string]struct{}, len(dsns))
		for _, dsn := range dsns {
			// Repeated configured DSNs would emit identical migrated series.
			if _, exists := seen[dsn]; exists {
				continue
			}
			seen[dsn] = struct{}{}
			col, err := pg_collector.NewPostgresCollector(logger, cfg.ExcludeDatabases, dsn, migrated, opts...)
			if err != nil {
				return nil, err
			}
			server, err := legacyServerLabel(dsn)
			if err != nil {
				return nil, err
			}
			result.migrated = append(result.migrated, prometheus.WrapCollectorWith(prometheus.Labels{"server": server}, col))
		}
	}
	return result, nil
}

// legacyServerLabel uses the exporter's own credential-free DSN fingerprint.
// NewServer creates a lazy SQL handle; this does not connect to the database.
func legacyServerLabel(dsn string) (string, error) {
	if dsn == "postgresql://" || dsn == "postgres://" {
		return "localhost:5432", nil
	}
	server, err := pg_exporter.NewServer(dsn)
	if err != nil {
		return "", err
	}
	defer server.Close()
	return server.String(), nil
}

type compatibilityCollector struct {
	mut        sync.RWMutex
	closed     bool
	standalone prometheus.Collector
	migrated   []prometheus.Collector
}

// CloseServers stops future collection and waits for active scrapes to finish.
// The registry cannot unregister this unchecked collector, so cleanup must leave
// it inert. Each underlying collector closes its own connections after scraping.
func (c *compatibilityCollector) CloseServers() {
	c.mut.Lock()
	defer c.mut.Unlock()
	c.closed = true
}

// Describe leaves this collector unchecked, like the legacy dynamic query
// exporter. Migrated scrape diagnostics have a server label while diagnostics
// from pre-existing standalone collectors retain their original label schema.
func (c *compatibilityCollector) Describe(chan<- *prometheus.Desc) {}

func (c *compatibilityCollector) Collect(ch chan<- prometheus.Metric) {
	c.mut.RLock()
	defer c.mut.RUnlock()
	if c.closed {
		return
	}

	var wg sync.WaitGroup
	collect := func(col prometheus.Collector) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			col.Collect(ch)
		}()
	}
	if c.standalone != nil {
		collect(c.standalone)
	}
	for _, col := range c.migrated {
		collect(col)
	}
	wg.Wait()
}
