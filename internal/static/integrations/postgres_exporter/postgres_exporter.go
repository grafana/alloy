// Package postgres_exporter embeds https://github.com/prometheus/postgres_exporter
package postgres_exporter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"

	postgres_exporter "github.com/prometheus-community/postgres_exporter/exporter"
	"github.com/prometheus/client_golang/prometheus"
	config_util "github.com/prometheus/common/config"

	"github.com/grafana/alloy/internal/static/integrations"
	integrations_v2 "github.com/grafana/alloy/internal/static/integrations/v2"
	"github.com/grafana/alloy/internal/static/integrations/v2/metricsutils"
	"github.com/grafana/alloy/internal/util/postgresdsn"
)

// Config controls the postgres_exporter integration.
type Config struct {
	// DataSourceNames to use to connect to Postgres.
	DataSourceNames []config_util.Secret `yaml:"data_source_names,omitempty"`

	DisableSettingsMetrics bool     `yaml:"disable_settings_metrics,omitempty"`
	AutodiscoverDatabases  bool     `yaml:"autodiscover_databases,omitempty"`
	ExcludeDatabases       []string `yaml:"exclude_databases,omitempty"`
	IncludeDatabases       []string `yaml:"include_databases,omitempty"`
	DisableDefaultMetrics  bool     `yaml:"disable_default_metrics,omitempty"`
	QueryPath              string   `yaml:"query_path,omitempty"`

	//-- The fields below were not available in Grafana Agent Static. --

	// Instance is used by Alloy to specify the instance name manually. This is
	// only used when there are multiple DSNs provided.
	Instance string
	// EnabledCollectors is an explicit allowlist. An empty list selects Alloy's defaults. NOTE: Due to limitations of the postgres_exporter,
	// this is only used for the first DSN provided and only some collectors can be enabled/disabled this way. See the
	// user-facing docs for more information.
	EnabledCollectors  []string
	StatStatementFlags *StatStatementFlags
}

// Config for the stat_statement collector flags
type StatStatementFlags struct {
	IncludeQuery     bool
	QueryLength      uint
	Limit            uint
	ExcludeDatabases []string
	ExcludeUsers     []string
}

// Name returns the name of the integration this config is for.
func (c *Config) Name() string {
	return "postgres_exporter"
}

// NewIntegration converts this config into an instance of a configuration.
func (c *Config) NewIntegration(l *slog.Logger) (integrations.Integration, error) {
	return New(l, c)
}

// InstanceKey returns a simplified DSN of the first postgresql DSN, or an error if
// not exactly one DSN is provided.
func (c *Config) InstanceKey(_ string) (string, error) {
	dsn, err := c.getDataSourceNames()
	if err != nil {
		return "", err
	}
	if len(dsn) != 1 {
		if c.Instance != "" {
			return c.Instance, nil
		}
		// This should not be possible in Alloy, because `c.Instance` is always set.
		return "", fmt.Errorf("can't automatically determine a value for `instance` with %d DSN. either use 1 DSN or manually assign a value for `instance` in the integration config", len(dsn))
	}

	s, err := postgresdsn.Parse(dsn[0])
	if err != nil {
		return "", fmt.Errorf("cannot parse DSN: %w", err)
	}

	// Assign default values to s.
	//
	// PostgreSQL hostspecs can contain multiple host pairs. We'll assign a host
	// and port by default, but otherwise just use the hostname.
	if _, ok := s["host"]; !ok {
		s["host"] = "localhost"
		s["port"] = "5432"
	}

	hostport := s["host"]
	if p, ok := s["port"]; ok {
		hostport += fmt.Sprintf(":%s", p)
	}
	return fmt.Sprintf("postgresql://%s/%s", hostport, s["dbname"]), nil
}

// errInvalidDSN is returned for a DSN that is not a postgres:// URL and that
// postgres_exporter cannot read as a key-value connection string either.
var errInvalidDSN = errors.New("the DSN must be a postgres:// URL or a key-value connection string such as \"host=localhost user=postgres\", without spaces around '=', in values, or around the DSN")

// validateDataSourceNames checks every DSN, which InstanceKey only does when
// there is a single one. postgres_exporter logs a DSN it cannot parse with
// the password included, on every scrape.
func validateDataSourceNames(dsns []string) error {
	for i, dsn := range dsns {
		_, err := postgresdsn.Parse(dsn)
		if errors.Is(err, postgresdsn.ErrInvalidScheme) {
			if isKeyValue(dsn) {
				continue
			}
			err = errInvalidDSN
		}
		if err != nil {
			return fmt.Errorf("cannot parse DSN %d: %w", i+1, err)
		}
	}
	return nil
}

// isKeyValue reports whether postgres_exporter can read dsn as a key-value
// connection string. It splits a DSN that is not a postgres:// URL on spaces
// and fails, quoting the whole DSN, on a piece without '='.
func isKeyValue(dsn string) bool {
	for piece := range strings.SplitSeq(dsn, " ") {
		if !strings.Contains(piece, "=") {
			return false
		}
	}
	return true
}

// getDataSourceNames loads data source names from the config or from the
// environment, if set.
func (c *Config) getDataSourceNames() ([]string, error) {
	dsn := c.DataSourceNames
	var stringDsn []string
	if len(dsn) == 0 {
		envDsn, present := os.LookupEnv("POSTGRES_EXPORTER_DATA_SOURCE_NAME")
		if !present {
			return nil, fmt.Errorf("cannot create postgres_exporter; neither postgres_exporter.data_source_name or $POSTGRES_EXPORTER_DATA_SOURCE_NAME is set")
		}
		stringDsn = append(stringDsn, strings.Split(envDsn, ",")...)
	} else {
		for _, d := range dsn {
			stringDsn = append(stringDsn, string(d))
		}
	}
	return stringDsn, nil
}

// NormalizeCollectorNames resolves deprecated collector names and removes duplicates.
// It returns a fresh slice so callers do not modify the configured names.
func NormalizeCollectorNames(logger *slog.Logger, names []string) []string {
	result := make([]string, 0, len(names))
	warned := false
	for _, name := range names {
		if name == "replication_slot" {
			if !warned {
				logger.Warn("collector replication_slot is deprecated; use replication_slots in enabled_collectors instead")
				warned = true
			}
			name = "replication_slots"
		}
		if !slices.Contains(result, name) {
			result = append(result, name)
		}
	}
	return result
}

func init() {
	integrations.RegisterIntegration(&Config{})
	integrations_v2.RegisterLegacy(&Config{}, integrations_v2.TypeMultiplex, metricsutils.NewNamedShim("postgres"))
}

// New creates a new postgres_exporter integration. The integration scrapes
// metrics from a postgres process.
func New(logger *slog.Logger, cfg *Config) (integrations.Integration, error) {
	dsns, err := cfg.getDataSourceNames()
	if err != nil {
		return nil, err
	}
	if err := validateDataSourceNames(dsns); err != nil {
		return nil, err
	}

	e := postgres_exporter.NewExporter(
		dsns,
		logger,
		postgres_exporter.DisableDefaultMetrics(cfg.DisableDefaultMetrics),
		postgres_exporter.WithUserQueriesPath(cfg.QueryPath),
		postgres_exporter.AutoDiscoverDatabases(cfg.AutodiscoverDatabases),
		postgres_exporter.ExcludeDatabases(cfg.ExcludeDatabases),
		postgres_exporter.IncludeDatabases(strings.Join(cfg.IncludeDatabases, ",")),
		postgres_exporter.WithMetricPrefix("pg"),
	)

	run := func(ctx context.Context) error {
		<-ctx.Done()
		e.CloseServers()
		return nil
	}

	c, err := NewCollector(logger, cfg, dsns)
	if err != nil {
		return nil, fmt.Errorf("failed to create postgres_exporter collector: %w", err)
	}
	collectors := []prometheus.Collector{e}
	if c != nil {
		collectors = append(collectors, c)
	}
	return integrations.NewCollectorIntegration(
		cfg.Name(),
		integrations.WithLogger(logger),
		integrations.WithCollectors(collectors...),
		integrations.WithRunner(run),
	), nil
}
