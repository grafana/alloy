package collector

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	ExplainPlansCollector = "explain_plans"
)

type ExplainPlansArguments struct {
	DB                 *sql.DB
	CollectInterval    time.Duration
	QueryTimeout       time.Duration
	ExcludeCurrentUser bool
	// Tracker is query_metrics's tracked query_hash set. This is nil when
	// query_metrics is disabled, in which case explain_plans has no bounded
	// candidate set to work from and no-ops every cycle, mirroring
	// query_details's existing dependency on the same tracker.
	Tracker           QueryTracker
	DiscoverDatabases bool
	ExcludeDatabases  []string
	IncludeDatabases  []string
	EntryHandler      loki.EntryHandler

	Logger *slog.Logger
}

type ExplainPlans struct {
	collectInterval    time.Duration
	queryTimeout       time.Duration
	excludeCurrentUser bool
	tracker            QueryTracker
	databases          *queryStoreDatabases
	entryHandler       loki.EntryHandler

	// lastEmittedAt/lastEmittedHash gate emission: a plan is only logged again
	// once its structural hash changes, or once EmitInterval has elapsed since
	// the last emission - whichever comes first. This bounds volume without
	// ever going longer than EmitInterval without a fresh line for the UI to
	// pick up.
	lastEmittedAt   map[queryMetricsKey]time.Time
	lastEmittedHash map[queryMetricsKey]string

	// now allows overriding time.Now() in tests.
	now func() time.Time

	logger  *slog.Logger
	running *atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func NewExplainPlans(args ExplainPlansArguments) (*ExplainPlans, error) {
	logger := args.Logger.With("collector", ExplainPlansCollector)
	queryTimeout := queryTimeoutOrDefault(args.QueryTimeout)
	return &ExplainPlans{
		collectInterval:    args.CollectInterval,
		queryTimeout:       queryTimeout,
		excludeCurrentUser: args.ExcludeCurrentUser,
		tracker:            args.Tracker,
		databases: newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:               args.DB,
			QueryTimeout:     queryTimeout,
			Discover:         args.DiscoverDatabases,
			ExcludeDatabases: args.ExcludeDatabases,
			IncludeDatabases: args.IncludeDatabases,
			Logger:           logger,
		}),
		entryHandler:    args.EntryHandler,
		lastEmittedAt:   map[queryMetricsKey]time.Time{},
		lastEmittedHash: map[queryMetricsKey]string{},
		now:             time.Now,
		logger:          logger,
		running:         atomic.NewBool(false),
	}, nil
}

func (c *ExplainPlans) Name() string {
	return ExplainPlansCollector
}

func (c *ExplainPlans) Start(ctx context.Context) error {
	c.logger.Debug("collector started")

	c.running.Store(true)
	ctx, cancel := context.WithCancel(ctx)
	c.ctx = ctx
	c.cancel = cancel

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

func (c *ExplainPlans) Stopped() bool {
	return !c.running.Load()
}

func (c *ExplainPlans) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
}

func (c *ExplainPlans) collect(ctx context.Context) error {
	if c.tracker == nil {
		c.logger.Error("no query tracker available, skipping collection")
		return nil
	}

	// seen collects every (database, query_hash) handled this cycle, and read
	// the databases whose plans were read completely this cycle.
	seen := map[queryMetricsKey]struct{}{}
	read := map[string]struct{}{}
	_, err := c.databases.forEach(ctx, trackedDatabases(c.tracker), func(ctx context.Context, q queryer, target queryStoreTarget) error {
		if err := c.collectDatabase(ctx, q, target, seen); err != nil {
			return err
		}
		read[target.database] = struct{}{}
		return nil
	})

	c.pruneStale(read, seen)
	return err
}

// collectDatabase emits the plans of the tracked queries of the database
// selected on q, adding every query it handles to seen.
func (c *ExplainPlans) collectDatabase(ctx context.Context, q queryer, target queryStoreTarget, seen map[queryMetricsKey]struct{}) error {
	database := target.database

	hashes := c.tracker.GetQueryHashes(database)
	if len(hashes) == 0 {
		// query_metrics is enabled but nothing is tracked yet: emit nothing.
		return nil
	}

	build := buildExplainPlansStatement
	if target.mode == queryStoreModePlanCache {
		build = buildPlanCacheExplainPlansStatement
	}
	query, args, err := build(hashes, c.excludeCurrentUser)
	if err != nil {
		return err
	}

	now := c.now()
	found := map[string]struct{}{}

	err = withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		rs, err := q.QueryContext(queryCtx, query, args...)
		if err != nil {
			return fmt.Errorf("failed to fetch explain plans: %w", err)
		}
		defer rs.Close()

		for rs.Next() {
			var hashBytes []byte
			var planXML []byte
			if err := rs.Scan(&hashBytes, &planXML); err != nil {
				c.logger.Error("failed to scan explain plan row", "err", err)
				continue
			}

			queryHash, err := formatQueryHash(hashBytes)
			if err != nil {
				c.logger.Error("failed to format query hash", "err", err)
				continue
			}

			found[queryHash] = struct{}{}
			key := queryMetricsKey{database: database, queryHash: queryHash}
			seen[key] = struct{}{}

			c.processPlan(now, key, queryHash, database, planXML)
		}
		if err := rs.Err(); err != nil {
			return fmt.Errorf("failed to iterate over explain plan rows: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	// Tracked hashes with no captured plan yet still get a gated skip
	// emission, so the UI's "no explain plan available" reflects Query Store
	// not having a plan yet rather than looking like a silent gap.
	missingPlanReason := "no captured plan for this query in Query Store"
	if target.mode == queryStoreModePlanCache {
		missingPlanReason = "no cached plan for this query in the plan cache"
	}
	for _, hash := range hashes {
		if _, ok := found[hash]; ok {
			continue
		}
		key := queryMetricsKey{database: database, queryHash: hash}
		seen[key] = struct{}{}
		c.maybeEmitSkip(now, key, hash, database, missingPlanReason)
	}
	return nil
}

func (c *ExplainPlans) processPlan(now time.Time, key queryMetricsKey, queryHash, database string, planXML []byte) {
	planNode, err := newExplainPlanOutputFromShowPlanXML(planXML)
	if err != nil {
		if c.maybeEmitSkip(now, key, queryHash, database, fmt.Sprintf("failed to parse showplan xml: %s", err.Error())) {
			c.logger.Error("failed to parse showplan xml", "query_hash", queryHash, "err", err)
		}
		return
	}

	hash, err := structuralHash(*planNode)
	if err != nil {
		// Skip this cycle entirely rather than recording a sentinel hash: a
		// bogus value here would either wrongly look "unchanged" against the
		// last real hash (suppressing a genuine change) or, if this recurs
		// intermittently, keep looking "changed" against it (defeating the
		// gate the same way grafana-dbo11y-app#3409 did). Leaving state
		// untouched means the next successful cycle still compares against
		// the last known-good hash.
		c.logger.Error("failed to compute structural hash for explain plan, skipping this cycle", "query_hash", queryHash, "err", err)
		return
	}
	if !c.shouldEmit(key, hash, now) {
		return
	}

	c.logger.Debug("db native explain plan", "query_hash", queryHash,
		"db_native_explain_plan", base64.StdEncoding.EncodeToString(redactNativeShowPlanXML(planXML)))

	c.emit(database, queryHash, now, database_observability.ExplainProcessingResultSuccess, "", planNode)
	c.recordEmission(key, hash, now)
}

func (c *ExplainPlans) maybeEmitSkip(now time.Time, key queryMetricsKey, queryHash, database, reason string) bool {
	skipHash := "skip:" + reason
	if !c.shouldEmit(key, skipHash, now) {
		return false
	}
	c.emit(database, queryHash, now, database_observability.ExplainProcessingResultSkipped, reason, nil)
	c.recordEmission(key, skipHash, now)
	return true
}

// shouldEmit gates emission on either the plan having changed since the last
// emission, or EmitInterval having elapsed - whichever comes first. This
// intentionally checks for a changed plan every collect_interval (poll cost
// is a cheap system-view read, not a live compile) while never emitting more
// often than that unless the plan actually changed, avoiding the unbounded
// per-poll re-emission that caused grafana-dbo11y-app#3409 for mysql/postgres.
func (c *ExplainPlans) shouldEmit(key queryMetricsKey, hash string, now time.Time) bool {
	prevHash, hasPrevHash := c.lastEmittedHash[key]
	prevTime, hasPrevTime := c.lastEmittedAt[key]
	if !hasPrevHash || !hasPrevTime {
		return true
	}
	if hash != prevHash {
		return true
	}
	return now.Sub(prevTime) >= database_observability.EmitInterval
}

func (c *ExplainPlans) recordEmission(key queryMetricsKey, hash string, now time.Time) {
	if c.lastEmittedAt == nil {
		c.lastEmittedAt = map[queryMetricsKey]time.Time{}
	}
	if c.lastEmittedHash == nil {
		c.lastEmittedHash = map[queryMetricsKey]string{}
	}
	c.lastEmittedAt[key] = now
	c.lastEmittedHash[key] = hash
}

// pruneStale drops gate state for keys that were not observed this cycle,
// i.e. hashes query_metrics is no longer tracking.
func (c *ExplainPlans) pruneStale(read map[string]struct{}, seen map[queryMetricsKey]struct{}) {
	for _, key := range staleQueryKeys(c.lastEmittedAt, c.tracker, read, seen) {
		delete(c.lastEmittedAt, key)
		delete(c.lastEmittedHash, key)
	}
}

func (c *ExplainPlans) emit(
	database, queryHash string,
	now time.Time,
	result database_observability.ExplainProcessingResult,
	reason string,
	plan *database_observability.ExplainPlanNode,
) {

	output := &database_observability.ExplainPlanOutput{
		Metadata: database_observability.ExplainPlanMetadataInfo{
			QueryIdentifier:        queryHash,
			GeneratedAt:            now.Format(time.RFC3339),
			ProcessingResult:       result,
			ProcessingResultReason: reason,
		},
	}
	if plan != nil {
		output.Plan = *plan
	}

	explainPlanOutputJSON, err := json.Marshal(output)
	if err != nil {
		c.logger.Error("failed to marshal explain plan output", "err", err)
		return
	}

	logMessage := fmt.Sprintf(
		`database=%q query_hash=%q explain_plan_output=%q`,
		database,
		queryHash,
		base64.StdEncoding.EncodeToString(explainPlanOutputJSON),
	)

	c.entryHandler.Chan() <- database_observability.BuildLokiEntry(
		logging.LevelInfo,
		database_observability.OP_EXPLAIN_PLAN_OUTPUT,
		logMessage,
	)
}

// structuralHash hashes the plan tree with EstimatedRows/EstimatedCost
// excluded, since those optimizer estimates jitter between polls even when
// the plan shape is unchanged (see grafana-dbo11y-app#3409). The error is the
// caller's signal to skip this cycle for this query rather than record a
// hash that isn't a genuine reflection of the plan's content.
func structuralHash(node database_observability.ExplainPlanNode) (string, error) {
	b, err := json.Marshal(stripVolatileFields(node))
	if err != nil {
		return "", fmt.Errorf("failed to marshal plan for hashing: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func stripVolatileFields(node database_observability.ExplainPlanNode) database_observability.ExplainPlanNode {
	node.Details.EstimatedRows = 0
	node.Details.EstimatedCost = nil
	if len(node.Children) > 0 {
		children := make([]database_observability.ExplainPlanNode, len(node.Children))
		for i, child := range node.Children {
			children[i] = stripVolatileFields(child)
		}
		node.Children = children
	}
	return node
}

// buildExplainPlansStatement returns the Query Store hash-resolution statement
// plus its named parameters, binding each 16-char hex hash back to its binary(8) form.
func buildExplainPlansStatement(hashes []string, excludeCurrentUser bool) (string, []any, error) {
	return buildTrackedHashesStatement(selectExplainPlansTemplate, hashes, excludeCurrentUser)
}

// buildPlanCacheExplainPlansStatement returns the plan cache hash-resolution
// statement plus its named parameters, for read-only replicas.
func buildPlanCacheExplainPlansStatement(hashes []string, excludeCurrentUser bool) (string, []any, error) {
	return buildTrackedHashesStatement(selectPlanCacheExplainPlansTemplate, hashes, excludeCurrentUser)
}
