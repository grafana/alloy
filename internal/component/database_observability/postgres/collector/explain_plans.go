package collector

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DataDog/go-sqllexer"
	"github.com/blang/semver/v4"
	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	dbo11ycomponent "github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/lib/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	ExplainPlanCollector = "explain_plans"
)

const selectQueriesForExplainPlanTemplate = `
	SELECT
		d.datname,
		s.queryid,
		s.query,
		s.calls,
		%s
	FROM pg_stat_statements s
		JOIN pg_database d ON s.dbid = d.oid AND NOT d.datistemplate AND d.datallowconn
	WHERE s.queryid IS NOT NULL AND s.query IS NOT NULL
		AND d.datname NOT IN %s
		%s`

const selectExplainPlanPrefix = `EXPLAIN (FORMAT JSON) EXECUTE `

// selectDebugExplainPlanPrefix is only used when verbose plans are logged, for the extra plan
// that is logged next to the regular one. VERBOSE adds the schema of every relation and the
// columns each node outputs, SETTINGS adds the non-default settings that affect planning.
// Neither runs the query. SETTINGS needs PostgreSQL 12, like the plan_cache_mode the collector
// already sets.
const selectDebugExplainPlanPrefix = `EXPLAIN (FORMAT JSON, VERBOSE, SETTINGS) EXECUTE `

// disablePartitionPruning is run before the debug plan. Binding NULL to every parameter makes
// the executor prune all partitions of a partitioned table when it starts up, which leaves an
// empty Append node with only "Subplans Removed" in the regular plan.
const disablePartitionPruning = `SET enable_partition_pruning = off`

// discardPlans drops the cached plans of the session. The first EXECUTE of a prepared statement
// caches its generic plan, pruning information included, and a later EXECUTE reuses it whatever
// enable_partition_pruning says, so the plan has to be dropped for the debug plan to be built
// again with pruning off.
const discardPlans = `DISCARD PLANS`

// maxVerbosePlanLogBytes bounds the logged verbose plan, measured after redaction and base64
// encoding. A plan with every partition of a table with a thousand of them is 340 KB, past the
// 256 KB a Loki entry can be, and an entry that is too large is rejected.
const maxVerbosePlanLogBytes = 200_000

var unrecoverablePostgresSQLErrors = []string{
	"pq: permission denied",
	"pq: pg_hba.conf rejects connection for host",
	"pq: syntax error",
}

var (
	paramCountRegex   = regexp.MustCompile(`\$\d+`)
	versSanitizeRegex = regexp.MustCompile(`^v?[0-9]+\.?[0-9]+`)
)

type PgSQLExplainplan struct {
	Plan PlanNode `json:"Plan"`
}

type PlanNode struct {
	NodeType           string     `json:"Node Type"`
	Alias              string     `json:"Alias"`
	RelationName       string     `json:"Relation Name"`
	ParentRelationship string     `json:"Parent Relationship"`
	PartialMode        string     `json:"Partial Mode"`
	Strategy           string     `json:"Strategy"`
	ParallelAware      bool       `json:"Parallel Aware"`
	AsyncCapable       bool       `json:"Async Capable"`
	JoinType           string     `json:"Join Type"`
	InnerUnique        bool       `json:"Inner Unique"`
	HashCond           string     `json:"Hash Cond"`
	Filter             string     `json:"Filter"`
	StartupCost        float64    `json:"Startup Cost"`
	TotalCost          float64    `json:"Total Cost"`
	PlanRows           int64      `json:"Plan Rows"`
	PlanWidth          int64      `json:"Plan Width"`
	GroupKey           []string   `json:"Group Key"`
	SortKey            []string   `json:"Sort Key"`
	WorkersPlanned     int64      `json:"Workers Planned"`
	PlannedPartitions  int64      `json:"Planned Partitions"`
	Plans              []PlanNode `json:"Plans"`
	IndexName          string     `json:"Index Name"`
}

func newExplainPlanOutput(explainJson []byte) (*database_observability.ExplainPlanNode, error) {
	var planNodes []PgSQLExplainplan
	if err := json.Unmarshal(explainJson, &planNodes); err != nil {
		return nil, err
	}

	planNode, err := planNodes[0].Plan.ToExplainPlanOutputNode()
	if err != nil {
		return nil, err
	}

	return &planNode, nil
}

func (p *PlanNode) ToExplainPlanOutputNode() (database_observability.ExplainPlanNode, error) {
	cost := p.totalCost()
	output := database_observability.ExplainPlanNode{
		Operation: p.explainPlanNodeOperation(),
		Details: database_observability.ExplainPlanNodeDetails{
			EstimatedRows: p.PlanRows,
			EstimatedCost: cost,
		},
	}

	if len(p.GroupKey) > 0 {
		output.Details.GroupByKeys = p.GroupKey
	}

	if len(p.SortKey) > 0 {
		output.Details.SortKeys = p.SortKey
	}

	if !strings.EqualFold(p.JoinType, "") {
		output.Details.JoinType = &p.JoinType
	}

	if !strings.EqualFold(p.Filter, "") {
		redacted := database_observability.RedactSql(p.Filter)
		output.Details.Condition = &redacted
	}

	if !strings.EqualFold(p.Alias, "") {
		output.Details.Alias = &p.Alias
	}

	if !strings.EqualFold(p.IndexName, "") {
		output.Details.KeyUsed = &p.IndexName
	}

	if strings.EqualFold(p.NodeType, "Hash Join") {
		algo := database_observability.ExplainPlanJoinAlgorithmHash
		output.Details.JoinAlgorithm = &algo
	}

	for _, child := range p.Plans {
		childNode, err := child.ToExplainPlanOutputNode()
		if err != nil {
			return output, err
		}
		output.Children = append(output.Children, childNode)
	}

	return output, nil
}

func (p *PlanNode) explainPlanNodeOperation() database_observability.ExplainPlanOutputOperation {
	stringbuilder := strings.Builder{}
	if !strings.EqualFold(p.PartialMode, "") {
		stringbuilder.WriteString(p.PartialMode)
		stringbuilder.WriteString(" ")
	}

	if !strings.EqualFold(p.Strategy, "") {
		switch p.Strategy {
		case "Sorted":
			stringbuilder.WriteString("Group ")
		case "Plain":
			break
		default:
			stringbuilder.WriteString(p.Strategy)
			stringbuilder.WriteString(" ")
		}
	}

	if p.ParallelAware {
		stringbuilder.WriteString("Parallel ")
	}

	stringbuilder.WriteString(p.NodeType)
	return database_observability.ExplainPlanOutputOperation(stringbuilder.String())
}

func (p *PlanNode) totalCost() *float64 {
	var result float64
	result = p.TotalCost
	for _, plan := range p.Plans {
		result -= plan.TotalCost
	}
	result = math.Round(result*100) / 100
	if result < 0 {
		result = 0
	}
	return &result
}

type queryInfo struct {
	datname    string
	queryId    string
	queryText  string
	uniqueKey  string
	calls      int64
	callsReset time.Time
}

type processedQueryInfo struct {
	calls      int64
	callsReset time.Time
}

func explainPlanQueryKey(datname, queryId string) string {
	return fmt.Sprintf("%s:%s", datname, queryId)
}

func newQueryInfo(datname, queryId, queryText string, calls int64, callsReset time.Time) *queryInfo {
	return &queryInfo{
		datname:    datname,
		queryId:    queryId,
		queryText:  queryText,
		uniqueKey:  explainPlanQueryKey(datname, queryId),
		calls:      calls,
		callsReset: callsReset,
	}
}

type ExplainPlansArguments struct {
	DB               *sql.DB
	DSN              string
	ScrapeInterval   time.Duration
	PerScrapeRatio   float64
	ExcludeDatabases []string
	IncludeDatabases []string
	ExcludeUsers     []string
	IncludeUsers     []string
	EntryHandler     loki.EntryHandler
	DBVersion        string
	TableRegistry    *TableRegistry

	// LogVerbosePlans makes the collector run a second, verbose plan of every query and log it
	// at debug level. It has no effect unless the log level is debug.
	LogVerbosePlans bool

	Logger *slog.Logger
}

type ExplainPlans struct {
	dbConnection        *sql.DB
	dbDSN               string
	dbVersion           semver.Version
	dbConnectionFactory databaseConnectionFactory
	scrapeInterval      time.Duration
	queryCache          map[string]*queryInfo
	queryDenylist       map[string]struct{}
	finishedQueryCache  map[string]processedQueryInfo
	excludeDatabases    []string
	includeDatabases    []string
	excludeUsers        []string
	includeUsers        []string
	perScrapeRatio      float64
	logVerbosePlans     bool
	currentBatchSize    int
	entryHandler        loki.EntryHandler
	tableRegistry       *TableRegistry
	lastEmittedAt       map[string]time.Time
	now                 func() time.Time
	logger              *slog.Logger
	running             *atomic.Bool
	ctx                 context.Context
	cancel              context.CancelFunc
	wg                  sync.WaitGroup
}

func NewExplainPlan(args ExplainPlansArguments) (*ExplainPlans, error) {
	ep := &ExplainPlans{
		dbConnection:        args.DB,
		dbDSN:               args.DSN,
		dbConnectionFactory: defaultDbConnectionFactory,
		scrapeInterval:      args.ScrapeInterval,
		perScrapeRatio:      args.PerScrapeRatio,
		logVerbosePlans:     args.LogVerbosePlans,
		excludeDatabases:    args.ExcludeDatabases,
		includeDatabases:    args.IncludeDatabases,
		excludeUsers:        args.ExcludeUsers,
		includeUsers:        args.IncludeUsers,
		queryCache:          make(map[string]*queryInfo),
		queryDenylist:       make(map[string]struct{}),
		finishedQueryCache:  make(map[string]processedQueryInfo),
		lastEmittedAt:       make(map[string]time.Time),
		now:                 time.Now,
		entryHandler:        args.EntryHandler,
		tableRegistry:       args.TableRegistry,
		logger:              args.Logger.With("collector", ExplainPlanCollector),
		running:             atomic.NewBool(false),
	}
	// Pre-sanitize the version by removing any trailing characters before semver gets it
	foundVers := versSanitizeRegex.FindString(args.DBVersion)
	engineSemver, err := semver.ParseTolerant(foundVers)
	if err != nil {
		return ep, fmt.Errorf("failed to parse database engine version: %s: %w", args.DBVersion, err)
	}
	ep.dbVersion = engineSemver

	return ep, nil
}

func (c *ExplainPlans) currentTime() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *ExplainPlans) isThrottled(key string) bool {
	last, ok := c.lastEmittedAt[key]
	return ok && c.currentTime().Sub(last) < database_observability.EmitInterval
}

func (c *ExplainPlans) recordEmission(key string) {
	if c.lastEmittedAt == nil {
		c.lastEmittedAt = make(map[string]time.Time)
	}
	c.lastEmittedAt[key] = c.currentTime()
}

func (c *ExplainPlans) markFinished(qi *queryInfo) {
	if c.finishedQueryCache == nil {
		c.finishedQueryCache = make(map[string]processedQueryInfo)
	}
	c.finishedQueryCache[qi.uniqueKey] = processedQueryInfo{
		calls:      qi.calls,
		callsReset: qi.callsReset,
	}
}

func (c *ExplainPlans) pruneThrottle(seen map[string]struct{}) {
	for key := range c.lastEmittedAt {
		if _, ok := seen[key]; !ok {
			delete(c.lastEmittedAt, key)
		}
	}
}

func (c *ExplainPlans) sendExplainPlansOutput(schemaName string, digest string, generatedAt string, result database_observability.ExplainProcessingResult, reason string, plan *database_observability.ExplainPlanNode) error {
	output := &database_observability.ExplainPlanOutput{
		Metadata: database_observability.ExplainPlanMetadataInfo{
			QueryIdentifier:        digest,
			GeneratedAt:            generatedAt,
			ProcessingResult:       result,
			ProcessingResultReason: reason,
		},
	}
	if plan != nil {
		output.Plan = *plan
	}

	explainPlanOutputJSON, err := json.Marshal(output)
	if err != nil {
		return fmt.Errorf("failed to marshal explain plan output: %w", err)
	}

	logMessage := fmt.Sprintf(
		`schema=%q digest=%q explain_plan_output=%q`,
		schemaName,
		digest,
		base64.StdEncoding.EncodeToString(explainPlanOutputJSON),
	)

	c.entryHandler.Chan() <- dbo11ycomponent.BuildLokiEntry(
		logging.LevelInfo,
		database_observability.OP_EXPLAIN_PLAN_OUTPUT,
		logMessage,
	)
	c.recordEmission(explainPlanQueryKey(schemaName, digest))

	return nil
}

func (c *ExplainPlans) Name() string {
	return ExplainPlanCollector
}

func (c *ExplainPlans) Start(ctx context.Context) error {
	c.logger.Debug("collector started")

	c.running.Store(true)
	ctx, cancel := context.WithCancel(ctx)
	c.ctx = ctx
	c.cancel = cancel

	c.wg.Go(func() {
		defer c.running.Store(false)

		ticker := time.NewTicker(c.scrapeInterval)
		defer ticker.Stop()

		for {
			if err := c.fetchExplainPlans(c.ctx); err != nil {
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

func (c *ExplainPlans) populateQueryCache(ctx context.Context) error {
	var selectStatement string
	var resetTS time.Time
	databasesClause := buildDatabaseFilterClause(c.excludeDatabases, c.includeDatabases, "d.datname")
	usersClause := buildUserFilterClause(c.excludeUsers, c.includeUsers, "pg_get_userbyid(s.userid)")
	version17Plus := semver.MustParseRange(">=17.0.0")(c.dbVersion)
	if version17Plus {
		// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		selectStatement = fmt.Sprintf(selectQueriesForExplainPlanTemplate, "s.stats_since", databasesClause, usersClause) // #nosec G201 -- filter values are quote-escaped before interpolation
	} else {
		statReset := c.dbConnection.QueryRowContext(ctx, "SELECT stats_reset FROM pg_stat_statements_info")
		if err := statReset.Err(); err != nil {
			return fmt.Errorf("failed to fetch stats reset time for explain plans: %w", err)
		}
		if err := statReset.Scan(&resetTS); err != nil {
			return fmt.Errorf("failed to scan stats reset time for explain plans: %w", err)
		}
		// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
		selectStatement = fmt.Sprintf(selectQueriesForExplainPlanTemplate, "NOW() AT TIME ZONE 'UTC' AS stats_since", databasesClause, usersClause) // #nosec G201 -- filter values are quote-escaped before interpolation
	}

	rs, err := c.dbConnection.QueryContext(ctx, selectStatement)
	if err != nil {
		return fmt.Errorf("failed to fetch digests for explain plans: %w", err)
	}
	defer rs.Close()

	seen := make(map[string]struct{})
	for rs.Next() {
		generatedAt := time.Now().Format(time.RFC3339)
		var datname, queryId, query string
		var calls int64
		var ls time.Time
		if err := rs.Scan(&datname, &queryId, &query, &calls, &ls); err != nil {
			return fmt.Errorf("failed to scan query for explain plan: %w", err)
		}

		statsReset := resetTS
		if version17Plus {
			statsReset = ls
		}
		qi := newQueryInfo(datname, queryId, query, calls, statsReset)
		seen[qi.uniqueKey] = struct{}{}

		if _, ok := c.queryDenylist[qi.uniqueKey]; ok {
			if !c.isThrottled(qi.uniqueKey) {
				err := c.sendExplainPlansOutput(
					datname,
					queryId,
					generatedAt,
					database_observability.ExplainProcessingResultSkipped,
					"query denylisted",
					nil,
				)
				if err != nil {
					c.logger.Error("failed to send denylisted query skip explain plan output", "err", err)
				}
			}
			continue
		}

		if previous, ok := c.finishedQueryCache[qi.uniqueKey]; ok {
			if calls == previous.calls {
				continue
			}
			if calls < previous.calls && (statsReset.Equal(previous.callsReset) || statsReset.Before(previous.callsReset)) {
				continue
			}
		}
		if c.isThrottled(qi.uniqueKey) {
			c.markFinished(qi)
			continue
		}
		delete(c.finishedQueryCache, qi.uniqueKey)
		c.queryCache[qi.uniqueKey] = qi
	}

	if err := rs.Err(); err != nil {
		return fmt.Errorf("failed to iterate query rows for explain plans: %w", err)
	}

	c.pruneThrottle(seen)
	c.currentBatchSize = int(math.Ceil(float64(len(c.queryCache)) * c.perScrapeRatio))
	c.logger.Debug("populated query cache", "count", len(c.queryCache), "batch_size", c.currentBatchSize)
	return nil
}

func (c *ExplainPlans) fetchExplainPlans(ctx context.Context) error {
	if len(c.queryCache) == 0 {
		if err := c.populateQueryCache(ctx); err != nil {
			return err
		}
	}

	processedCount := 0
	for _, qi := range c.queryCache {
		if c.isThrottled(qi.uniqueKey) {
			c.markFinished(qi)
			delete(c.queryCache, qi.uniqueKey)
			continue
		}
		if processedCount >= c.currentBatchSize {
			break
		}

		if c.processExplainPlan(ctx, qi) {
			c.queryDenylist[qi.uniqueKey] = struct{}{}
		} else {
			c.markFinished(qi)
		}
		delete(c.queryCache, qi.uniqueKey)
		processedCount++
	}

	return nil
}

// processExplainPlan processes a single query from the cache.
// Returns true if the query encountered a non-recoverable failure and should be denylisted.
func (c *ExplainPlans) processExplainPlan(ctx context.Context, qi *queryInfo) bool {
	generatedAt := time.Now().Format(time.RFC3339)
	logger := c.logger.With("query_id", qi.queryId)

	if strings.HasSuffix(qi.queryText, "...") {
		err := c.sendExplainPlansOutput(
			qi.datname,
			qi.queryId,
			generatedAt,
			database_observability.ExplainProcessingResultSkipped,
			"query is truncated",
			nil,
		)
		if err != nil {
			c.logger.Error("failed to send truncated query skip explain plan output", "err", err)
		}
		return false
	}

	containsReservedWord, err := database_observability.ContainsReservedKeywords(qi.queryText, database_observability.ExplainReservedWordDenyList, sqllexer.DBMSPostgres)
	if err != nil {
		logger.Error("failed to check for reserved keywords", "err", err)
		sendErr := c.sendExplainPlansOutput(
			qi.datname,
			qi.queryId,
			generatedAt,
			database_observability.ExplainProcessingResultError,
			fmt.Sprintf("failed to check for reserved keywords: %s", err.Error()),
			nil,
		)
		if sendErr != nil {
			logger.Error("failed to send reserved keyword check error explain plan output", "err", sendErr)
		}
		return false
	}

	if containsReservedWord {
		sendErr := c.sendExplainPlansOutput(
			qi.datname,
			qi.queryId,
			generatedAt,
			database_observability.ExplainProcessingResultSkipped,
			"query contains reserved word",
			nil,
		)
		if sendErr != nil {
			logger.Error("failed to send reserved keyword skip explain plan output", "err", sendErr)
		}
		return false
	}

	logger = logger.With("datname", qi.datname)

	debugEnabled := logger.Enabled(ctx, slog.LevelDebug)
	byteExplainPlanJSON, debugExplainPlanJSON, err := c.fetchExplainPlanJSON(ctx, *qi, debugEnabled && c.logVerbosePlans)
	if err != nil {
		logger.Debug("failed to fetch explain plan json bytes", "err", err)
		return isUnrecoverablePostgresSQLError(err)
	}

	if len(byteExplainPlanJSON) == 0 {
		logger.Error("explain plan json bytes is empty")
		return true
	}

	if !utf8.Valid(byteExplainPlanJSON) {
		logger.Error("explain plan json bytes is not valid UTF-8")
		return true
	}

	if debugEnabled {
		// Only the SQL expressions in the plan are redacted, so the logged plan
		// keeps its costs, row estimates, and structure.
		redactedByteExplainPlanJSON, redactErr := redactExplainPlanJSON(byteExplainPlanJSON)
		if redactErr != nil {
			logger.Error("failed to redact explain plan json for the debug log", "err", redactErr)
		} else {
			logger.Debug("db native explain plan", "db_native_explain_plan", base64.StdEncoding.EncodeToString(redactedByteExplainPlanJSON))
		}

		logVerbosePlan(logger, debugExplainPlanJSON)
	}

	explainPlanOutput, genErr := newExplainPlanOutput(byteExplainPlanJSON)
	explainPlanOutputJSON, err := json.Marshal(explainPlanOutput)
	if err != nil {
		logger.Error("failed to marshal explain plan output", "err", err)
		return true
	}

	if genErr != nil {
		logger.Error(
			"failed to create explain plan output",
			"incomplete_explain_plan", base64.StdEncoding.EncodeToString(explainPlanOutputJSON),
			"err", genErr,
		)
		return true
	}

	if err := c.sendExplainPlansOutput(
		qi.datname,
		qi.queryId,
		generatedAt,
		database_observability.ExplainProcessingResultSuccess,
		"",
		explainPlanOutput,
	); err != nil {
		c.logger.Error("failed to send explain plan output", "err", err)
	}

	return false
}

// logVerbosePlan logs the verbose plan, redacted, next to the regular one. The plan carries the
// schema, the output columns, and the planner settings, and lists every partition of a
// partitioned table. It is only logged: the plan sent to Loki is always the regular one. A plan
// that would not fit in a log entry is not logged. Nothing here is worth an error: the plan is
// extra, and a problem with it is only reported at debug level.
func logVerbosePlan(logger *slog.Logger, planJSON []byte) {
	if len(planJSON) == 0 {
		return
	}

	redacted, err := redactExplainPlanJSON(planJSON)
	if err != nil {
		logger.Debug("failed to redact verbose explain plan json for the debug log", "err", err)
		return
	}

	encoded := base64.StdEncoding.EncodeToString(redacted)
	if len(encoded) > maxVerbosePlanLogBytes {
		logger.Debug("verbose explain plan is too large to log", "size_bytes", len(encoded), "limit_bytes", maxVerbosePlanLogBytes)
		return
	}

	logger.Debug("db native explain plan verbose", "db_native_explain_plan_verbose", encoded, "partition_pruning", "off")
}

func isUnrecoverablePostgresSQLError(err error) bool {
	for _, message := range unrecoverablePostgresSQLErrors {
		if strings.Contains(err.Error(), message) {
			return true
		}
	}

	var pqErr *pq.Error
	return errors.As(err, &pqErr) &&
		pqErr.Code == pqerror.UndefinedObject &&
		strings.HasPrefix(pqErr.Message, "unrecognized configuration parameter ")
}

// postgresPreparedStatementParamCount returns N for EXECUTE, where N is the highest
// placeholder index in the query. The same index may appear multiple times (e.g. two $1)
// without increasing N.
func postgresPreparedStatementParamCount(queryText string) int {
	matches := paramCountRegex.FindAllString(queryText, -1)
	maxParam := 0
	for _, m := range matches {
		n, err := strconv.Atoi(m[1:])
		if err == nil && n > maxParam {
			maxParam = n
		}
	}
	return maxParam
}

// buildSearchPathStatement builds the "SET SESSION search_path ..." statement executed before
// preparing an explain plan. When the table registry knows the schemas for the database, all of
// them are included (with public always last as a catch-all) so that unqualified table names in
// the query can resolve regardless of which schema they live in. When the registry is unavailable
// (schema_details disabled, cold start, or a database with no tables) it falls back to the public
// schema only.
func (c *ExplainPlans) buildSearchPathStatement(datname string) string {
	const prefix = "SET SESSION search_path TO "

	if c.tableRegistry != nil {
		if schemas := c.tableRegistry.SchemasForDatabase(database(datname)); len(schemas) > 0 {
			nonPublic := make([]string, 0, len(schemas))
			for _, s := range schemas {
				if s != "public" {
					nonPublic = append(nonPublic, s)
				}
			}

			// Sort for deterministic output. Note that the order only affects resolution of
			// table names that are duplicated across schemas, which is inherently ambiguous
			// for queries that do not use qualified table names.
			sort.Strings(nonPublic)

			quoted := make([]string, 0, len(nonPublic)+1)
			for _, s := range nonPublic {
				quoted = append(quoted, quotePostgresIdentifier(s))
			}
			quoted = append(quoted, quotePostgresIdentifier("public"))

			return prefix + strings.Join(quoted, ", ")
		}
	}

	return prefix + quotePostgresIdentifier("public")
}

// quotePostgresIdentifier wraps an identifier in double quotes, escaping any embedded double
// quotes, so it can be safely used as a schema name in a search_path statement.
func quotePostgresIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// fetchExplainPlanJSON returns the generic plan of the query. When withDebugPlan is true it
// also returns a second plan for the debug log, run in the same session after the first one:
// the same generic plan with VERBOSE and SETTINGS and with partition pruning off. A failure to
// get the second plan is logged at debug level and leaves the first one untouched.
func (c *ExplainPlans) fetchExplainPlanJSON(ctx context.Context, qi queryInfo, withDebugPlan bool) ([]byte, []byte, error) {
	querySpecificDSN, err := replaceDatabaseNameInDSN(c.dbDSN, qi.datname)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to replace database name in DSN: %w", err)
	}
	db, err := c.dbConnectionFactory(querySpecificDSN)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get connection: %w", err)
	}
	defer db.Close()

	// The prepared statement, the plan cache mode, and the partition pruning setting only exist on
	// the session that ran them, and a *sql.DB may run each call on any connection of its pool, for
	// example after it retries on a dropped one. Every statement below runs on this one connection.
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to pin a connection: %w", err)
	}
	defer conn.Close()

	setSearchPathStatement := c.buildSearchPathStatement(qi.datname)
	if _, err := conn.ExecContext(ctx, setSearchPathStatement); err != nil {
		return nil, nil, fmt.Errorf("failed to set search path: %w", err)
	}

	preparedStatementName := strings.ReplaceAll(fmt.Sprintf("explain_plan_%s", qi.queryId), "-", "_")
	preparedStatementText := fmt.Sprintf("PREPARE %s AS %s", preparedStatementName, qi.queryText)
	logger := c.logger.With("query_id", qi.queryId, "datname", qi.datname, "preparedStatementName", preparedStatementName, "preparedStatementText", preparedStatementText)
	if _, err := conn.ExecContext(ctx, preparedStatementText); err != nil {
		return nil, nil, fmt.Errorf("failed to prepare explain plan: %w", err)
	}

	defer func() {
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("DEALLOCATE %s", preparedStatementName)); err != nil {
			logger.Error("failed to deallocate explain plan", "err", err)
		}
	}()

	if _, err := conn.ExecContext(ctx, "SET plan_cache_mode = force_generic_plan"); err != nil {
		return nil, nil, fmt.Errorf("failed to set plan cache mode: %w", err)
	}

	explainTarget := preparedStatementName
	paramCount := postgresPreparedStatementParamCount(qi.queryText)
	if paramCount > 0 {
		nullParams := strings.Repeat("null,", paramCount)
		nullParams = nullParams[:len(nullParams)-1]

		explainTarget = fmt.Sprintf("%s(%s)", preparedStatementName, nullParams)
	}
	byteExplainPlanJSON, err := queryExplainPlanJSON(ctx, conn, selectExplainPlanPrefix+explainTarget, "explain plan")
	if err != nil {
		return nil, nil, err
	}

	if !withDebugPlan {
		return byteExplainPlanJSON, nil, nil
	}

	debugPlanJSON, err := fetchDebugExplainPlanJSON(ctx, conn, explainTarget)
	if err != nil {
		logger.Debug("failed to fetch verbose explain plan json bytes", "err", err)
		return byteExplainPlanJSON, nil, nil
	}

	return byteExplainPlanJSON, debugPlanJSON, nil
}

// fetchDebugExplainPlanJSON runs the debug EXPLAIN on the statement the regular plan was just
// built from. It turns partition pruning off for the rest of the session, so it has to run after
// the regular plan has been fetched, and it drops the cached plans of the session, so the
// statement is planned again with pruning off.
func fetchDebugExplainPlanJSON(ctx context.Context, conn *sql.Conn, explainTarget string) ([]byte, error) {
	if _, err := conn.ExecContext(ctx, disablePartitionPruning); err != nil {
		return nil, fmt.Errorf("failed to disable partition pruning: %w", err)
	}

	if _, err := conn.ExecContext(ctx, discardPlans); err != nil {
		return nil, fmt.Errorf("failed to discard cached plans: %w", err)
	}

	return queryExplainPlanJSON(ctx, conn, selectDebugExplainPlanPrefix+explainTarget, "verbose explain plan")
}

// queryExplainPlanJSON runs an EXPLAIN that returns the plan as a single JSON value and returns
// it. what names the plan in the errors.
func queryExplainPlanJSON(ctx context.Context, conn *sql.Conn, statement, what string) ([]byte, error) {
	rs := conn.QueryRowContext(ctx, statement)
	if err := rs.Err(); err != nil {
		return nil, fmt.Errorf("failed to run %s: %w", what, err)
	}

	var planJSON []byte
	if err := rs.Scan(&planJSON); err != nil {
		return nil, fmt.Errorf("failed to scan %s json: %w", what, err)
	}

	return planJSON, nil
}
