package sql

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/burningalchemist/sql_exporter"
	"github.com/burningalchemist/sql_exporter/config"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"gopkg.in/yaml.v3"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/prometheus/exporter"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/static/integrations"
	"github.com/grafana/alloy/syntax/alloytypes"
)

func init() {
	component.Register(component.Registration{
		Name:      "prometheus.exporter.sql",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   exporter.Exports{},

		Build: exporter.New(createExporter, "sql"),
	})
}

func createExporter(opts component.Options, args component.Arguments) (integrations.Integration, string, error) {
	a := args.(Arguments)
	defaultInstanceKey := opts.ID // if cannot resolve instance key, use the component ID
	return integrations.NewIntegrationWithInstanceKey(opts.Logger, a.Convert(), defaultInstanceKey)
}

// DefaultArguments holds the default settings for the sql exporter.
// The defaults match the defaults of the upstream sql_exporter global configuration.
var DefaultArguments = Arguments{
	ScrapeTimeout:       10 * time.Second,
	ScrapeTimeoutOffset: 500 * time.Millisecond,
	MinInterval:         0,
	MaxConnections:      3,
	MaxIdleConnections:  3,
}

// Arguments controls the sql exporter.
type Arguments struct {
	// DataSourceName is the data source name (DSN) of the database to collect metrics from.
	// Any driver supported by sql_exporter may be used, e.g. postgres, mysql or sqlserver.
	DataSourceName alloytypes.Secret `alloy:"data_source_name,attr"`

	// ConnectionName is an optional name for the connection, exposed as the "target" label
	// on all metrics collected by this component.
	ConnectionName string `alloy:"connection_name,attr,optional"`

	// Collectors holds inline sql_exporter collector definitions as YAML,
	// a sequence of collector objects with the same format as sql_exporter collector files.
	Collectors alloytypes.OptionalSecret `alloy:"collectors,attr,optional"`

	// CollectorFiles holds glob patterns of sql_exporter collector definition files.
	// Each file must define a single collector object, with the same format as
	// sql_exporter collector files. Relative paths are resolved against the working
	// directory of the Alloy process.
	CollectorFiles []string `alloy:"collector_files,attr,optional"`

	ScrapeTimeout         time.Duration `alloy:"scrape_timeout,attr,optional"`
	ScrapeTimeoutOffset   time.Duration `alloy:"scrape_timeout_offset,attr,optional"`
	MinInterval           time.Duration `alloy:"min_interval,attr,optional"`
	MaxConnections        int           `alloy:"max_connections,attr,optional"`
	MaxIdleConnections    int           `alloy:"max_idle_connections,attr,optional"`
	MaxConnectionLifetime time.Duration `alloy:"max_connection_lifetime,attr,optional"`
	EnablePing            bool          `alloy:"enable_ping,attr,optional"`
	EnableQueryMetrics    bool          `alloy:"enable_query_metrics,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (a *Arguments) SetToDefault() {
	*a = DefaultArguments
}

// Validate implements syntax.Validator.
func (a *Arguments) Validate() error {
	if a.DataSourceName == "" {
		return errors.New("data_source_name is required")
	}
	if a.Collectors.Value == "" && len(a.CollectorFiles) == 0 {
		return errors.New("at least one of collectors or collector_files must be set")
	}
	if a.ScrapeTimeout <= 0 {
		return errors.New("scrape_timeout must be positive")
	}
	if a.ScrapeTimeoutOffset <= 0 {
		return errors.New("scrape_timeout_offset must be positive")
	}
	if a.MaxConnections < 1 {
		return errors.New("max_connections must be at least 1")
	}
	if a.MaxIdleConnections < 1 {
		return errors.New("max_idle_connections must be at least 1")
	}
	if a.MaxConnectionLifetime < 0 {
		return errors.New("max_connection_lifetime must not be negative")
	}

	// Parse collectors and collector files eagerly so that configuration errors
	// surface when the configuration is loaded, instead of at first scrape.
	if _, err := a.parseCollectors(); err != nil {
		return err
	}

	return nil
}

// Convert returns the configuration used by the integration.
func (a *Arguments) Convert() *sqlConfig {
	return &sqlConfig{
		dataSourceName:        string(a.DataSourceName),
		connectionName:        a.ConnectionName,
		collectors:            a.Collectors.Value,
		collectorFiles:        a.CollectorFiles,
		scrapeTimeout:         a.ScrapeTimeout,
		scrapeTimeoutOffset:   a.ScrapeTimeoutOffset,
		minInterval:           a.MinInterval,
		maxConnections:        a.MaxConnections,
		maxIdleConnections:    a.MaxIdleConnections,
		maxConnectionLifetime: a.MaxConnectionLifetime,
		enablePing:            a.EnablePing,
		enableQueryMetrics:    a.EnableQueryMetrics,
	}
}

// parseCollectors parses the inline collectors YAML and the collector files into
// sql_exporter collector configs. Collector names must be unique.
func (a *Arguments) parseCollectors() ([]*config.CollectorConfig, error) {
	var collectors []*config.CollectorConfig

	if a.Collectors.Value != "" {
		var inline []*config.CollectorConfig
		if err := yaml.Unmarshal([]byte(a.Collectors.Value), &inline); err != nil {
			return nil, fmt.Errorf("invalid collectors: %w", err)
		}
		if len(inline) == 0 {
			return nil, errors.New("collectors must define at least one collector")
		}
		collectors = append(collectors, inline...)
	}

	for _, pattern := range a.CollectorFiles {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			return nil, fmt.Errorf("invalid collector_files pattern %q: %w", pattern, err)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("collector_files pattern %q did not match any files", pattern)
		}
		for _, file := range matches {
			cc, err := parseCollectorFile(file)
			if err != nil {
				return nil, err
			}
			collectors = append(collectors, cc)
		}
	}

	names := make(map[string]struct{}, len(collectors))
	for _, cc := range collectors {
		if _, found := names[cc.Name]; found {
			return nil, fmt.Errorf("duplicate collector name %q", cc.Name)
		}
		names[cc.Name] = struct{}{}
	}

	return collectors, nil
}

// parseCollectorFile parses a single sql_exporter collector definition file.
// It mirrors the upstream parsing: a file must define a single collector object,
// not a list of collectors.
func parseCollectorFile(path string) (*config.CollectorConfig, error) {
	buf, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read collector file %q: %w", path, err)
	}

	var node yaml.Node
	if err := yaml.Unmarshal(buf, &node); err != nil {
		return nil, fmt.Errorf("error parsing collector file %q: %w", path, err)
	}
	if node.Kind != yaml.DocumentNode || len(node.Content) == 0 {
		return nil, fmt.Errorf("collector file %q is not a valid YAML document", path)
	}

	top := node.Content[0]
	if top.Kind != yaml.MappingNode {
		return nil, fmt.Errorf("collector file %q must define a single collector object", path)
	}
	for i := 0; i+1 < len(top.Content); i += 2 {
		keyNode, valNode := top.Content[i], top.Content[i+1]
		if keyNode.Value == "collectors" && valNode.Kind == yaml.SequenceNode {
			return nil, fmt.Errorf(
				"collector file %q contains a 'collectors' list: each file must define a single collector object",
				path,
			)
		}
	}

	cc := config.CollectorConfig{}
	if err := node.Decode(&cc); err != nil {
		return nil, fmt.Errorf("error parsing collector file %q: %w", path, err)
	}
	if cc.Name == "" {
		return nil, fmt.Errorf("collector file %q must define a collector with a name", path)
	}

	return &cc, nil
}

// sqlConfig implements integrations.Config for creating the exporter.
type sqlConfig struct {
	dataSourceName        string
	connectionName        string
	collectors            string
	collectorFiles        []string
	scrapeTimeout         time.Duration
	scrapeTimeoutOffset   time.Duration
	minInterval           time.Duration
	maxConnections        int
	maxIdleConnections    int
	maxConnectionLifetime time.Duration
	enablePing            bool
	enableQueryMetrics    bool
}

// Name returns the name of the integration.
func (c *sqlConfig) Name() string {
	return "sql"
}

// InstanceKey returns the default key (the component ID). SQL data source names cannot
// reliably be reduced to a host, so the component ID is the most stable instance key.
func (c *sqlConfig) InstanceKey(defaultKey string) (string, error) {
	return defaultKey, nil
}

// NewIntegration creates a new sql integration.
func (c *sqlConfig) NewIntegration(l *slog.Logger) (integrations.Integration, error) {
	arguments := Arguments{
		DataSourceName:        alloytypes.Secret(c.dataSourceName),
		ConnectionName:        c.connectionName,
		Collectors:            alloytypes.OptionalSecret{Value: c.collectors},
		CollectorFiles:        c.collectorFiles,
		ScrapeTimeout:         c.scrapeTimeout,
		ScrapeTimeoutOffset:   c.scrapeTimeoutOffset,
		MinInterval:           c.minInterval,
		MaxConnections:        c.maxConnections,
		MaxIdleConnections:    c.maxIdleConnections,
		MaxConnectionLifetime: c.maxConnectionLifetime,
		EnablePing:            c.enablePing,
		EnableQueryMetrics:    c.enableQueryMetrics,
	}

	collectors, err := arguments.parseCollectors()
	if err != nil {
		return nil, err
	}

	enablePing := c.enablePing
	t, err := sql_exporter.NewTarget(
		"sqlexporter",
		c.connectionName,
		"",
		c.dataSourceName,
		collectors,
		prometheus.Labels{},
		&config.GlobalConfig{
			MinInterval:             model.Duration(c.minInterval),
			ScrapeTimeout:           model.Duration(c.scrapeTimeout),
			TimeoutOffset:           model.Duration(c.scrapeTimeoutOffset),
			ScrapeErrorDropInterval: model.Duration(0),
			MaxConnLifetime:         c.maxConnectionLifetime,
			PingInterval:            model.Duration(0),
			WarmupDelay:             model.Duration(0),
			MaxConns:                c.maxConnections,
			MaxIdleConns:            c.maxIdleConnections,
			EnableQueryMetrics:      c.enableQueryMetrics,
		},
		&enablePing,
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create sql target: %w", err)
	}

	col := newTargetCollectorAdapter(t, l)

	return integrations.NewCollectorIntegration(
		c.Name(),
		integrations.WithLogger(l),
		integrations.WithCollectors(col),
	), nil
}
