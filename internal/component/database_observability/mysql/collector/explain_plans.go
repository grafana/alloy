package collector

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DataDog/go-sqllexer"
	"go.uber.org/atomic"

	"github.com/buger/jsonparser"

	"github.com/grafana/alloy/internal/component/common/loki"
	dbo11ycomponent "github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/mysql/collector/parser"
	"github.com/grafana/alloy/internal/lib/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	ExplainPlansCollector = "explain_plans"
)

const selectDigestsForExplainPlan = `
	SELECT
		SCHEMA_NAME,
		DIGEST,
		QUERY_SAMPLE_TEXT,
		LAST_SEEN
	FROM performance_schema.events_statements_summary_by_digest
	WHERE LAST_SEEN > ?
	AND QUERY_SAMPLE_TEXT IS NOT NULL
	AND DIGEST IS NOT NULL
	AND SCHEMA_NAME NOT IN %s`

const selectExplainPlanPrefix = `EXPLAIN FORMAT=JSON `

// showWarnings is run on the connection of the EXPLAIN, right after it, only when the warnings
// are logged. The warnings of a statement are replaced by the next statement on the same
// connection.
const showWarnings = `SHOW WARNINGS`

// maxExplainWarnings bounds how many warnings of one EXPLAIN are kept for the debug log.
const maxExplainWarnings = 20

// warningRewrittenQuery is Note 1003, the query as the optimizer rewrote it. It carries the
// literals of the query, so it is never kept.
const warningRewrittenQuery = 1003

// warningCodesWithLoggedMessage lists the warnings whose message is logged. Their messages are
// templates filled in by MySQL with the name of a feature or function, or with schema objects
// and aliases of the query, never with its values. This was checked on MySQL 8.0.46 and 8.4.11
// with a literal in each of 14 queries, and none of the messages repeated it:
//
//	1276  Field or reference '...' of SELECT #2 was resolved in SELECT #1
//	1287  SQL_CALC_FOUND_ROWS, FOUND_ROWS(), JSON_MERGE, or setting a user variable in an
//	      expression is deprecated. The other deprecations have their own codes, such as 1681 and
//	      3719, which are not logged with their message.
//	1739  Cannot use ref access on index '...' due to type or collation conversion on field '...'
//	3170  Memory capacity of ... bytes for 'range_optimizer_max_mem_size' exceeded
//
// The message of any other warning can carry query text: 1064 for a hint syntax error quotes the
// query from the error on. Only the code of those is kept.
var warningCodesWithLoggedMessage = map[int]struct{}{
	1276: {},
	1287: {},
	1739: {},
	3170: {},
}

// explainWarning is a row of SHOW WARNINGS after an EXPLAIN. Message is empty unless the code
// is in warningCodesWithLoggedMessage.
type explainWarning struct {
	Level   string `json:"level"`
	Code    int    `json:"code"`
	Message string `json:"message,omitempty"`
}

// explainWarnings are the warnings of an EXPLAIN that are kept, and whether there were more.
type explainWarnings struct {
	List      []explainWarning
	Truncated bool
}

// fetchExplainWarnings reads the warnings of the statement that just ran on conn. Note 1003 is
// skipped, and the message of a warning is only kept for the codes that are known not to carry
// query text.
func fetchExplainWarnings(ctx context.Context, conn *sql.Conn) (explainWarnings, error) {
	rows, err := conn.QueryContext(ctx, showWarnings)
	if err != nil {
		return explainWarnings{}, fmt.Errorf("failed to run show warnings: %w", err)
	}
	defer rows.Close()

	var warnings explainWarnings
	for rows.Next() {
		var level, message string
		var code int
		if err := rows.Scan(&level, &code, &message); err != nil {
			return explainWarnings{}, fmt.Errorf("failed to scan warning: %w", err)
		}
		if code == warningRewrittenQuery {
			continue
		}

		if len(warnings.List) >= maxExplainWarnings {
			warnings.Truncated = true
			break
		}

		warning := explainWarning{Level: level, Code: code}
		if _, ok := warningCodesWithLoggedMessage[code]; ok {
			warning.Message = message
		}
		warnings.List = append(warnings.List, warning)
	}
	if err := rows.Err(); err != nil {
		return explainWarnings{}, fmt.Errorf("failed to read warnings: %w", err)
	}

	return warnings, nil
}

func newExplainPlansOutput(logger *slog.Logger, explainJson []byte) (*database_observability.ExplainPlanNode, error) {
	qblock, _, _, err := jsonparser.Get(explainJson, "query_block")
	if err != nil {
		return nil, fmt.Errorf("failed to get query block: %w", err)
	}

	planNode, err := parseTopLevelPlanNode(logger, qblock)
	return &planNode, err
}

func parseTopLevelPlanNode(logger *slog.Logger, topLevelPlanNode []byte) (database_observability.ExplainPlanNode, error) {
	planNode, err := parseTopLevelPlanNodeWithoutQueryCost(logger, topLevelPlanNode)
	if err != nil {
		return planNode, err
	}

	queryCost, err := parseCostInfoFloat(topLevelPlanNode, "query_cost")
	if err != nil {
		return planNode, err
	}
	if queryCost != nil {
		missingCost := math.Round((*queryCost-sumEstimatedCosts(planNode))*100) / 100
		if missingCost > 0 {
			if planNode.Details.EstimatedCost == nil {
				planNode.Details.EstimatedCost = &missingCost
			} else {
				adjustedCost := *planNode.Details.EstimatedCost + missingCost
				planNode.Details.EstimatedCost = &adjustedCost
			}
		}
	}

	return planNode, nil
}

func parseTopLevelPlanNodeWithoutQueryCost(logger *slog.Logger, topLevelPlanNode []byte) (database_observability.ExplainPlanNode, error) {
	if table, _, _, err := jsonparser.Get(topLevelPlanNode, "table"); err == nil {
		tableDetails, err := parseTableNode(logger, table)
		if err != nil {
			return tableDetails, err
		}

		return tableDetails, nil
	} // else we don't find the table at the top level. This is likely not an error because the NodeDetails may be for a different type of operation.
	// We may have to check to see if no operation has been set after checking all known operation types.

	if nestedLoopJoin, _, _, err := jsonparser.Get(topLevelPlanNode, "nested_loop"); err == nil {
		pnode, err := parseNestedLoopJoinNode(logger, nestedLoopJoin)
		if err != nil {
			return pnode, err
		}
		return pnode, nil
	}

	if groupingOperation, _, _, err := jsonparser.Get(topLevelPlanNode, "grouping_operation"); err == nil {
		pnode, err := parseGroupingOperationNode(logger, groupingOperation)
		if err != nil {
			return pnode, err
		}
		return pnode, nil
	}

	if orderingOperation, _, _, err := jsonparser.Get(topLevelPlanNode, "ordering_operation"); err == nil {
		pnode, err := parseOrderingOperationNode(logger, orderingOperation)
		if err != nil {
			return pnode, err
		}
		return pnode, nil
	}

	if duplicatesRemoval, _, _, err := jsonparser.Get(topLevelPlanNode, "duplicates_removal"); err == nil {
		pnode, err := parseDuplicatesRemovalNode(logger, duplicatesRemoval)
		if err != nil {
			return pnode, err
		}
		return pnode, nil
	}

	if unionResult, _, _, err := jsonparser.Get(topLevelPlanNode, "union_result"); err == nil {
		pnode, err := parseUnionResultNode(logger, unionResult)
		if err != nil {
			return pnode, err
		}
		return pnode, nil
	}

	return database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationUnknown,
	}, nil
}

func parseTableNode(logger *slog.Logger, tableNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Details: database_observability.ExplainPlanNodeDetails{},
	}

	// A reported join buffer identifies a real join operator. Implicit nested
	// loops are represented by chaining the table access nodes instead.
	if joinAlgorithm, _, _, err := jsonparser.Get(tableNode, "using_join_buffer"); err == nil {
		if string(joinAlgorithm) == "hash join" {
			joinAlgorithmConst := database_observability.ExplainPlanJoinAlgorithmHash
			pnode.Details.JoinAlgorithm = &joinAlgorithmConst
		}
	}

	tableAlias, err := jsonparser.GetString(tableNode, "table_name")
	// TODO: This should output some of the context in the original explain plan JSON so that errors in nested objects can be found.
	if err != nil {
		return pnode, fmt.Errorf("failed to get table alias: %w", err)
	}
	pnode.Details.Alias = &tableAlias

	accessType, err := jsonparser.GetString(tableNode, "access_type")
	if err != nil {
		return pnode, fmt.Errorf("failed to get access type: %w", err)
	}
	accessTypeconst := database_observability.ExplainPlanAccessType(strings.ToLower(accessType))
	pnode.Details.AccessType = &accessTypeconst
	pnode.Operation = mysqlAccessTypeOperation(accessTypeconst)

	// Until now, the properties being parsed were probably mandatory, now let's look for ones that are optional.
	estimatedRows, err := jsonparser.GetInt(tableNode, "rows_produced_per_join")
	if err == nil {
		pnode.Details.EstimatedRows = estimatedRows
	}

	estimatedCost, err := jsonparser.GetString(tableNode, "cost_info", "prefix_cost")
	if err == nil {
		estimatedCostFloat, err := strconv.ParseFloat(estimatedCost, 64)
		if err != nil {
			return pnode, fmt.Errorf("failed to parse estimated cost as float: %w", err)
		}
		pnode.Details.EstimatedCost = &estimatedCostFloat
	}

	attachedCondition, _, _, err := jsonparser.Get(tableNode, "attached_condition")
	if err == nil {
		parser := parser.NewTiDBSqlParser()
		redactedAttachedCondition, err := parser.Redact(string(attachedCondition))
		if err != nil {
			return pnode, fmt.Errorf("failed to redact attached condition: %s error: %w", string(attachedCondition), err)
		}
		pnode.Details.Condition = &redactedAttachedCondition
	}

	keyUsed, err := jsonparser.GetString(tableNode, "key")
	if err == nil {
		pnode.Details.KeyUsed = &keyUsed
	}

	if materializedSubquery, _, _, err := jsonparser.Get(tableNode, "materialized_from_subquery"); err == nil {
		childNode, err := parseMaterializedSubqueryNode(logger, materializedSubquery)
		if err != nil {
			return pnode, err
		}
		pnode.Children = append(pnode.Children, childNode)
	}

	if attachedSubquery, _, _, err := jsonparser.Get(tableNode, "attached_subqueries"); err == nil {
		_, err := jsonparser.ArrayEach(attachedSubquery, func(value []byte, dataType jsonparser.ValueType, offset int, inerr error) {
			childNode, err := parseAttachedSubqueryNode(logger, value)
			if err != nil {
				return
			}
			pnode.Children = append(pnode.Children, childNode)
		})
		if err != nil {
			return pnode, err
		}
	}

	if pnode.Details.EstimatedCost != nil {
		incrementalCost := normalizePrefixCost(*pnode.Details.EstimatedCost, nil, pnode)
		pnode.Details.EstimatedCost = &incrementalCost
	}

	return pnode, nil
}

func parseCostInfoFloat(node []byte, field string) (*float64, error) {
	value, err := jsonparser.GetString(node, "cost_info", field)
	if err != nil {
		return nil, nil
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return nil, fmt.Errorf("failed to parse %s as float: %w", field, err)
	}
	return &parsed, nil
}

func sumEstimatedCosts(node database_observability.ExplainPlanNode) float64 {
	var total float64
	if node.Details.EstimatedCost != nil {
		total = *node.Details.EstimatedCost
	}
	return total + sumEstimatedCostsOfChildren(node)
}

func sumEstimatedCostsOfChildren(node database_observability.ExplainPlanNode) float64 {
	var total float64
	for _, child := range node.Children {
		total += sumEstimatedCosts(child)
	}
	return total
}

func normalizePrefixCost(prefixCost float64, previousPrefixCost *float64, node database_observability.ExplainPlanNode) float64 {
	incrementalCost := prefixCost
	if previousPrefixCost != nil {
		incrementalCost -= *previousPrefixCost
	}

	// MySQL inconsistently accounts for materialized and attached subqueries in
	// a table's prefix cost. Only subtract a nested query block when its cost can
	// be contained in this prefix delta; otherwise it is independently costed.
	childCost := sumEstimatedCostsOfChildren(node)
	if childCost <= incrementalCost+0.01 {
		incrementalCost -= childCost
	}

	return max(0, math.Round(incrementalCost*100)/100)
}

func mysqlAccessTypeOperation(accessType database_observability.ExplainPlanAccessType) database_observability.ExplainPlanOutputOperation {
	switch accessType {
	case database_observability.ExplainPlanAccessTypeSystem:
		return database_observability.ExplainPlanOutputOperationSingleRowSystemConstant
	case database_observability.ExplainPlanAccessTypeConst:
		return database_observability.ExplainPlanOutputOperationSingleRowConstant
	case database_observability.ExplainPlanAccessTypeEqRef:
		return database_observability.ExplainPlanOutputOperationUniqueKeyLookup
	case database_observability.ExplainPlanAccessTypeRef:
		return database_observability.ExplainPlanOutputOperationNonUniqueKeyLookup
	case database_observability.ExplainPlanAccessTypeFulltext:
		return database_observability.ExplainPlanOutputOperationFulltextIndexSearch
	case database_observability.ExplainPlanAccessTypeRefOrNull:
		return database_observability.ExplainPlanOutputOperationKeyLookupWithNullValues
	case database_observability.ExplainPlanAccessTypeIndexMerge:
		return database_observability.ExplainPlanOutputOperationIndexMerge
	case database_observability.ExplainPlanAccessTypeUniqueSubquery:
		return database_observability.ExplainPlanOutputOperationUniqueKeyLookupSubquery
	case database_observability.ExplainPlanAccessTypeIndexSubquery:
		return database_observability.ExplainPlanOutputOperationNonUniqueKeyLookupSubquery
	case database_observability.ExplainPlanAccessTypeRange:
		return database_observability.ExplainPlanOutputOperationIndexRangeScan
	case database_observability.ExplainPlanAccessTypeIndex:
		return database_observability.ExplainPlanOutputOperationFullIndexScan
	case database_observability.ExplainPlanAccessTypeAll:
		return database_observability.ExplainPlanOutputOperationFullTableScan
	default:
		return database_observability.ExplainPlanOutputOperationUnknown
	}
}

func parseNestedLoopJoinNode(logger *slog.Logger, nestedLoopJoinNode []byte) (database_observability.ExplainPlanNode, error) {
	algo := database_observability.ExplainPlanJoinAlgorithmNestedLoop
	var previousChild *database_observability.ExplainPlanNode
	var previousPrefixCost *float64
	_, err := jsonparser.ArrayEach(nestedLoopJoinNode, func(value []byte, dataType jsonparser.ValueType, offset int, inerr error) {
		tableNode, _, _, err := jsonparser.Get(value, "table")
		if err != nil {
			logger.Debug("no table node found in nested loop join", "error", err)
			// In theory, this could be okay? Are there other things that could be in nested loop?
			return
		}
		childDetails, err := parseTableNode(logger, tableNode)
		if err != nil {
			logger.Error("failed to parse table node in nested loop join", "error", err)
			return
		}

		prefixCost, err := parseCostInfoFloat(tableNode, "prefix_cost")
		if err != nil {
			logger.Error("failed to parse prefix cost in nested loop join", "error", err)
			return
		}
		if prefixCost != nil {
			incrementalCost := normalizePrefixCost(*prefixCost, previousPrefixCost, childDetails)
			childDetails.Details.EstimatedCost = &incrementalCost
			previousPrefixCost = prefixCost
		}

		if previousChild != nil {
			if childDetails.Details.JoinAlgorithm != nil && *childDetails.Details.JoinAlgorithm != algo {
				thisLoop := database_observability.ExplainPlanNode{
					Details: database_observability.ExplainPlanNodeDetails{
						JoinAlgorithm: childDetails.Details.JoinAlgorithm,
					},
				}
				switch *childDetails.Details.JoinAlgorithm {
				case database_observability.ExplainPlanJoinAlgorithmHash:
					thisLoop.Operation = database_observability.ExplainPlanOutputOperationHashJoin
				case database_observability.ExplainPlanJoinAlgorithmMerge:
					thisLoop.Operation = database_observability.ExplainPlanOutputOperationMergeJoin
				default:
					thisLoop.Operation = database_observability.ExplainPlanOutputOperationNestedLoopJoin
				}
				// Remove join algorithm from child details since we've set it in the parent
				childDetails.Details.JoinAlgorithm = nil
				thisLoop.Children = []database_observability.ExplainPlanNode{
					*previousChild,
					childDetails,
				}
				previousChild = &thisLoop
			} else {
				childDetails.Details.JoinAlgorithm = &algo
				childDetails.Children = append(
					[]database_observability.ExplainPlanNode{*previousChild},
					childDetails.Children...,
				)
				previousChild = &childDetails
			}
		} else {
			previousChild = &childDetails
		}
	})
	if err != nil {
		return database_observability.ExplainPlanNode{}, err
	}
	if previousChild != nil {
		return *previousChild, nil
	}
	return database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationUnknown,
	}, nil
}

func parseGroupingOperationNode(logger *slog.Logger, groupingOperationNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationGroupingOperation,
	}

	sortCost, err := parseCostInfoFloat(groupingOperationNode, "sort_cost")
	if err != nil {
		return pnode, err
	}
	pnode.Details.EstimatedCost = sortCost

	children, err := parseTopLevelPlanNode(logger, groupingOperationNode)
	if err != nil {
		return pnode, err
	}
	pnode.Children = append(pnode.Children, children)

	return pnode, nil
}

func parseOrderingOperationNode(logger *slog.Logger, orderingOperationNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationOrderingOperation,
	}

	sortCost, err := parseCostInfoFloat(orderingOperationNode, "sort_cost")
	if err != nil {
		return pnode, err
	}
	pnode.Details.EstimatedCost = sortCost

	children, err := parseTopLevelPlanNode(logger, orderingOperationNode)
	if err != nil {
		return pnode, err
	}
	pnode.Children = append(pnode.Children, children)

	return pnode, nil
}

func parseDuplicatesRemovalNode(logger *slog.Logger, duplicatesRemovalNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationDuplicatesRemoval,
	}

	sortCost, err := parseCostInfoFloat(duplicatesRemovalNode, "sort_cost")
	if err != nil {
		return pnode, err
	}
	pnode.Details.EstimatedCost = sortCost

	children, err := parseTopLevelPlanNode(logger, duplicatesRemovalNode)
	if err != nil {
		return pnode, err
	}
	pnode.Children = append(pnode.Children, children)

	return pnode, nil
}

func parseMaterializedSubqueryNode(logger *slog.Logger, materializedSubqueryNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationMaterializedSubquery,
	}

	queryBlock, _, _, err := jsonparser.Get(materializedSubqueryNode, "query_block")
	if err != nil {
		return pnode, fmt.Errorf("failed to get query block: %w", err)
	}

	childNode, err := parseTopLevelPlanNode(logger, queryBlock)
	if err != nil {
		return pnode, fmt.Errorf("failed to parse top level plan node: %w", err)
	}
	pnode.Children = append(pnode.Children, childNode)

	return pnode, nil
}

func parseAttachedSubqueryNode(logger *slog.Logger, attachedSubqueryNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationAttachedSubquery,
	}

	queryBlock, _, _, err := jsonparser.Get(attachedSubqueryNode, "query_block")
	if err != nil {
		return pnode, fmt.Errorf("failed to get query block: %w", err)
	}

	childNode, err := parseTopLevelPlanNode(logger, queryBlock)
	if err != nil {
		return pnode, err
	}
	pnode.Children = append(pnode.Children, childNode)

	return pnode, nil
}

func parseUnionResultNode(logger *slog.Logger, unionResultNode []byte) (database_observability.ExplainPlanNode, error) {
	pnode := database_observability.ExplainPlanNode{
		Operation: database_observability.ExplainPlanOutputOperationUnion,
	}

	querySpecifications, _, _, err := jsonparser.Get(unionResultNode, "query_specifications")
	if err != nil {
		return pnode, fmt.Errorf("failed to get query specifications: %w", err)
	}

	_, err = jsonparser.ArrayEach(querySpecifications, func(value []byte, dataType jsonparser.ValueType, offset int, inerr error) {
		queryBlock, _, _, err := jsonparser.Get(value, "query_block")
		if err != nil {
			return
		}
		childNode, err := parseTopLevelPlanNode(logger, queryBlock)
		if err != nil {
			return
		}
		pnode.Children = append(pnode.Children, childNode)
	})
	if err != nil {
		return pnode, err
	}
	return pnode, nil
}

type queryInfo struct {
	schemaName string
	digest     string
	queryText  string
	uniqueKey  string
}

func explainPlanQueryKey(schemaName, digest string) string {
	return fmt.Sprintf("%s:%s", schemaName, digest)
}

func newQueryInfo(schemaName, digest, queryText string) *queryInfo {
	return &queryInfo{
		schemaName: schemaName,
		digest:     digest,
		queryText:  queryText,
		uniqueKey:  explainPlanQueryKey(schemaName, digest),
	}
}

type knownSQLCodes string

const (
	accessDeniedSQLCode knownSQLCodes = "1044"
)

var unrecoverableSQLCodes = []knownSQLCodes{
	accessDeniedSQLCode,
}

type ExplainPlansArguments struct {
	DB              *sql.DB
	ScrapeInterval  time.Duration
	PerScrapeRatio  float64
	InitialLookback time.Time
	ExcludeSchemas  []string
	IncludeSchemas  []string
	EntryHandler    loki.EntryHandler

	// LogWarnings makes the collector read the warnings of each EXPLAIN and log them at debug
	// level. It has no effect unless the log level is debug.
	LogWarnings bool

	Logger *slog.Logger
}

type ExplainPlans struct {
	dbConnection     *sql.DB
	logWarnings      bool
	scrapeInterval   time.Duration
	queryCache       map[string]*queryInfo
	queryDenylist    map[string]struct{}
	excludeSchemas   []string
	includeSchemas   []string
	perScrapeRatio   float64
	currentBatchSize int
	entryHandler     loki.EntryHandler
	lastSeen         time.Time
	lastEmittedAt    map[string]time.Time
	now              func() time.Time
	logger           *slog.Logger
	running          *atomic.Bool
	ctx              context.Context
	cancel           context.CancelFunc
	wg               sync.WaitGroup
}

func NewExplainPlans(args ExplainPlansArguments) (*ExplainPlans, error) {
	return &ExplainPlans{
		dbConnection:   args.DB,
		scrapeInterval: args.ScrapeInterval,
		perScrapeRatio: args.PerScrapeRatio,
		logWarnings:    args.LogWarnings,
		excludeSchemas: args.ExcludeSchemas,
		includeSchemas: args.IncludeSchemas,
		lastSeen:       args.InitialLookback,
		queryCache:     make(map[string]*queryInfo),
		queryDenylist:  make(map[string]struct{}),
		lastEmittedAt:  make(map[string]time.Time),
		now:            time.Now,
		entryHandler:   args.EntryHandler,
		logger:         args.Logger.With("collector", ExplainPlansCollector),
		running:        atomic.NewBool(false),
	}, nil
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

func (c *ExplainPlans) pruneExpiredThrottle() {
	now := c.currentTime()
	for key, last := range c.lastEmittedAt {
		if now.Sub(last) >= database_observability.EmitInterval {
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
	c.pruneExpiredThrottle()

	query := fmt.Sprintf(selectDigestsForExplainPlan, buildSchemaFilterClause(c.excludeSchemas, c.includeSchemas, "SCHEMA_NAME"))
	rs, err := c.dbConnection.QueryContext(ctx, query, c.lastSeen)
	if err != nil {
		c.logger.Error("failed to fetch digests for explain plans", "err", err)
		return err
	}
	defer rs.Close()

	// Populate cache
	for rs.Next() {
		generatedAt := time.Now().Format(time.RFC3339)
		var schemaName, digest, queryText string
		var ls time.Time
		if err = rs.Scan(&schemaName, &digest, &queryText, &ls); err != nil {
			c.logger.Error("failed to scan digest for explain plans", "err", err)
			return err
		}

		qi := newQueryInfo(schemaName, digest, queryText)
		if ls.After(c.lastSeen) {
			c.lastSeen = ls
		}

		if _, ok := c.queryDenylist[qi.uniqueKey]; ok {
			if !c.isThrottled(qi.uniqueKey) {
				err := c.sendExplainPlansOutput(
					schemaName,
					digest,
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

		if c.isThrottled(qi.uniqueKey) {
			continue
		}
		c.queryCache[qi.uniqueKey] = qi
	}

	if err := rs.Err(); err != nil {
		c.logger.Error("failed to iterate digest rows for explain plans", "err", err)
		return err
	}

	// Calculate batch size based on current cache size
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
			delete(c.queryCache, qi.uniqueKey)
			continue
		}
		if processedCount >= c.currentBatchSize {
			break
		}

		if c.processExplainPlan(ctx, qi) {
			c.queryDenylist[qi.uniqueKey] = struct{}{}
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
	logger := c.logger.With("digest", qi.digest)

	if strings.HasSuffix(qi.queryText, "...") {
		err := c.sendExplainPlansOutput(
			qi.schemaName,
			qi.digest,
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

	containsReservedWord, err := database_observability.ContainsReservedKeywords(qi.queryText, database_observability.ExplainReservedWordDenyList, sqllexer.DBMSMySQL)
	if err != nil {
		logger.Error("failed to check for reserved keywords", "err", err)
		err := c.sendExplainPlansOutput(
			qi.schemaName,
			qi.digest,
			generatedAt,
			database_observability.ExplainProcessingResultError,
			fmt.Sprintf("failed to check for reserved keywords: %s", err.Error()),
			nil,
		)
		if err != nil {
			c.logger.Error("failed to send reserved keyword check error explain plan output", "err", err)
		}
		return false
	}

	if containsReservedWord {
		err := c.sendExplainPlansOutput(
			qi.schemaName,
			qi.digest,
			generatedAt,
			database_observability.ExplainProcessingResultSkipped,
			"query contains reserved word",
			nil,
		)
		if err != nil {
			c.logger.Error("failed to send reserved keyword check error explain plan output", "err", err)
		}
		return false
	}

	logger = logger.With("schema_name", qi.schemaName)

	withWarnings := c.logWarnings && logger.Enabled(ctx, slog.LevelDebug)
	byteExplainPlanJSON, warnings, err := c.fetchExplainPlanJSON(ctx, *qi, withWarnings)
	if err != nil {
		logger.Debug("failed to fetch explain plan json bytes", "err", err)
		for _, code := range unrecoverableSQLCodes {
			if strings.Contains(err.Error(), fmt.Sprintf("Error %s", code)) {
				return true
			}
		}
		return false
	}

	if len(byteExplainPlanJSON) == 0 {
		logger.Error("explain plan json bytes is empty")
		return true
	}

	if !utf8.Valid(byteExplainPlanJSON) {
		logger.Error("explain plan json bytes is not valid UTF-8")
		return true
	}

	redactedByteExplainPlanJSON, _, err := redactAttachedConditions(byteExplainPlanJSON)
	if err != nil {
		logger.Error("failed to redact explain plan json", "err", err)
		return true
	}

	msgBlock, msgDatType, _, err := jsonparser.Get(redactedByteExplainPlanJSON, "query_block", "message")
	if err != nil {
		// An explain plan response typically will not have a message field if it is successful.
		if msgDatType != jsonparser.NotExist {
			logger.Error("failed to parse explain plan json", "err", err)
		}
	} else {
		if strings.Contains(string(msgBlock), "no matching row in const table") {
			logger.Debug("explain plan query resulted in no rows, skipping", "message", string(msgBlock))
			return false
		}
	}

	logger.Debug("db native explain plan",
		"db_native_explain_plan", base64.StdEncoding.EncodeToString(redactedByteExplainPlanJSON))

	// The warnings explain plans that the JSON alone cannot, such as an index that cannot be used
	// because of a type or collation conversion. They are only logged, never sent to Loki.
	if len(warnings.List) > 0 {
		// A list of plain structs always marshals.
		warningsJSON, _ := json.Marshal(warnings.List)
		logger.Debug("db native explain warnings",
			"db_native_explain_warnings", string(warningsJSON),
			"truncated", warnings.Truncated)
	}

	explainPlanOutput, genErr := newExplainPlansOutput(logger, byteExplainPlanJSON)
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
		qi.schemaName,
		qi.digest,
		generatedAt,
		database_observability.ExplainProcessingResultSuccess,
		"",
		explainPlanOutput,
	); err != nil {
		c.logger.Error("failed to send explain plan output", "err", err)
	}

	return false
}

// fetchExplainPlanJSON returns the plan of the query. When withWarnings is true it also returns
// the warnings of the EXPLAIN, read on the same connection right after it. A failure to read the
// warnings is logged and leaves the plan untouched.
func (c *ExplainPlans) fetchExplainPlanJSON(ctx context.Context, qi queryInfo, withWarnings bool) ([]byte, explainWarnings, error) {
	conn, err := c.dbConnection.Conn(ctx)
	if err != nil {
		return nil, explainWarnings{}, fmt.Errorf("failed to get connection: %w", err)
	}
	defer conn.Close()

	useStatement := fmt.Sprintf("USE `%s`", qi.schemaName)
	if _, err := conn.ExecContext(ctx, useStatement); err != nil {
		return nil, explainWarnings{}, fmt.Errorf("failed to set schema: %w", err)
	}
	defer func() {
		// Switch to performance_schema to avoid that when the connection
		// is reused by some other collector, it uses the wrong schema.
		_, _ = conn.ExecContext(ctx, "USE `performance_schema`")
	}()

	rsExplain := conn.QueryRowContext(ctx, selectExplainPlanPrefix+qi.queryText)
	if err := rsExplain.Err(); err != nil {
		return nil, explainWarnings{}, fmt.Errorf("failed to run explain plan: %w", err)
	}

	var byteExplainPlanJSON []byte
	if err := rsExplain.Scan(&byteExplainPlanJSON); err != nil {
		return nil, explainWarnings{}, fmt.Errorf("failed to scan explain plan json: %w", err)
	}

	if !withWarnings {
		return byteExplainPlanJSON, explainWarnings{}, nil
	}

	warnings, err := fetchExplainWarnings(ctx, conn)
	if err != nil {
		c.logger.Debug("failed to fetch explain warnings", "digest", qi.digest, "schema_name", qi.schemaName, "err", err)
		return byteExplainPlanJSON, explainWarnings{}, nil
	}

	return byteExplainPlanJSON, warnings, nil
}

func redactAttachedConditions(explainPlanJSON []byte) ([]byte, int, error) {
	parser := parser.NewTiDBSqlParser()
	attachedConditions, err := traverseJSONForAttachedConditions(explainPlanJSON)
	if err != nil {
		return make([]byte, 0), 0, fmt.Errorf("failed to traverse JSON for attached conditions: %w", err)
	}

	for _, condition := range attachedConditions {
		redacted, err := parser.Redact(string(condition))
		if err != nil {
			return make([]byte, 0), 0, fmt.Errorf("failed to redact attached condition: %s error: %w", condition, err)
		}
		explainPlanJSON = bytes.Replace(explainPlanJSON, condition, []byte(redacted), 1)
	}
	return explainPlanJSON, len(attachedConditions), nil
}

func traverseJSONForAttachedConditions(explainPlanJSON []byte) ([][]byte, error) {
	attachedConditions := make([][]byte, 0)

	if condition, _, _, err := jsonparser.Get(explainPlanJSON, "attached_condition"); err == nil {
		attachedConditions = append(attachedConditions, condition)
	}

	err := jsonparser.ObjectEach(explainPlanJSON, func(key []byte, value []byte, dataType jsonparser.ValueType, offset int) error {
		if dataType == jsonparser.Object {
			if ac, err := traverseJSONForAttachedConditions(value); err == nil {
				attachedConditions = append(attachedConditions, ac...)
			}
		}
		if dataType == jsonparser.Array {
			_, err := jsonparser.ArrayEach(value, func(value []byte, dataType jsonparser.ValueType, offset int, err error) {
				if dataType == jsonparser.Object {
					if ac, err := traverseJSONForAttachedConditions(value); err == nil {
						attachedConditions = append(attachedConditions, ac...)
					}
				}
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
	return attachedConditions, err
}
