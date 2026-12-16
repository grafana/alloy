package collector

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/atomic"
)

const QueryMetricsCollector = "query_metrics"

type QueryMetricsArguments struct {
	DB              *sql.DB
	Registry        *prometheus.Registry
	CollectInterval time.Duration
	QueryTimeout    time.Duration
	// Limit is the number of queries tracked across every database read.
	Limit              int
	Lookback           time.Duration
	ExcludeCurrentUser bool
	DiscoverDatabases  bool
	ExcludeDatabases   []string
	IncludeDatabases   []string
	Logger             *slog.Logger
}

type QueryMetrics struct {
	db                 *sql.DB
	registry           *prometheus.Registry
	queryTimeout       time.Duration
	collectInterval    time.Duration
	limit              int
	lookback           time.Duration
	excludeCurrentUser bool
	databases          *queryStoreDatabases
	logger             *slog.Logger

	executionsMetric *prometheus.CounterVec
	errorsMetric     *prometheus.CounterVec
	durationMetric   *prometheus.CounterVec
	metrics          []prometheus.Collector
	registered       bool
	state            *queryMetricsState

	// lastOrigins holds where the previous successful preflight of each
	// database read totals from. Only the collect goroutine and Stop, after
	// that goroutine has exited, access it.
	lastOrigins map[string]queryMetricsOrigin

	running *atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func NewQueryMetrics(args QueryMetricsArguments) (*QueryMetrics, error) {
	labels := []string{"database", "query_hash"}
	executionsMetric := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "database_observability",
		Name:      "query_executions_total",
		Help:      "The count of query executions by query_hash.",
	}, labels)
	errorsMetric := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "database_observability",
		Name:      "query_errors_total",
		Help:      "The count of failed query executions by query_hash.",
	}, labels)
	durationMetric := prometheus.NewCounterVec(prometheus.CounterOpts{
		Namespace: "database_observability",
		Name:      "query_duration_seconds_total",
		Help:      "The total query execution duration in seconds by query_hash.",
	}, labels)

	ttl := args.Lookback
	if floor := 5 * args.CollectInterval; floor > ttl {
		ttl = floor
	}

	logger := args.Logger.With("collector", QueryMetricsCollector)
	queryTimeout := queryTimeoutOrDefault(args.QueryTimeout)
	return &QueryMetrics{
		db:                 args.DB,
		registry:           args.Registry,
		collectInterval:    args.CollectInterval,
		queryTimeout:       queryTimeout,
		limit:              args.Limit,
		lookback:           args.Lookback,
		excludeCurrentUser: args.ExcludeCurrentUser,
		databases: newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:               args.DB,
			QueryTimeout:     queryTimeout,
			Discover:         args.DiscoverDatabases,
			ExcludeDatabases: args.ExcludeDatabases,
			IncludeDatabases: args.IncludeDatabases,
			Logger:           logger,
		}),
		logger:           logger,
		executionsMetric: executionsMetric,
		errorsMetric:     errorsMetric,
		durationMetric:   durationMetric,
		metrics:          []prometheus.Collector{executionsMetric, errorsMetric, durationMetric},
		state:            newQueryMetricsState(executionsMetric, errorsMetric, durationMetric, ttl),
		lastOrigins:      map[string]queryMetricsOrigin{},
		running:          atomic.NewBool(false),
	}, nil
}

func (c *QueryMetrics) Name() string {
	return QueryMetricsCollector
}

// Tracker exposes the collector's query-tracking state so other collectors
// (e.g. query_details) can restrict their work to the query_hashes that are
// currently tracked here. The returned value is safe for concurrent use and
// remains valid across collector restarts.
func (c *QueryMetrics) Tracker() QuerySampleTracker {
	return c.state
}

func (c *QueryMetrics) Start(ctx context.Context) error {
	c.logger.Debug("collector started")

	var registered []prometheus.Collector
	for _, m := range c.metrics {
		if err := c.registry.Register(m); err != nil {
			for _, done := range registered {
				c.registry.Unregister(done)
			}
			return fmt.Errorf("failed to register query metrics: %w", err)
		}
		registered = append(registered, m)
	}
	c.registered = true

	c.running.Store(true)
	c.ctx, c.cancel = context.WithCancel(ctx)

	c.wg.Go(func() {
		defer c.running.Store(false)

		ticker := time.NewTicker(c.collectInterval)
		defer ticker.Stop()

		for {
			if err := c.collect(c.ctx); err != nil {
				c.logger.Error("collector error", "err", err)
			}

			select {
			case <-c.ctx.Done():
				return
			case <-ticker.C:
				// continue loop
			}
		}
	})

	return nil
}

func (c *QueryMetrics) Stopped() bool {
	return !c.running.Load()
}

func (c *QueryMetrics) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
	if c.registered {
		for _, m := range c.metrics {
			c.registry.Unregister(m)
		}
		c.registered = false
	}
	c.state.reset()
	clear(c.lastOrigins)
}

func (c *QueryMetrics) collect(ctx context.Context) error {
	var (
		sources          []queryMetricSource
		read             bool
		planCacheTargets []queryStoreTarget
	)
	listed, err := c.databases.forEach(ctx, nil, func(ctx context.Context, q queryer, target queryStoreTarget) error {
		c.logSourceChange(target.database, queryMetricsOriginOf(target))

		// The plan cache is server-wide, so its databases are read together
		// once every database has been visited.
		if target.mode == queryStoreModePlanCache {
			planCacheTargets = append(planCacheTargets, target)
			return nil
		}

		query, args := c.queryMetricsStatement(target)
		databaseSources, err := c.fetchQueryStoreMetrics(ctx, q, target, query, args)
		if err != nil {
			return err
		}
		sources = append(sources, databaseSources...)
		read = true
		return nil
	})

	if len(planCacheTargets) > 0 && ctx.Err() == nil {
		planCacheSources, planCacheErr := c.fetchPlanCacheMetrics(ctx, planCacheTargets)
		switch {
		case planCacheErr == nil:
			sources = append(sources, planCacheSources...)
			read = true
		case c.databases.discover:
			c.logger.Error("failed to collect from the plan cache", "databases", targetDatabases(planCacheTargets), "err", planCacheErr)
		default:
			err = planCacheErr
		}
	}

	// update only prunes the entries not seen within the TTL, so counters and
	// baselines survive any shorter outage even when nothing was read. With
	// discovery, query_samples admits requests by the query_hashes tracked for
	// each database, so once the databases are listed the state is updated
	// even if none of them could be read: otherwise the last query_hashes seen
	// would stay admissible indefinitely. When the databases can't be listed,
	// or without discovery when the connected database can't be read, the
	// state is left untouched.
	if read || (c.databases.discover && err == nil) {
		c.state.update(selectTopQueryMetrics(sources, c.limit))
	}
	// query_samples only samples the databases of the latest successful
	// listing, so that it stops sampling a database as soon as the login loses
	// access to it, rather than once its query_hashes leave the TTL window.
	// When the databases can't be listed, the last known set is kept.
	if listed != nil {
		c.state.setAccessibleDatabases(listed)
		// Forget the source of the databases that are no longer listed, so
		// that lastOrigins stays bounded as databases come and go, and a
		// database that's listed again logs its source again.
		for database := range c.lastOrigins {
			if _, ok := listed[database]; !ok {
				delete(c.lastOrigins, database)
			}
		}
	}
	return err
}

// selectTopQueryMetrics returns the limit sources with the highest
// rankDuration, so that the limit applies to the server rather than to each
// database. Ties are broken by database, then query_hash, so the selection is
// stable across collections.
//
// The rankDuration of Query Store and plan cache sources aren't comparable:
// Query Store ranks by the duration within the lookback window, and the plan
// cache by its cached total. Both kinds only meet here on a replica that's the
// primary for some databases and a secondary for others.
func selectTopQueryMetrics(sources []queryMetricSource, limit int) []queryMetricSource {
	slices.SortFunc(sources, func(a, b queryMetricSource) int {
		if diff := cmp.Compare(b.rankDuration, a.rankDuration); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.database, b.database); diff != 0 {
			return diff
		}
		return cmp.Compare(a.queryHash, b.queryHash)
	})
	if len(sources) > limit {
		sources = sources[:limit]
	}
	return sources
}

// statementArgs returns the arguments shared by every query metrics
// statement.
func (c *QueryMetrics) statementArgs() []any {
	return []any{
		sql.Named("limit", c.limit),
		sql.Named("lookback_window", int(c.lookback/time.Second)),
		sql.Named("exclude_current_user", c.excludeCurrentUser),
		sql.Named("collector_marker", QueryMarker),
	}
}

// queryMetricsStatement returns the statement and arguments that read the
// executions recorded by the connected server's replica role from Query
// Store. On a primary whose Query Store doesn't record replica roles, every
// row is read. Where Query Store marks the queries Azure SQL runs for its own
// services, they're skipped.
func (c *QueryMetrics) queryMetricsStatement(target queryStoreTarget) (string, []any) {
	args := c.statementArgs()

	// A secondary only reports READ_CAPTURE_SECONDARY when Query Store records
	// replica roles, so the unfiltered statement is only needed on a primary.
	if target.mode == queryStoreModePrimary && !target.replicaRolesSupported {
		if target.cloudDBInternalQueriesColumnSupported {
			return selectQueryMetricsExcludingCloudDBInternal, args
		}
		return selectQueryMetrics, args
	}

	args = append(args, sql.Named("role_type", target.roleType))
	if target.cloudDBInternalQueriesColumnSupported {
		return selectRoleQueryMetricsExcludingCloudDBInternal, args
	}
	return selectRoleQueryMetrics, args
}

// queryMetricsOriginOf returns the origin of the totals read for target.
func queryMetricsOriginOf(target queryStoreTarget) queryMetricsOrigin {
	return queryMetricsOrigin{mode: target.mode, roleType: target.roleType}
}

// logSourceChange logs where a database's totals are read from on its first
// successful preflight and whenever that changes, for example after a
// failover.
func (c *QueryMetrics) logSourceChange(database string, origin queryMetricsOrigin) {
	if last, ok := c.lastOrigins[database]; ok && last == origin {
		return
	}
	c.logger.Info("query metrics source changed", "source", origin.mode.String(), "role_type", origin.roleType, "database", database)
	c.lastOrigins[database] = origin
}

func (c *QueryMetrics) fetchQueryStoreMetrics(ctx context.Context, q queryer, target queryStoreTarget, query string, args []any) ([]queryMetricSource, error) {
	var sources []queryMetricSource
	err := withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		rows, err := q.QueryContext(queryCtx, query, args...)
		if err != nil {
			return fmt.Errorf("failed to query Query Store metrics: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var row queryMetricsRow
			if err := rows.Scan(&row.hash, &row.executions, &row.errors, &row.durationMicroseconds, &row.rankDurationMicroseconds); err != nil {
				return fmt.Errorf("failed to scan Query Store metrics: %w", err)
			}

			source, err := row.source(target)
			if err != nil {
				return err
			}
			sources = append(sources, source)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("failed to read Query Store metrics: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return sources, nil
}

// fetchPlanCacheMetrics reads the totals of every database in targets from
// the server-wide plan cache, with a single statement on the connection pool.
// The limit applies to the databases read together.
func (c *QueryMetrics) fetchPlanCacheMetrics(ctx context.Context, targets []queryStoreTarget) ([]queryMetricSource, error) {
	byID := make(map[int]queryStoreTarget, len(targets))
	var databaseIDs strings.Builder
	databaseIDs.WriteString(",")
	for _, target := range targets {
		byID[target.databaseID] = target
		databaseIDs.WriteString(strconv.Itoa(target.databaseID))
		databaseIDs.WriteString(",")
	}
	args := append(c.statementArgs(), sql.Named("database_ids", databaseIDs.String()))

	var sources []queryMetricSource
	err := withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		rows, err := c.db.QueryContext(queryCtx, selectPlanCacheQueryMetrics, args...)
		if err != nil {
			return fmt.Errorf("failed to query plan cache metrics: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			var databaseID int
			var row queryMetricsRow
			if err := rows.Scan(&databaseID, &row.hash, &row.executions, &row.errors, &row.durationMicroseconds, &row.rankDurationMicroseconds); err != nil {
				return fmt.Errorf("failed to scan plan cache metrics: %w", err)
			}

			target, ok := byID[databaseID]
			if !ok {
				continue
			}
			source, err := row.source(target)
			if err != nil {
				return err
			}
			sources = append(sources, source)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("failed to read plan cache metrics: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return sources, nil
}

// queryMetricsRow holds the per-query totals a query metrics statement
// returns.
type queryMetricsRow struct {
	hash                     []byte
	executions               int64
	errors                   int64
	durationMicroseconds     float64
	rankDurationMicroseconds float64
}

// source returns the row as a source of target's database.
func (r queryMetricsRow) source(target queryStoreTarget) (queryMetricSource, error) {
	queryHash, err := formatQueryHash(r.hash)
	if err != nil {
		return queryMetricSource{}, err
	}
	return queryMetricSource{
		database:        target.database,
		queryHash:       queryHash,
		executions:      r.executions,
		errors:          r.errors,
		durationSeconds: r.durationMicroseconds / 1e6,
		rankDuration:    r.rankDurationMicroseconds,
		origin:          queryMetricsOriginOf(target),
	}, nil
}

// targetDatabases returns the databases of targets.
func targetDatabases(targets []queryStoreTarget) []string {
	databases := make([]string, 0, len(targets))
	for _, target := range targets {
		databases = append(databases, target.database)
	}
	return databases
}

// formatQueryHash formats the Query Store binary(8) query_hash as a fixed
// 16-character lowercase hex string.
func formatQueryHash(hash []byte) (string, error) {
	if len(hash) != 8 {
		return "", fmt.Errorf("invalid Query Store query hash length %d, expected 8 bytes", len(hash))
	}
	return hex.EncodeToString(hash), nil
}
