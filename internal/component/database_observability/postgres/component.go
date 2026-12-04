package postgres

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/grafana/ckit/shard"
	"github.com/lib/pq"
	pg_collector "github.com/prometheus-community/postgres_exporter/collector"
	pg_exporter "github.com/prometheus-community/postgres_exporter/exporter"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	"github.com/prometheus/common/model"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/postgres/collector"
	"github.com/grafana/alloy/internal/component/discovery"
	exporter_postgres "github.com/grafana/alloy/internal/component/prometheus/exporter/postgres"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/cluster"
	http_service "github.com/grafana/alloy/internal/service/http"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
)

const name = "database_observability.postgres"

const selectServerInfo = `
SELECT
	(pg_control_system()).system_identifier,
	inet_server_addr(),
	inet_server_port(),
	setting as version
FROM pg_settings
WHERE name = 'server_version';`

func init() {
	component.Register(component.Registration{
		Name:      name,
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

var (
	_ syntax.Defaulter = (*Arguments)(nil)
	_ syntax.Validator = (*Arguments)(nil)
)

type Arguments struct {
	DataSourceName     alloytypes.Secret   `alloy:"data_source_name,attr,optional"`
	ForwardTo          []loki.LogsReceiver `alloy:"forward_to,attr"`
	Targets            []discovery.Target  `alloy:"targets,attr,optional"`
	EnableCollectors   []string            `alloy:"enable_collectors,attr,optional"`
	DisableCollectors  []string            `alloy:"disable_collectors,attr,optional"`
	ExcludeDatabases   []string            `alloy:"exclude_databases,attr,optional"`
	IncludeDatabases   []string            `alloy:"include_databases,attr,optional"`
	ExcludeUsers       []string            `alloy:"exclude_users,attr,optional"`
	IncludeUsers       []string            `alloy:"include_users,attr,optional"`
	ExcludeCurrentUser bool                `alloy:"exclude_current_user,attr,optional"`

	Databases []DatabaseArguments `alloy:"database_instance,block,optional"`

	Clustering cluster.ComponentBlock `alloy:"clustering,block,optional"`

	CloudProvider          *CloudProvider               `alloy:"cloud_provider,block,optional"`
	QuerySampleArguments   QuerySampleArguments         `alloy:"query_samples,block,optional"`
	QueryDetailsArguments  QueryDetailsArguments        `alloy:"query_details,block,optional"`
	SchemaDetailsArguments SchemaDetailsArguments       `alloy:"schema_details,block,optional"`
	ExplainPlansArguments  ExplainPlansArguments        `alloy:"explain_plans,block,optional"`
	HealthCheckArguments   HealthCheckArguments         `alloy:"health_check,block,optional"`
	Logs                   LogsArguments                `alloy:"logs,block,optional"`
	PrometheusExporter     *PrometheusExporterArguments `alloy:"prometheus_exporter,block,optional"`
}

// DatabaseArguments configures one monitored database. When one or more
// `database_instance` blocks are defined, the top-level `data_source_name`, `targets`,
// and `cloud_provider` arguments must not be set.
type DatabaseArguments struct {
	Name           string            `alloy:",label"`
	DataSourceName alloytypes.Secret `alloy:"data_source_name,attr"`
	CloudProvider  *CloudProvider    `alloy:"cloud_provider,block,optional"`
	// Rules holds relabel rules applied to the metrics and the logs of this
	// database only. They run after the labels the component sets itself, so a
	// rule can use those as `source_labels`.
	Rules []*relabel.Config `alloy:"rule,block,optional"`
}

type LogsArguments struct {
	EnableErrorLogsProcessing bool `alloy:"enable_error_logs_processing,attr,optional"`
}

type CloudProvider struct {
	AWS   *AWSCloudProviderInfo   `alloy:"aws,block,optional"`
	Azure *AzureCloudProviderInfo `alloy:"azure,block,optional"`
	GCP   *GCPCloudProviderInfo   `alloy:"gcp,block,optional"`
}

type AWSCloudProviderInfo struct {
	ARN string `alloy:"arn,attr"`
}

type AzureCloudProviderInfo struct {
	SubscriptionID string `alloy:"subscription_id,attr"`
	ResourceGroup  string `alloy:"resource_group,attr"`
	ServerName     string `alloy:"server_name,attr,optional"`
}

type GCPCloudProviderInfo struct {
	ConnectionName string `alloy:"connection_name,attr"`
}

type QuerySampleArguments struct {
	CollectInterval       time.Duration `alloy:"collect_interval,attr,optional"`
	DisableQueryRedaction bool          `alloy:"disable_query_redaction,attr,optional"`
	// Deprecated: `query_samples.exclude_current_user` is deprecated in favour of the top-level setting.
	// When set (non-nil), it takes precedence over the top-level setting for the
	// query_samples collector only and preserves the legacy behaviour.
	ExcludeCurrentUser            *bool `alloy:"exclude_current_user,attr,optional"`
	EnablePreClassifiedWaitEvents bool  `alloy:"enable_pre_classified_wait_events,attr,optional"`
}

type QueryDetailsArguments struct {
	CollectInterval time.Duration `alloy:"collect_interval,attr,optional"`
	StatementsLimit int           `alloy:"statements_limit,attr,optional"`
}

type SchemaDetailsArguments struct {
	CollectInterval time.Duration `alloy:"collect_interval,attr,optional"`

	// Deprecated settings
	CacheEnabled *bool          `alloy:"cache_enabled,attr,optional"`
	CacheSize    *int           `alloy:"cache_size,attr,optional"`
	CacheTTL     *time.Duration `alloy:"cache_ttl,attr,optional"`
}

func defaultArguments() Arguments {
	return Arguments{
		ExcludeDatabases:   defaultExcludedDatabases(),
		ExcludeUsers:       defaultExcludedUsers(),
		ExcludeCurrentUser: true,
		QuerySampleArguments: QuerySampleArguments{
			CollectInterval:               10 * time.Second,
			DisableQueryRedaction:         false,
			EnablePreClassifiedWaitEvents: true,
		},
		QueryDetailsArguments: QueryDetailsArguments{
			CollectInterval: 1 * time.Minute,
			StatementsLimit: 100,
		},
		SchemaDetailsArguments: SchemaDetailsArguments{
			CollectInterval: 1 * time.Minute,
		},
		ExplainPlansArguments: ExplainPlansArguments{
			CollectInterval: 1 * time.Minute,
			PerCollectRatio: 1.0,
		},
		HealthCheckArguments: HealthCheckArguments{
			CollectInterval: 1 * time.Hour,
		},
	}
}

type ExplainPlansArguments struct {
	CollectInterval time.Duration `alloy:"collect_interval,attr,optional"`
	PerCollectRatio float64       `alloy:"per_collect_ratio,attr,optional"`
	LogVerbosePlans bool          `alloy:"log_verbose_plans,attr,optional"`
}

type HealthCheckArguments struct {
	CollectInterval time.Duration `alloy:"collect_interval,attr,optional"`
}

// PrometheusExporterArguments configures the embedded postgres_exporter scrapers.
// When this block is present, postgres_exporter metrics are served alongside the
// component's own metrics at the same /metrics endpoint.
//
// It is a distinct type (not an embedded struct) because the Alloy syntax
// system does not support anonymous/embedded fields.
// Note: data_source_names is ignored; the component's data_source_name is always used.
type PrometheusExporterArguments exporter_postgres.Arguments

func (a *PrometheusExporterArguments) SetToDefault() {
	*a = PrometheusExporterArguments(exporter_postgres.DefaultArguments)
}

func (a *PrometheusExporterArguments) Validate() error {
	args := exporter_postgres.Arguments(*a)
	return args.Validate()
}

// defaultEnabledCollectors is a replacement allowlist, not additive, so it lists all collectors enabled by default here.
var defaultEnabledCollectors = []string{
	"database",
	"database_wraparound",
	"postmaster",
	"replication",
	"stat_bgwriter",
	"stat_checkpointer",
	"stat_statements",
	"wal",
}

// resolveExporterArgs injects defaultEnabledCollectors after decoding, since SetToDefault runs before the user's block is decoded onto it.
func resolveExporterArgs(userBlock *PrometheusExporterArguments) exporter_postgres.Arguments {
	exporterArgs := exporter_postgres.DefaultArguments
	if exporterArgs.StatStatementFlags != nil {
		exporterArgs.StatStatementFlags.Limit = 100
	}
	if userBlock != nil {
		exporterArgs = exporter_postgres.Arguments(*userBlock)
	}
	if !exporterArgs.DisableDefaultMetrics && len(exporterArgs.EnabledCollectors) == 0 {
		exporterArgs.EnabledCollectors = defaultEnabledCollectors
	}

	statStatementsFlags := exporter_postgres.StatStatementFlags{}
	if exporterArgs.StatStatementFlags != nil {
		statStatementsFlags = *exporterArgs.StatStatementFlags
	}
	if statStatementsFlags.Limit == 0 {
		statStatementsFlags.Limit = 100
	}
	exporterArgs.StatStatementFlags = &statStatementsFlags

	return exporterArgs
}

func applyExporterExclusions(exporterArgs exporter_postgres.Arguments, excludeDatabases, includeDatabases, excludeUsers, includeUsers []string, currentUser sql.NullString) exporter_postgres.Arguments {
	exporterArgs.AutoDiscovery.DatabaseAllowlist = database_observability.ResolveInclusions(
		includeDatabases,
		exporterArgs.AutoDiscovery.DatabaseAllowlist,
	)

	alwaysExcludedDatabases := database_observability.MergeExclusions(
		collector.AlwaysExcludedDatabases(),
		database_observability.EffectiveDefaultExclusions(defaultExcludedDatabases(), includeDatabases, false),
	)
	userExcludeDatabases := database_observability.UserConfiguredExclusions(excludeDatabases, defaultExcludedDatabases())
	exporterArgs.AutoDiscovery.DatabaseDenylist = database_observability.ResolveExclusions(
		alwaysExcludedDatabases,
		userExcludeDatabases,
		exporterArgs.AutoDiscovery.DatabaseDenylist,
	)

	exporterArgs.StatStatementFlags.ExcludeDatabases = database_observability.ResolveExclusions(
		alwaysExcludedDatabases,
		userExcludeDatabases,
		exporterArgs.StatStatementFlags.ExcludeDatabases,
	)

	resolvedExcludeUsers := database_observability.ResolveExclusions(
		database_observability.EffectiveDefaultExclusions(defaultExcludedUsers(), includeUsers, false),
		database_observability.UserConfiguredExclusions(excludeUsers, defaultExcludedUsers()),
		exporterArgs.StatStatementFlags.ExcludeUsers,
	)
	var currentUserExclusion []string
	if currentUser.Valid {
		currentUserExclusion = []string{currentUser.String}
	}
	exporterArgs.StatStatementFlags.ExcludeUsers = database_observability.MergeExclusions(
		resolvedExcludeUsers,
		currentUserExclusion,
	)
	return exporterArgs
}

// exporterCollectorFilters holds the filters passed to the embedded exporter's
// collectors. A config is nil when its collector isn't enabled, because the
// exporter validates every config it's given, even for collectors that don't run.
type exporterCollectorFilters struct {
	statStatements *pg_collector.StatStatementsConfig
	statDatabase   *pg_collector.StatDatabaseConfig
	locks          *pg_collector.LocksConfig
}

// buildExporterCollectorFilters builds the embedded exporter's collector filters
// from exporterArgs, as returned by applyExporterExclusions. stat_database and
// locks only use the top-level database filters, the same ones the component's
// own collectors use.
//
// The exporter rejects a name that is both included and excluded, so excluded
// users are removed from the stat_statements include list: the current user is
// only known at connect time, so Validate can't reject it.
func buildExporterCollectorFilters(args Arguments, exporterArgs exporter_postgres.Arguments) (exporterCollectorFilters, error) {
	includeDatabases := database_observability.MergeExclusions(args.IncludeDatabases)
	excludeDatabases := database_observability.MergeExclusions(
		collector.AlwaysExcludedDatabases(),
		database_observability.EffectiveExclusions(defaultExcludedDatabases(), args.ExcludeDatabases, args.IncludeDatabases, false),
	)

	var filters exporterCollectorFilters
	if flags := exporterArgs.StatStatementFlags; flags != nil && slices.Contains(exporterArgs.EnabledCollectors, "stat_statements") {
		includeUsers := database_observability.MergeExclusions(args.IncludeUsers)
		var removedUsers []string
		includeUsers = slices.DeleteFunc(includeUsers, func(user string) bool {
			if slices.Contains(flags.ExcludeUsers, user) {
				removedUsers = append(removedUsers, user)
				return true
			}
			return false
		})
		if len(removedUsers) > 0 && len(includeUsers) == 0 {
			return exporterCollectorFilters{}, fmt.Errorf(
				"include_users only lists users that the embedded exporter's stat_statements collector excludes (%s), so it would report every user; set exclude_current_user = false to monitor the user Alloy connects as",
				strings.Join(removedUsers, ", "),
			)
		}

		filters.statStatements = &pg_collector.StatStatementsConfig{
			IncludeQuery:     flags.IncludeQuery,
			QueryLength:      flags.QueryLength,
			Limit:            flags.Limit,
			IncludeDatabases: includeDatabases,
			ExcludeDatabases: flags.ExcludeDatabases,
			IncludeUsers:     includeUsers,
			ExcludeUsers:     flags.ExcludeUsers,
		}
	}
	if slices.Contains(exporterArgs.EnabledCollectors, "stat_database") {
		filters.statDatabase = &pg_collector.StatDatabaseConfig{
			IncludeDatabases: includeDatabases,
			ExcludeDatabases: excludeDatabases,
		}
	}
	if slices.Contains(exporterArgs.EnabledCollectors, "locks") {
		filters.locks = &pg_collector.LocksConfig{
			IncludeDatabases: includeDatabases,
			ExcludeDatabases: excludeDatabases,
		}
	}
	return filters, nil
}

func (f exporterCollectorFilters) options() []pg_collector.Option {
	var opts []pg_collector.Option
	if f.statStatements != nil {
		opts = append(opts, pg_collector.WithStatStatementsConfig(*f.statStatements))
	}
	if f.statDatabase != nil {
		opts = append(opts, pg_collector.WithStatDatabaseConfig(*f.statDatabase))
	}
	if f.locks != nil {
		opts = append(opts, pg_collector.WithLocksConfig(*f.locks))
	}
	return opts
}

func defaultExcludedDatabases() []string {
	return []string{
		"alloydbadmin",
		"alloydbmetadata",
		"azure_maintenance",
		"azure_sys",
		"cloudsqladmin",
		"rdsadmin",
		"template0",
		"template1",
	}
}

func defaultExcludedUsers() []string {
	return []string{
		"azuresu",
		"cloudsqladmin",
		"db-o11y", // default recommended user
		"rdsadmin",
	}
}

func (a *Arguments) SetToDefault() {
	*a = defaultArguments()
}

// databaseNameRegex matches the identifiers the Alloy syntax parser accepts
// as block labels. It's checked again here as a backstop for programmatically
// constructed Arguments, and because the label is used in the per-database
// metrics URL path.
var databaseNameRegex = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (a *Arguments) Validate() error {
	if err := database_observability.ValidateInclusions(a.IncludeDatabases, collector.AlwaysExcludedDatabases(), a.ExcludeDatabases, defaultExcludedDatabases(), "include_databases", "exclude_databases", false); err != nil {
		return err
	}
	if err := database_observability.ValidateInclusions(a.IncludeUsers, nil, a.ExcludeUsers, defaultExcludedUsers(), "include_users", "exclude_users", false); err != nil {
		return err
	}
	// The embedded exporter's stat_statements collector gets the top-level include
	// lists, and the exporter rejects a name that it's also told to exclude.
	if a.PrometheusExporter != nil && a.PrometheusExporter.StatStatementFlags != nil {
		nested := a.PrometheusExporter.StatStatementFlags
		if err := database_observability.ValidateInclusions(a.IncludeDatabases, nil, nested.ExcludeDatabases, nil, "include_databases", "prometheus_exporter > stat_statements > exclude_databases", false); err != nil {
			return err
		}
		if err := database_observability.ValidateInclusions(a.IncludeUsers, nil, nested.ExcludeUsers, nil, "include_users", "prometheus_exporter > stat_statements > exclude_users", false); err != nil {
			return err
		}
	}

	if len(a.Databases) == 0 {
		_, err := pq.ParseURL(string(a.DataSourceName)) //nolint:staticcheck // pq.ParseURL is deprecated but needed for URL validation
		if err != nil {
			return err
		}
		if a.PrometheusExporter != nil && len(a.Targets) > 0 {
			return fmt.Errorf("prometheus_exporter and targets are mutually exclusive: use prometheus_exporter to embed the exporter, or targets to scrape an external one")
		}
		return validateCloudProvider(a.CloudProvider)
	}

	// database_instance blocks are defined: per-database settings must not also be set
	// at the top level.
	if a.DataSourceName != "" {
		return fmt.Errorf("data_source_name and database_instance blocks are mutually exclusive")
	}
	if len(a.Targets) > 0 {
		return fmt.Errorf("targets and database_instance blocks are mutually exclusive: database_instance blocks always use the embedded exporter")
	}
	if a.CloudProvider != nil {
		return fmt.Errorf("cloud_provider and database_instance blocks are mutually exclusive: set cloud_provider on each database_instance block")
	}

	names := make(map[string]struct{}, len(a.Databases))
	servers := make(map[string]string, len(a.Databases))
	// instances tracks the instance label each block rewrites to, where a rule
	// fixes it at load time, so that two blocks can't collapse onto one series.
	instances := make(map[string]string, len(a.Databases))
	for _, db := range a.Databases {
		if !databaseNameRegex.MatchString(db.Name) {
			return fmt.Errorf("database_instance block label %q must be a valid identifier (letters, digits, and underscores, not starting with a digit)", db.Name)
		}
		if _, ok := names[db.Name]; ok {
			return fmt.Errorf("duplicate database_instance block label %q", db.Name)
		}
		names[db.Name] = struct{}{}

		key, err := instanceKey(string(db.DataSourceName))
		if err != nil {
			return fmt.Errorf("database_instance %q: %w", db.Name, err)
		}
		if other, ok := servers[key]; ok {
			return fmt.Errorf("database_instance blocks %q and %q resolve to the same server %q", other, db.Name, key)
		}
		servers[key] = db.Name

		if err := validateCloudProvider(db.CloudProvider); err != nil {
			return fmt.Errorf("database_instance %q: %w", db.Name, err)
		}

		if err := database_observability.ValidateRelabelRules(db.Rules); err != nil {
			return fmt.Errorf("database_instance %q: %w", db.Name, err)
		}

		if value, known := database_observability.StaticInstanceLabel(db.Rules); known {
			if other, ok := instances[value]; ok {
				return fmt.Errorf("database_instance blocks %q and %q both set the instance label to %q, which would collapse them onto one series", other, db.Name, value)
			}
			instances[value] = db.Name
		}
	}
	return nil
}

func validateCloudProvider(cp *CloudProvider) error {
	if cp == nil {
		return nil
	}
	count := 0
	if cp.AWS != nil {
		count++
	}
	if cp.Azure != nil {
		count++
	}
	if cp.GCP != nil {
		count++
	}
	if count > 1 {
		return fmt.Errorf("cloud_provider: at most one of aws, azure, or gcp must be specified")
	}
	return nil
}

type Exports struct {
	Targets      []discovery.Target `alloy:"targets,attr"`
	LogsReceiver loki.LogsReceiver  `alloy:"logs_receiver,attr,optional"`
	// LogsReceivers holds one logs receiver per database_instance block,
	// keyed by block label. It's empty in the single-DSN form, which exports
	// its receiver as logs_receiver instead.
	LogsReceivers map[string]loki.LogsReceiver `alloy:"logs_receivers,attr,optional"`
}

var (
	_ component.Component       = (*Component)(nil)
	_ http_service.Component    = (*Component)(nil)
	_ component.HealthComponent = (*Component)(nil)
	_ cluster.Component         = (*Component)(nil)
)

type Collector interface {
	Name() string
	Start(context.Context) error
	Stopped() bool
	Stop()
}

type Component struct {
	opts    component.Options
	args    Arguments
	handler loki.LogsReceiver
	fanout  *loki.Fanout
	mut     sync.RWMutex
	openSQL func(driverName, dataSourceName string) (*sql.DB, error)

	cluster cluster.Cluster
	// clusterChanged wakes the Run loop to reconcile database ownership. It
	// has capacity 1 so notifications coalesce.
	clusterChanged chan struct{}

	// logsReceivers holds the receiver pump of each configured database,
	// keyed by database name ("" in the single-DSN form). ensurePumps
	// creates a pump on demand and reuses it across Updates; removeStalePumps
	// stops and removes the pump for a database_instance block that was
	// removed or renamed. Guarded by mut.
	logsReceivers map[string]*receiverPump

	// instances holds one dbInstance per configured database. The slice is
	// replaced wholesale on Update and stored atomically so that Handler can
	// read it without blocking on mut while an Update is connecting. Mutation
	// of dbInstance fields is guarded by mut.
	instances atomic.Pointer[[]*dbInstance]
	// handlerMux serves the per-database metrics endpoints. It's rebuilt
	// whenever the instances are replaced.
	handlerMux atomic.Pointer[http.ServeMux]
}

func (c *Component) loadInstances() []*dbInstance {
	if p := c.instances.Load(); p != nil {
		return *p
	}
	return nil
}

func (c *Component) storeInstances(instances []*dbInstance) {
	mux := http.NewServeMux()
	for _, inst := range instances {
		mux.Handle(metricsPath(inst.cfg.name), promhttp.HandlerFor(inst.registry, promhttp.HandlerOpts{}))
	}
	c.instances.Store(&instances)
	c.handlerMux.Store(mux)
}

// ensurePumps creates and starts the receiver pumps missing for the given
// configs. Existing pumps are reused so the exported receivers stay stable.
// Must be called with c.mut locked.
func (c *Component) ensurePumps(cfgs []databaseConfig) {
	for _, cfg := range cfgs {
		if _, ok := c.logsReceivers[cfg.name]; ok {
			continue
		}
		pump := newReceiverPump()
		c.logsReceivers[cfg.name] = pump
		pump.wg.Go(func() { pump.run(pump.stop) })
	}
}

// removeStalePumps stops and removes the receiver pump of every database no
// longer present in cfgs, so a database_instance block that's removed or
// renamed doesn't leak its pump goroutine for the rest of the component's
// lifetime. Must be called with c.mut locked.
func (c *Component) removeStalePumps(cfgs []databaseConfig) {
	keep := make(map[string]struct{}, len(cfgs))
	for _, cfg := range cfgs {
		keep[cfg.name] = struct{}{}
	}
	for name, pump := range c.logsReceivers {
		if _, ok := keep[name]; ok {
			continue
		}
		close(pump.stop)
		delete(c.logsReceivers, name)
	}
}

// stopPumps stops every remaining receiver pump and waits for each one's
// goroutine to exit.
func (c *Component) stopPumps() {
	c.mut.Lock()
	pumps := make([]*receiverPump, 0, len(c.logsReceivers))
	for _, pump := range c.logsReceivers {
		close(pump.stop)
		pumps = append(pumps, pump)
	}
	c.mut.Unlock()

	for _, pump := range pumps {
		pump.wg.Wait()
	}
}

func New(opts component.Options, args Arguments) (*Component, error) {
	return new(opts, args, sql.Open)
}

func new(opts component.Options, args Arguments, openFn func(driverName, dataSourceName string) (*sql.DB, error)) (*Component, error) {
	c := &Component{
		opts:           opts,
		args:           args,
		fanout:         loki.NewFanout(args.ForwardTo),
		handler:        loki.NewLogsReceiver(),
		openSQL:        openFn,
		logsReceivers:  make(map[string]*receiverPump),
		clusterChanged: make(chan struct{}, 1),
	}

	data, err := opts.GetServiceData(cluster.ServiceName)
	if err != nil {
		return nil, fmt.Errorf("failed to get information about cluster: %w", err)
	}
	c.cluster = data.(cluster.Cluster)

	// Export the logs receivers immediately, before any database is
	// connected, so that loki.source.* components can wire to them even when
	// a database is initially unreachable.
	c.mut.Lock()
	c.ensurePumps(args.databaseConfigs())
	c.exportState()
	c.mut.Unlock()

	if err := c.Update(args); err != nil {
		c.stopPumps()
		return nil, err
	}

	return c, nil
}

func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.opts.Logger.Info(name + " component shutting down, stopping collectors")

		loki.Drain(c.handler, c.fanout, loki.DefaultDrainTimeout, func() {
			c.mut.Lock()
			defer c.mut.Unlock()

			c.stopInstances(c.loadInstances())
		})

		// Stop the receiver pumps only after the instances are stopped, so
		// the exported receivers stay drained for the whole drain window.
		c.stopPumps()
	}()

	var (
		wg                 sync.WaitGroup
		consumeCtx, cancel = context.WithCancel(context.Background())
	)

	wg.Go(func() { loki.Consume(consumeCtx, c.handler, c.fanout) })

	wg.Go(func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		defer cancel()

		for {
			select {
			case <-ctx.Done():
				return
			case <-c.clusterChanged:
				c.reconcileCluster()
			case <-ticker.C:
				// Reconcile ownership on the periodic tick as well, as a
				// backstop in case a cluster notification was missed.
				c.reconcileCluster()

				c.mut.RLock()
				needsReconnect := false
				for _, inst := range c.loadInstances() {
					if len(inst.collectors) == 0 {
						needsReconnect = true
						break
					}
				}
				c.mut.RUnlock()

				if needsReconnect {
					c.opts.Logger.Debug("attempting to reconnect to database")
					if err := c.tryReconnect(ctx); err != nil {
						c.opts.Logger.Error("reconnection attempt failed", "err", err)
					}
				}
			}
		}
	})

	wg.Wait()

	return nil
}

func (c *Component) reportInstanceError(inst *dbInstance, errorMsg string, err error) {
	if inst.cfg.name != "" {
		errorMsg = fmt.Sprintf("database %q: %s", inst.cfg.name, errorMsg)
	}
	c.opts.Logger.Error(fmt.Sprintf("%s: %+v", errorMsg, err))
	inst.healthErr.Store(fmt.Sprintf("%s: %+v", errorMsg, err))
}

func (c *Component) tryReconnect(ctx context.Context) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	var errs []error
	for _, inst := range c.loadInstances() {
		if len(inst.collectors) > 0 {
			continue
		}
		if err := c.connectAndStartCollectors(ctx, inst); err != nil {
			c.reportInstanceError(inst, "reconnection failed", err)
			errs = append(errs, err)
			continue
		}
		inst.healthErr.Store("")
	}

	c.exportState()
	return errors.Join(errs...)
}

// stopInstances stops the collectors of the given instances, releases their
// embedded exporters, and closes their database connections. Must be called
// with c.mut locked.
func (c *Component) stopInstances(instances []*dbInstance) {
	for _, inst := range instances {
		if pump := c.logsReceivers[inst.cfg.name]; pump != nil {
			pump.clearTarget()
		}
		for _, collector := range inst.collectors {
			collector.Stop()
		}
		inst.collectors = nil
		inst.cleanupExporterCollectors()
		if inst.dbConnection != nil {
			inst.dbConnection.Close()
			inst.dbConnection = nil
		}
	}
}

// exportState publishes the targets of all connected database instances and
// the exported logs receivers. Must be called with c.mut locked.
func (c *Component) exportState() {
	targets := make([]discovery.Target, 0)
	for _, inst := range c.loadInstances() {
		targets = append(targets, inst.exportedTargets...)
	}

	exports := Exports{Targets: targets}
	if len(c.args.Databases) == 0 {
		if pump := c.logsReceivers[""]; pump != nil {
			exports.LogsReceiver = pump.exported
		}
	} else {
		receivers := make(map[string]loki.LogsReceiver, len(c.args.Databases))
		for _, db := range c.args.Databases {
			if pump := c.logsReceivers[db.Name]; pump != nil {
				receivers[db.Name] = pump.exported
			}
		}
		exports.LogsReceivers = receivers
	}
	c.opts.OnStateChange(exports)
}

// dbConnectTimeout bounds the connectivity check and the server-info queries
// when (re)connecting to a database, so that one unresponsive server can't
// stall an Update for long while it holds the component lock.
const dbConnectTimeout = 10 * time.Second

// connectAndStartCollectors handles the full connection lifecycle of one
// database instance: closes its old connection, opens a new one, queries
// server info, and starts its collectors.
// Must be called with c.mut locked
func (c *Component) connectAndStartCollectors(ctx context.Context, inst *dbInstance) error {
	if inst.dbConnection != nil {
		inst.dbConnection.Close()
		inst.dbConnection = nil
	}
	inst.cleanupExporterCollectors()

	dbConnection, err := c.openSQL("postgres", string(inst.cfg.dsn))
	if err != nil {
		return fmt.Errorf("failed to open database connection: %w", err)
	}

	if dbConnection == nil {
		return fmt.Errorf("nil DB connection")
	}

	connectCtx, cancel := context.WithTimeout(ctx, dbConnectTimeout)
	defer cancel()
	if err = dbConnection.PingContext(connectCtx); err != nil {
		dbConnection.Close()
		return fmt.Errorf("failed to ping database: %w", err)
	}
	inst.dbConnection = dbConnection

	rs := dbConnection.QueryRowContext(connectCtx, selectServerInfo)
	if err := rs.Err(); err != nil {
		return fmt.Errorf("failed to query engine version: %w", err)
	}

	var systemID, systemIP, systemPort, engineVersion sql.NullString
	if err := rs.Scan(&systemID, &systemIP, &systemPort, &engineVersion); err != nil {
		return fmt.Errorf("failed to scan engine version: %w", err)
	}

	generatedSystemID := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%s:%s:%s",
		systemID.String, systemIP.String, systemPort.String, inst.instanceKey)))

	// Get the current user and compute the effective exclude users list.
	var currentUser sql.NullString
	var currentUserExclusion []string
	if c.args.ExcludeCurrentUser {
		if err := dbConnection.QueryRowContext(connectCtx, "SELECT current_user").Scan(&currentUser); err != nil {
			return fmt.Errorf("failed to query current_user: %w", err)
		}
		if currentUser.Valid {
			currentUserExclusion = []string{currentUser.String}
		}
	}
	effectiveExcludeUsers := database_observability.MergeExclusions(
		database_observability.EffectiveExclusions(defaultExcludedUsers(), c.args.ExcludeUsers, c.args.IncludeUsers, false),
		currentUserExclusion,
	)

	var cp *database_observability.CloudProvider
	if inst.cfg.cloudProvider != nil {
		cloudProvider, err := populateCloudProviderFromConfig(inst.cfg.cloudProvider)
		if err != nil {
			return fmt.Errorf("failed to collect cloud provider information from config: %w", err)
		}
		cp = cloudProvider
	} else {
		cloudProvider, err := populateCloudProviderFromDSN(string(inst.cfg.dsn))
		if err != nil {
			return fmt.Errorf("failed to collect cloud provider information from DSN: %w", err)
		}
		cp = cloudProvider
	}

	if len(inst.cfg.targets) == 0 {
		exporterArgs := resolveExporterArgs(c.args.PrometheusExporter)
		exporterArgs = applyExporterExclusions(exporterArgs, c.args.ExcludeDatabases, c.args.IncludeDatabases, c.args.ExcludeUsers, c.args.IncludeUsers, currentUser)
		collectorFilters, err := buildExporterCollectorFilters(c.args, exporterArgs)
		if err != nil {
			return err
		}
		dsn := string(inst.cfg.dsn)

		e := pg_exporter.NewExporter(
			[]string{dsn},
			c.opts.Logger,
			pg_exporter.DisableDefaultMetrics(exporterArgs.DisableDefaultMetrics),
			pg_exporter.WithUserQueriesPath(exporterArgs.CustomQueriesConfigPath),
			pg_exporter.DisableSettingsMetrics(exporterArgs.DisableSettingsMetrics),
			pg_exporter.AutoDiscoverDatabases(true),
			pg_exporter.ExcludeDatabases(exporterArgs.AutoDiscovery.DatabaseDenylist),
			pg_exporter.IncludeDatabases(strings.Join(exporterArgs.AutoDiscovery.DatabaseAllowlist, ",")),
			pg_exporter.WithMetricPrefix("pg"),
		)
		if err := inst.registry.Register(e); err != nil {
			return fmt.Errorf("failed to register prometheus_exporter: %w", err)
		}
		inst.exporterCollectors = append(inst.exporterCollectors, e)

		if !exporterArgs.DisableDefaultMetrics {
			collectorOpts := append([]pg_collector.Option{pg_collector.WithCollectionTimeout("10s")}, collectorFilters.options()...)
			col, err := pg_collector.NewPostgresCollector(
				c.opts.Logger,
				exporterArgs.AutoDiscovery.DatabaseDenylist,
				dsn,
				exporterArgs.EnabledCollectors,
				collectorOpts...,
			)
			if err != nil {
				return fmt.Errorf("failed to create postgres collector: %w", err)
			}
			if err := inst.registry.Register(col); err != nil {
				return fmt.Errorf("failed to register postgres collector: %w", err)
			}
			inst.exporterCollectors = append(inst.exporterCollectors, col)
		}
	}

	builtinRules := database_observability.GetRelabelingRules(generatedSystemID, cp)

	allTargets := append([]discovery.Target{inst.baseTarget}, inst.cfg.targets...)
	targets := make([]discovery.Target, 0, len(allTargets))
	for _, t := range allTargets {
		builder := discovery.NewTargetBuilderFrom(t)
		if !relabel.ProcessBuilder(builder, builtinRules...) {
			continue
		}
		// The per-database rules run second, so that a rule can use the labels
		// the component's own rules set, such as server_id, as source_labels.
		if !database_observability.ApplyRules(builder, inst.cfg.rules) {
			continue
		}
		targets = append(targets, builder.Target())
	}
	inst.exportedTargets = targets

	if pump := c.logsReceivers[inst.cfg.name]; pump != nil {
		pump.clearTarget()
	}
	for _, collector := range inst.collectors {
		collector.Stop()
	}
	inst.collectors = nil

	if err := c.startCollectors(inst, generatedSystemID, engineVersion.String, cp, effectiveExcludeUsers); err != nil {
		return fmt.Errorf("failed to start collectors: %w", err)
	}

	return nil
}

func (c *Component) Update(args component.Arguments) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	newArgs := args.(Arguments)

	// Build the new instances before touching any state, so that a failed
	// rebuild returns an error while the previous instances keep running.
	owned := c.ownedDatabases(newArgs.databaseConfigs(), newArgs.Clustering.Enabled)
	instances, err := c.buildInstances(owned)
	if err != nil {
		return err
	}

	c.args = newArgs

	c.warnOnStatementLimitMismatch()
	c.warnOnExclusionsMismatch()

	c.fanout.UpdateChildren(c.args.ForwardTo)
	// Every configured database gets a pump, owned or not: non-owned
	// databases still export a receiver that discards entries, so upstream
	// components never block on a node that doesn't collect from them.
	c.ensurePumps(newArgs.databaseConfigs())
	c.removeStalePumps(newArgs.databaseConfigs())

	c.replaceInstances(instances)
	return nil
}

func (c *Component) warnOnStatementLimitMismatch() {
	queryDetailsEnabled := enableOrDisableCollectors(c.args)[collector.QueryDetailsCollector]
	if !queryDetailsEnabled {
		return
	}

	usesEmbeddedPostgresExporter := len(c.args.Targets) == 0
	if !usesEmbeddedPostgresExporter {
		return
	}

	exporterArgs := resolveExporterArgs(c.args.PrometheusExporter)
	statStatementsEnabled := !exporterArgs.DisableDefaultMetrics && slices.Contains(exporterArgs.EnabledCollectors, "stat_statements")

	if !statStatementsEnabled {
		return
	}

	if exporterArgs.StatStatementFlags != nil {
		queryDetailsLimit := c.args.QueryDetailsArguments.StatementsLimit
		statStatementsLimit := exporterArgs.StatStatementFlags.Limit
		limitsDiffer := queryDetailsLimit != int(statStatementsLimit)
		if !limitsDiffer {
			return
		}
		c.opts.Logger.Warn(
			"query_details and prometheus_exporter stat_statements limits differ",
			"query_details_limit", queryDetailsLimit,
			"stat_statements_limit", exporterArgs.StatStatementFlags.Limit,
		)
	}
}

func (c *Component) warnOnExclusionsMismatch() {
	usesEmbeddedPostgresExporter := len(c.args.Targets) == 0
	if !usesEmbeddedPostgresExporter {
		return
	}

	exporterArgs := applyExporterExclusions(
		resolveExporterArgs(c.args.PrometheusExporter),
		c.args.ExcludeDatabases,
		c.args.IncludeDatabases,
		c.args.ExcludeUsers,
		c.args.IncludeUsers,
		sql.NullString{},
	)

	topLevelIncludeDatabases := database_observability.MergeExclusions(c.args.IncludeDatabases)
	if !database_observability.SameExclusions(topLevelIncludeDatabases, exporterArgs.AutoDiscovery.DatabaseAllowlist) {
		c.opts.Logger.Warn(
			"include_databases and prometheus_exporter autodiscovery database_allowlist differ; prefer setting top-level include_databases only",
			"include_databases", topLevelIncludeDatabases,
			"autodiscovery_database_allowlist", exporterArgs.AutoDiscovery.DatabaseAllowlist,
		)
	}

	topLevelDatabases := database_observability.MergeExclusions(
		collector.AlwaysExcludedDatabases(),
		database_observability.EffectiveExclusions(defaultExcludedDatabases(), c.args.ExcludeDatabases, c.args.IncludeDatabases, false),
	)
	if !database_observability.SameExclusions(topLevelDatabases, exporterArgs.AutoDiscovery.DatabaseDenylist) {
		c.opts.Logger.Warn(
			"exclude_databases and prometheus_exporter autodiscovery database_denylist differ; prefer setting top-level exclude_databases only",
			"exclude_databases", topLevelDatabases,
			"autodiscovery_database_denylist", exporterArgs.AutoDiscovery.DatabaseDenylist,
		)
	}

	statStatementsEnabled := !exporterArgs.DisableDefaultMetrics && slices.Contains(exporterArgs.EnabledCollectors, "stat_statements")
	if !statStatementsEnabled || exporterArgs.StatStatementFlags == nil {
		return
	}

	if !database_observability.SameExclusions(topLevelDatabases, exporterArgs.StatStatementFlags.ExcludeDatabases) {
		c.opts.Logger.Warn(
			"exclude_databases and prometheus_exporter stat_statements exclude_databases differ; prefer setting top-level exclude_databases only",
			"exclude_databases", topLevelDatabases,
			"stat_statements_exclude_databases", exporterArgs.StatStatementFlags.ExcludeDatabases,
		)
	}

	topLevelUsers := database_observability.EffectiveExclusions(defaultExcludedUsers(), c.args.ExcludeUsers, c.args.IncludeUsers, false)
	if !database_observability.SameExclusions(topLevelUsers, exporterArgs.StatStatementFlags.ExcludeUsers) {
		c.opts.Logger.Warn(
			"exclude_users and prometheus_exporter stat_statements exclude_users differ; prefer setting top-level exclude_users only",
			"exclude_users", topLevelUsers,
			"stat_statements_exclude_users", exporterArgs.StatStatementFlags.ExcludeUsers,
		)
	}
}

// buildInstances constructs, but doesn't connect, one dbInstance per config.
func (c *Component) buildInstances(cfgs []databaseConfig) ([]*dbInstance, error) {
	instances := make([]*dbInstance, 0, len(cfgs))
	for _, cfg := range cfgs {
		inst, err := newDBInstance(c.opts, cfg)
		if err != nil {
			return nil, err
		}
		instances = append(instances, inst)
	}
	return instances, nil
}

// replaceInstances stops the running instances, publishes the new ones,
// connects them, and re-exports the component state. Must be called with
// c.mut locked.
func (c *Component) replaceInstances(instances []*dbInstance) {
	c.stopInstances(c.loadInstances())
	c.storeInstances(instances)

	for _, inst := range instances {
		if err := c.connectAndStartCollectors(context.Background(), inst); err != nil {
			c.reportInstanceError(inst, "failed to connect", err)
			continue
		}
		inst.healthErr.Store("")
	}

	c.exportState()
}

// ownedDatabases returns the subset of configs this node is responsible for
// collecting. With clustering disabled, either on the component or for the
// whole cluster service, all databases are owned locally. While the cluster
// isn't ready to admit traffic, no databases are owned, so that nodes don't
// collect duplicates while the cluster is still forming.
//
// Ownership lookup errors fail closed. A single-owner lookup only errors while
// no peer is a participant, which is every node's state during a new cluster's
// initial load; failing open would make each node connect to every database.
// reconcileCluster picks the databases up once the node becomes a participant.
func (c *Component) ownedDatabases(cfgs []databaseConfig, clusteringEnabled bool) []databaseConfig {
	if !clusteringEnabled || !c.cluster.Enabled() {
		return cfgs
	}
	if !c.cluster.Ready() {
		c.opts.Logger.Info("cluster is not ready to admit traffic, not collecting from any database")
		return nil
	}

	var lookupErr error
	owned := make([]databaseConfig, 0, len(cfgs))
	for _, cfg := range cfgs {
		key, err := instanceKey(string(cfg.dsn))
		if err != nil {
			// There's no key to look an owner up with. Keep the database so that
			// building its instance reports the DSN error.
			owned = append(owned, cfg)
			continue
		}
		peers, err := c.cluster.Lookup(shard.StringKey(key), 1, shard.OpReadWrite)
		if err != nil {
			lookupErr = err
			continue
		}
		if len(peers) > 0 && peers[0].Self {
			owned = append(owned, cfg)
		}
	}
	if lookupErr != nil {
		c.opts.Logger.Warn("failed to look up database owners in the cluster, not collecting from the affected databases", "err", lookupErr)
	}
	return owned
}

// NotifyClusterChange implements cluster.Component. It must never block: the
// cluster service notifies components sequentially, and reconciliation may be
// waiting on the component lock while it's held across database connects.
func (c *Component) NotifyClusterChange() {
	select {
	case c.clusterChanged <- struct{}{}:
	default:
	}
}

// reconcileCluster recomputes database ownership and moves only the databases
// whose ownership changed: instances this node no longer owns are stopped,
// newly owned databases are built and connected, and unmoved instances keep
// running untouched.
func (c *Component) reconcileCluster() {
	c.mut.Lock()
	defer c.mut.Unlock()

	if !c.args.Clustering.Enabled {
		return
	}

	owned := c.ownedDatabases(c.args.databaseConfigs(), true)

	running := c.loadInstances()
	runningByKey := make(map[string]*dbInstance, len(running))
	for _, inst := range running {
		runningByKey[inst.instanceKey] = inst
	}

	ownedKeys := make(map[string]struct{}, len(owned))
	var gainedCfgs []databaseConfig
	for _, cfg := range owned {
		key, err := instanceKey(string(cfg.dsn))
		if err != nil {
			// Validate guarantees the DSN parses.
			continue
		}
		ownedKeys[key] = struct{}{}
		if _, ok := runningByKey[key]; !ok {
			gainedCfgs = append(gainedCfgs, cfg)
		}
	}

	var lost []*dbInstance
	for _, inst := range running {
		if _, ok := ownedKeys[inst.instanceKey]; !ok {
			lost = append(lost, inst)
		}
	}

	if len(gainedCfgs) == 0 && len(lost) == 0 {
		return
	}

	builtByKey := make(map[string]*dbInstance, len(gainedCfgs))
	for _, cfg := range gainedCfgs {
		inst, err := newDBInstance(c.opts, cfg)
		if err != nil {
			// The running set still differs from the owned set, so the
			// periodic reconcile retries this database.
			c.opts.Logger.Error("failed to build database instance after cluster change", "database", cfg.name, "err", err)
			continue
		}
		builtByKey[inst.instanceKey] = inst
	}

	// Assemble the new instance set in config order, matching Update.
	instances := make([]*dbInstance, 0, len(owned))
	var gained []*dbInstance
	for _, cfg := range owned {
		key, err := instanceKey(string(cfg.dsn))
		if err != nil {
			continue
		}
		if inst, ok := runningByKey[key]; ok {
			instances = append(instances, inst)
		} else if inst, ok := builtByKey[key]; ok {
			instances = append(instances, inst)
			gained = append(gained, inst)
		}
	}

	c.stopInstances(lost)
	c.storeInstances(instances)

	for _, inst := range gained {
		if err := c.connectAndStartCollectors(context.Background(), inst); err != nil {
			c.reportInstanceError(inst, "failed to connect", err)
			continue
		}
		inst.healthErr.Store("")
	}

	c.exportState()
}

func enableOrDisableCollectors(a Arguments) map[string]bool {
	// configurable collectors and their default enabled/disabled value
	collectors := map[string]bool{
		collector.QueryDetailsCollector:  true,
		collector.QuerySamplesCollector:  true,
		collector.SchemaDetailsCollector: true,
		collector.ExplainPlanCollector:   true,
		collector.TableStatsCollector:    false,
		collector.IndexStatsCollector:    false,
	}

	for _, disabled := range a.DisableCollectors {
		if _, ok := collectors[disabled]; ok {
			collectors[disabled] = false
		}
	}
	for _, enabled := range a.EnableCollectors {
		if _, ok := collectors[enabled]; ok {
			collectors[enabled] = true
		}
	}

	return collectors
}

// startCollectors attempts to start all of the enabled collectors for a database instance.
// If one or more collectors fail to start, their errors are reported.
func (c *Component) startCollectors(inst *dbInstance, systemID string, engineVersion string, cloudProviderInfo *database_observability.CloudProvider, effectiveExcludeUsers []string) error {
	var startErrors []string

	logStartError := func(collectorName, action string, err error) {
		errorString := fmt.Sprintf("failed to %s %s collector: %+v", action, collectorName, err)
		c.opts.Logger.Error(errorString)
		startErrors = append(startErrors, errorString)
	}

	entryHandler := addLokiLabels(loki.NewEntryHandler(c.handler.Chan(), func() {}), inst.instanceKey, systemID, inst.cfg.rules)

	excludeDatabases := database_observability.EffectiveExclusions(defaultExcludedDatabases(), c.args.ExcludeDatabases, c.args.IncludeDatabases, false)
	includeDatabases := database_observability.MergeExclusions(c.args.IncludeDatabases)
	excludeUsers := database_observability.EffectiveExclusions(defaultExcludedUsers(), c.args.ExcludeUsers, c.args.IncludeUsers, false)
	includeUsers := database_observability.MergeExclusions(c.args.IncludeUsers)

	var tableRegistry *collector.TableRegistry
	collectors := enableOrDisableCollectors(c.args)

	if collectors[collector.SchemaDetailsCollector] {
		if c.args.SchemaDetailsArguments.CacheEnabled != nil {
			c.opts.Logger.Warn("schema_details.cache_enabled is set, but the cache is deprecated and will be removed in a future version")
		}
		if c.args.SchemaDetailsArguments.CacheSize != nil {
			c.opts.Logger.Warn("schema_details.cache_size is set, but the cache is deprecated and will be removed in a future version")
		}
		if c.args.SchemaDetailsArguments.CacheTTL != nil {
			c.opts.Logger.Warn("schema_details.cache_ttl is set, but the cache is deprecated and will be removed in a future version")
		}

		stCollector, err := collector.NewSchemaDetails(collector.SchemaDetailsArguments{
			DB:               inst.dbConnection,
			DSN:              string(inst.cfg.dsn),
			CollectInterval:  c.args.SchemaDetailsArguments.CollectInterval,
			ExcludeDatabases: excludeDatabases,
			IncludeDatabases: includeDatabases,
			EntryHandler:     entryHandler,
			Logger:           c.opts.Logger,
		})
		if err != nil {
			logStartError(collector.SchemaDetailsCollector, "create", err)
		}
		tableRegistry = stCollector.GetTableRegistry()
		if err := stCollector.Start(context.Background()); err != nil {
			logStartError(collector.SchemaDetailsCollector, "start", err)
		}
		inst.collectors = append(inst.collectors, stCollector)
	}

	if collectors[collector.QueryDetailsCollector] {
		qCollector, err := collector.NewQueryDetails(collector.QueryDetailsArguments{
			DB:                        inst.dbConnection,
			CollectInterval:           c.args.QueryDetailsArguments.CollectInterval,
			StatementsLimit:           c.args.QueryDetailsArguments.StatementsLimit,
			ExcludeDatabases:          excludeDatabases,
			IncludeDatabases:          includeDatabases,
			ExcludeUsers:              effectiveExcludeUsers,
			IncludeUsers:              includeUsers,
			EntryHandler:              entryHandler,
			TableRegistry:             tableRegistry,
			EnableErrorLogsProcessing: c.args.Logs.EnableErrorLogsProcessing,
			Logger:                    c.opts.Logger,
		})
		if err != nil {
			logStartError(collector.QueryDetailsCollector, "create", err)
		}
		if err := qCollector.Start(context.Background()); err != nil {
			logStartError(collector.QueryDetailsCollector, "start", err)
		}
		inst.collectors = append(inst.collectors, qCollector)
	}

	if collectors[collector.QuerySamplesCollector] {
		// For backward compatibility, give precedence to query_samples.exclude_current_user
		// setting over the top-level exclude_current_user: when set, preserve today's behavior;
		// when unset, inherit the top-level cascade.
		qsExcludeUsers := effectiveExcludeUsers
		qsExcludeCurrentUser := false
		if localExcludeCurrentUser := c.args.QuerySampleArguments.ExcludeCurrentUser; localExcludeCurrentUser != nil {
			c.opts.Logger.Warn("query_samples.exclude_current_user is deprecated; use the top-level exclude_current_user setting instead")
			qsExcludeUsers = excludeUsers
			qsExcludeCurrentUser = *localExcludeCurrentUser
		}

		aCollector, err := collector.NewQuerySamples(collector.QuerySamplesArguments{
			DB:                            inst.dbConnection,
			CollectInterval:               c.args.QuerySampleArguments.CollectInterval,
			ExcludeDatabases:              excludeDatabases,
			IncludeDatabases:              includeDatabases,
			ExcludeUsers:                  qsExcludeUsers,
			IncludeUsers:                  includeUsers,
			EntryHandler:                  entryHandler,
			Logger:                        c.opts.Logger,
			DisableQueryRedaction:         c.args.QuerySampleArguments.DisableQueryRedaction,
			ExcludeCurrentUser:            qsExcludeCurrentUser,
			EnablePreClassifiedWaitEvents: c.args.QuerySampleArguments.EnablePreClassifiedWaitEvents,
		})
		if err != nil {
			logStartError(collector.QuerySamplesCollector, "create", err)
		}
		if err := aCollector.Start(context.Background()); err != nil {
			logStartError(collector.QuerySamplesCollector, "start", err)
		}
		inst.collectors = append(inst.collectors, aCollector)
	}

	// Connection Info collector is always enabled
	ciCollector, err := collector.NewConnectionInfo(collector.ConnectionInfoArguments{
		DSN:           string(inst.cfg.dsn),
		Registry:      inst.registry,
		EngineVersion: engineVersion,
		CloudProvider: cloudProviderInfo,
		DB:            inst.dbConnection,
	})
	if err != nil {
		logStartError(collector.ConnectionInfoName, "create", err)
	}
	if err := ciCollector.Start(context.Background()); err != nil {
		logStartError(collector.ConnectionInfoName, "start", err)
	}

	inst.collectors = append(inst.collectors, ciCollector)

	if collectors[collector.ExplainPlanCollector] {
		epCollector, err := collector.NewExplainPlan(collector.ExplainPlansArguments{
			DB:               inst.dbConnection,
			DSN:              string(inst.cfg.dsn),
			ScrapeInterval:   c.args.ExplainPlansArguments.CollectInterval,
			PerScrapeRatio:   c.args.ExplainPlansArguments.PerCollectRatio,
			LogVerbosePlans:  c.args.ExplainPlansArguments.LogVerbosePlans,
			ExcludeDatabases: excludeDatabases,
			IncludeDatabases: includeDatabases,
			ExcludeUsers:     effectiveExcludeUsers,
			IncludeUsers:     includeUsers,
			Logger:           c.opts.Logger,
			DBVersion:        engineVersion,
			EntryHandler:     entryHandler,
			TableRegistry:    tableRegistry,
		})
		if err != nil {
			logStartError(collector.ExplainPlanCollector, "create", err)
		}
		if err := epCollector.Start(context.Background()); err != nil {
			logStartError(collector.ExplainPlanCollector, "start", err)
		}
		inst.collectors = append(inst.collectors, epCollector)
	}

	if collectors[collector.TableStatsCollector] {
		tsCollector, err := collector.NewTableStats(collector.TableStatsArguments{
			DB:               inst.dbConnection,
			DSN:              string(inst.cfg.dsn),
			ExcludeDatabases: excludeDatabases,
			IncludeDatabases: includeDatabases,
			Registry:         inst.registry,
			Logger:           c.opts.Logger,
		})
		if err != nil {
			logStartError(collector.TableStatsCollector, "create", err)
		} else {
			if err := tsCollector.Start(context.Background()); err != nil {
				logStartError(collector.TableStatsCollector, "start", err)
			}
			inst.collectors = append(inst.collectors, tsCollector)
		}
	}

	if collectors[collector.IndexStatsCollector] {
		isCollector, err := collector.NewIndexStats(collector.IndexStatsArguments{
			DB:               inst.dbConnection,
			DSN:              string(inst.cfg.dsn),
			ExcludeDatabases: excludeDatabases,
			IncludeDatabases: includeDatabases,
			Registry:         inst.registry,
			Logger:           c.opts.Logger,
		})
		if err != nil {
			logStartError(collector.IndexStatsCollector, "create", err)
		} else {
			if err := isCollector.Start(context.Background()); err != nil {
				logStartError(collector.IndexStatsCollector, "start", err)
			}
			inst.collectors = append(inst.collectors, isCollector)
		}
	}

	// HealthCheck collector is always enabled
	hcCollector, err := collector.NewHealthCheck(collector.HealthCheckArguments{
		DB:               inst.dbConnection,
		CollectInterval:  c.args.HealthCheckArguments.CollectInterval,
		ExcludeDatabases: excludeDatabases,
		IncludeDatabases: includeDatabases,
		ExcludeUsers:     effectiveExcludeUsers,
		IncludeUsers:     includeUsers,
		EntryHandler:     entryHandler,
		Logger:           c.opts.Logger,
	})
	if err != nil {
		logStartError(collector.HealthCheckCollector, "create", err)
	} else {
		if err := hcCollector.Start(context.Background()); err != nil {
			logStartError(collector.HealthCheckCollector, "start", err)
		}
		inst.collectors = append(inst.collectors, hcCollector)
	}

	// Logs collector is always enabled
	logsCollector, err := collector.NewLogs(collector.LogsArguments{
		Receiver:                  inst.logsReceiver,
		EntryHandler:              entryHandler,
		Logger:                    c.opts.Logger,
		Registry:                  inst.registry,
		ExcludeDatabases:          excludeDatabases,
		IncludeDatabases:          includeDatabases,
		ExcludeUsers:              effectiveExcludeUsers,
		IncludeUsers:              includeUsers,
		EnableErrorLogsProcessing: c.args.Logs.EnableErrorLogsProcessing,
		DB:                        inst.dbConnection,
	})
	if err != nil {
		logStartError(collector.LogsCollector, "create", err)
	} else {
		if err := logsCollector.Start(context.Background()); err != nil {
			logStartError(collector.LogsCollector, "start", err)
		} else if pump := c.logsReceivers[inst.cfg.name]; pump != nil {
			// The logs collector is now draining the instance receiver: start
			// forwarding the exported receiver's entries into it.
			pump.setTarget(inst.logsReceiver)
		}
		inst.collectors = append(inst.collectors, logsCollector)
	}

	if len(startErrors) > 0 {
		return fmt.Errorf("failed to start some collectors: %s", strings.Join(startErrors, ", "))
	}

	return nil
}

func (c *Component) Handler() http.Handler {
	if mux := c.handlerMux.Load(); mux != nil {
		return mux
	}
	return http.NewServeMux()
}

func (c *Component) CurrentHealth() component.Health {
	var healthErrs []string
	for _, inst := range c.loadInstances() {
		if err := inst.healthErr.Load(); err != "" {
			healthErrs = append(healthErrs, err)
		}
	}
	if len(healthErrs) > 0 {
		return component.Health{
			Health:     component.HealthTypeUnhealthy,
			Message:    strings.Join(healthErrs, "; "),
			UpdateTime: time.Now(),
		}
	}

	var unhealthyCollectors []string

	c.mut.RLock()
	clusteringEnabled := c.args.Clustering.Enabled
	for _, inst := range c.loadInstances() {
		for _, collector := range inst.collectors {
			if collector.Stopped() {
				name := collector.Name()
				if inst.cfg.name != "" {
					name = inst.cfg.name + "/" + name
				}
				unhealthyCollectors = append(unhealthyCollectors, name)
			}
		}
	}
	c.mut.RUnlock()

	if len(unhealthyCollectors) > 0 {
		return component.Health{
			Health:     component.HealthTypeUnhealthy,
			Message:    "One or more collectors are unhealthy: [" + strings.Join(unhealthyCollectors, ", ") + "]",
			UpdateTime: time.Now(),
		}
	}

	if clusteringEnabled && len(c.loadInstances()) == 0 {
		return component.Health{
			Health:     component.HealthTypeHealthy,
			Message:    "clustering is enabled and no databases are currently owned by this node",
			UpdateTime: time.Now(),
		}
	}

	return component.Health{
		Health:     component.HealthTypeHealthy,
		Message:    "All collectors are healthy",
		UpdateTime: time.Now(),
	}
}

func addLokiLabels(entryHandler loki.EntryHandler, instanceKey string, systemID string, rules []*relabel.Config) loki.EntryHandler {
	// One middleware adds the labels and applies the per-database rules, in
	// that order, so the rules can read these labels as source_labels.
	entryHandler = database_observability.AddLabelsAndRelabelMiddleware(model.LabelSet{
		"job":       database_observability.JobName,
		"instance":  model.LabelValue(instanceKey),
		"server_id": model.LabelValue(systemID),
		"engine":    model.LabelValue(collector.EngineName),
	}, rules).Wrap(entryHandler)

	return entryHandler
}
