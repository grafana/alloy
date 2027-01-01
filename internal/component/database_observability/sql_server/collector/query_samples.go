package collector

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	QuerySamplesCollector = "query_samples"
	QUERY_HASH_BYTE_LEN   = 8

	// maxWaitOccurrencesPerRequest bounds the number of distinct wait episodes
	// retained per tracked request. Long-lived, heavily-contended requests can
	// otherwise accumulate one occurrence per poll and flush them as a single
	// synchronous burst of Loki entries when the request finishes.
	maxWaitOccurrencesPerRequest = 1000
)

// QuerySampleTracker is the QueryTracker query_samples admits requests by,
// which also knows the databases query_samples may sample with discovery.
type QuerySampleTracker interface {
	QueryTracker
	// AccessibleDatabases returns the databases returned by query_metrics'
	// latest successful listing. It's empty before the first listing.
	AccessibleDatabases() map[string]struct{}
}

type QuerySamplesArguments struct {
	DB                    *sql.DB
	CollectInterval       time.Duration
	QueryTimeout          time.Duration
	Tracker               QuerySampleTracker
	EntryHandler          loki.EntryHandler
	Logger                *slog.Logger
	DisableQueryRedaction bool
	SampleMinDuration     time.Duration
	WaitEventMinDuration  time.Duration
	MaxSamplesPerQuery    int
	MaxSamplesPerCollect  int
	ExcludeDatabases      []string
	IncludeDatabases      []string
	ExcludeUsers          []string
	IncludeUsers          []string
	ExcludeCurrentUser    bool
	// DiscoverDatabases makes the collector sample the requests of every
	// accessible database the tracker tracks queries for, instead of the
	// connected database only.
	DiscoverDatabases bool
}

type QuerySamples struct {
	dbConnection          *sql.DB
	collectInterval       time.Duration
	queryTimeout          time.Duration
	tracker               QuerySampleTracker
	entryHandler          loki.EntryHandler
	disableQueryRedaction bool
	sampleMinDuration     time.Duration
	waitEventMinDuration  time.Duration
	maxSamplesPerQuery    int
	maxSamplesPerCollect  int
	excludeDatabases      []string
	includeDatabases      []string
	excludeUsers          []string
	includeUsers          []string
	excludeCurrentUser    bool
	discoverDatabases     bool

	logger  *slog.Logger
	running *atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	samples map[querySampleKey]*querySampleState
}

type querySampleRow struct {
	Now               time.Time
	DatabaseName      string
	SessionID         int64
	RequestID         int64
	StartTime         time.Time
	LoginName         sql.NullString
	OriginalLoginName sql.NullString
	HostName          sql.NullString
	ProgramName       sql.NullString
	ClientAddress     sql.NullString
	ClientPort        sql.NullInt64
	QueryHash         string
	CPUTimeMillis     int64
	ElapsedTimeMillis int64
	Reads             int64
	Writes            int64
	LogicalReads      int64
	RowCount          int64
	StatementText     sql.NullString
	ExecContextID     sql.NullInt64
	WaitType          sql.NullString
	WaitDurationMs    sql.NullInt64
	BlockingSessionID sql.NullInt64
	Resource          sql.NullString
}

// querySampleKey identifies a sampled request. It includes the database
// because a request's database follows its session's current database, which
// a batch can change with USE while running the same query_hash.
type querySampleKey struct {
	sessionID  int64
	requestID  int64
	startNanos int64
	database   string
	queryHash  string
}

type querySampleState struct {
	lastRow    querySampleRow
	lastSeenAt time.Time
	waits      queryWaitTracker
	capWarned  bool
}

type queryWaitIdentity struct {
	execContextID     int64
	waitType          string
	resource          string
	blockingSessionID sql.NullInt64
}

type queryWaitOccurrence struct {
	identity queryWaitIdentity
	duration time.Duration
}

type queryWaitTracker struct {
	occurrences []queryWaitOccurrence
	openByTask  map[int64]int
	dropped     int
}

var (
	replicationWaitEventPrefixes = []string{
		"DBMIRROR_",
		"HADR_",
		"PWAIT_HADR",
		"REDO_",
		"REPL_",
		"SE_REPL_",
	}
	replicationWaitEventNames = []string{
		"FCB_REPLICA_READ",
		"FCB_REPLICA_WRITE",
		"REPLICA_WRITE",
		"REPLICA_WRITES",
	}
	networkWaitEventNames = []string{
		"ASYNC_NETWORK_IO",
		"EXTERNAL_SCRIPT_NETWORK_IO",
		"NET_WAITFOR_PACKET",
		"PROXY_NETWORK_IO",
	}
	ioWaitEventPrefixes = []string{
		"ASYNC_IO_COMPLETION",
		"BACKUPBUFFER",
		"BACKUPIO",
		"IO_COMPLETION",
		"PAGEIOLATCH_",
		"WRITE_COMPLETION",
	}
	ioWaitEventNames = []string{
		"DISKIO_SUSPEND",
		"LOGBUFFER",
		"LOGMGR",
		"LOGMGR_FLUSH",
		"WRITELOG",
	}
	engineWaitEventPrefixes = []string{
		"CXSYNC_",
		"LATCH_",
		"PAGELATCH_",
		"RESOURCE_SEMAPHORE",
	}
	engineWaitEventNames = []string{
		"CXCONSUMER",
		"CXPACKET",
		"EXCHANGE",
		"SOS_SCHEDULER_YIELD",
		"THREADPOOL",
	}
)

func newQueryWaitTracker() queryWaitTracker {
	return queryWaitTracker{openByTask: make(map[int64]int)}
}

func NewQuerySamples(args QuerySamplesArguments) (*QuerySamples, error) {
	return &QuerySamples{
		dbConnection:          args.DB,
		collectInterval:       args.CollectInterval,
		queryTimeout:          queryTimeoutOrDefault(args.QueryTimeout),
		tracker:               args.Tracker,
		entryHandler:          args.EntryHandler,
		disableQueryRedaction: args.DisableQueryRedaction,
		sampleMinDuration:     args.SampleMinDuration,
		waitEventMinDuration:  args.WaitEventMinDuration,
		maxSamplesPerQuery:    args.MaxSamplesPerQuery,
		maxSamplesPerCollect:  args.MaxSamplesPerCollect,
		excludeDatabases:      database_observability.MergeExclusions(excludedDatabases, args.ExcludeDatabases),
		includeDatabases:      args.IncludeDatabases,
		excludeUsers:          uniqueSorted(args.ExcludeUsers),
		includeUsers:          args.IncludeUsers,
		excludeCurrentUser:    args.ExcludeCurrentUser,
		discoverDatabases:     args.DiscoverDatabases,
		logger:                args.Logger.With("collector", QuerySamplesCollector),
		running:               atomic.NewBool(false),
		samples:               make(map[querySampleKey]*querySampleState),
	}, nil
}

func (c *QuerySamples) Name() string {
	return QuerySamplesCollector
}

func (c *QuerySamples) Start(ctx context.Context) error {
	if c.disableQueryRedaction {
		c.logger.Warn("collector started with query redaction disabled. SQL text in query samples may include query parameters.")
	} else {
		c.logger.Debug("collector started")
	}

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
			}
		}
	})

	return nil
}

func (c *QuerySamples) Stopped() bool {
	return !c.running.Load()
}

func (c *QuerySamples) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
}

func (c *QuerySamples) collect(ctx context.Context) error {
	if c.tracker == nil {
		c.logger.Error("no query tracker available, skipping collection")
		return nil
	}

	// tracked holds the registered query_hashes of each database sampled this
	// cycle. Without discovery, only the connected database is sampled, and
	// the statement filters requests to it with DB_ID().
	var tracked map[string][]string
	if c.discoverDatabases {
		// The tracker keeps a database's query_hashes for its whole TTL
		// window, but a database the latest listing didn't return, for
		// example because the login lost access to it, mustn't be sampled
		// any longer. Its admitted requests are dropped without being
		// emitted.
		accessible := c.tracker.AccessibleDatabases()
		tracked = make(map[string][]string)
		for database, hashes := range c.tracker.GetTrackedQueries() {
			if _, ok := accessible[database]; ok && !c.databaseExcluded(database) {
				tracked[database] = hashes
			}
		}
		for key := range c.samples {
			if _, ok := accessible[key.database]; !ok {
				delete(c.samples, key)
			}
		}
	} else {
		target, ok := checkQueryStoreState(ctx, c.dbConnection, c.queryTimeout, c.logger)
		if !ok {
			return nil
		}
		if c.databaseExcluded(target.database) {
			return nil
		}
		tracked = map[string][]string{target.database: c.tracker.GetQueryHashes(target.database)}
	}

	registrySet := make(map[queryMetricsKey]struct{})
	var candidateHashes []string
	for database, hashes := range tracked {
		for _, queryHash := range hashes {
			registrySet[queryMetricsKey{database: database, queryHash: queryHash}] = struct{}{}
		}
		candidateHashes = append(candidateHashes, hashes...)
	}

	// Keep hashes for requests admitted by an earlier registry snapshot pinned
	// until those requests disappear, along with their database when discovery
	// samples several. Rows for new requests whose (database, query_hash) is
	// pinned but no longer registered are rejected below.
	pinnedDatabases := make(map[string]struct{})
	for _, state := range c.samples {
		database := state.lastRow.DatabaseName
		if _, ok := tracked[database]; !ok {
			if !c.discoverDatabases || c.databaseExcluded(database) {
				continue
			}
			pinnedDatabases[database] = struct{}{}
		}
		candidateHashes = append(candidateHashes, state.lastRow.QueryHash)
	}
	if len(candidateHashes) == 0 {
		return nil
	}

	// TODO(cristian): GetQueryHashes returns TTL-retained hashes and can exceed
	// query_metrics.statements_limit. Introduce an exact latest-top-N snapshot
	// before relying on the tracker as a strict admission bound.
	var (
		query string
		args  []any
		err   error
	)
	if c.discoverDatabases {
		databases := slices.Collect(maps.Keys(tracked))
		for database := range pinnedDatabases {
			databases = append(databases, database)
		}
		query, args, err = buildDatabasesQuerySamplesStatement(databases, candidateHashes, c.excludeUsers, c.includeUsers, c.excludeCurrentUser)
	} else {
		query, args, err = buildQuerySamplesStatement(candidateHashes, c.excludeUsers, c.includeUsers, c.excludeCurrentUser)
	}
	if err != nil {
		return err
	}

	var snapshot []querySampleRow
	err = withQueryTimeout(ctx, c.queryTimeout, func(queryCtx context.Context) error {
		rows, err := c.dbConnection.QueryContext(queryCtx, query, args...)
		if err != nil {
			return fmt.Errorf("failed to query SQL Server activity: %w", err)
		}
		defer rows.Close()

		for rows.Next() {
			row, err := scanQuerySampleRow(rows)
			if err != nil {
				return fmt.Errorf("failed to scan SQL Server activity: %w", err)
			}
			snapshot = append(snapshot, row)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("failed to read SQL Server activity: %w", err)
		}
		return nil
	})
	if err != nil {
		return err
	}

	c.applySnapshot(snapshot, registrySet)
	return nil
}

func scanQuerySampleRow(rows *sql.Rows) (querySampleRow, error) {
	var row querySampleRow
	var queryHash []byte
	err := rows.Scan(
		&row.Now,
		&row.DatabaseName,
		&row.SessionID,
		&row.RequestID,
		&row.StartTime,
		&row.LoginName,
		&row.OriginalLoginName,
		&row.HostName,
		&row.ProgramName,
		&row.ClientAddress,
		&row.ClientPort,
		&queryHash,
		&row.CPUTimeMillis,
		&row.ElapsedTimeMillis,
		&row.Reads,
		&row.Writes,
		&row.LogicalReads,
		&row.RowCount,
		&row.StatementText,
		&row.ExecContextID,
		&row.WaitType,
		&row.WaitDurationMs,
		&row.BlockingSessionID,
		&row.Resource,
	)
	if err != nil {
		return querySampleRow{}, err
	}

	row.QueryHash, err = formatQueryHash(queryHash)
	if err != nil {
		return querySampleRow{}, err
	}
	return row, nil
}

func (c *QuerySamples) applySnapshot(snapshot []querySampleRow, registrySet map[queryMetricsKey]struct{}) {
	activeKeys := make(map[querySampleKey]struct{})
	seenWaitTasks := make(map[querySampleKey]map[int64]struct{})

	for _, row := range snapshot {
		key := newQuerySampleKey(row)
		state, admitted := c.samples[key]
		if !admitted {
			if _, registered := registrySet[queryMetricsKey{database: row.DatabaseName, queryHash: row.QueryHash}]; !registered {
				continue
			}
			state = &querySampleState{waits: newQueryWaitTracker()}
			c.samples[key] = state
		}

		state.lastRow = row
		state.lastSeenAt = row.Now
		activeKeys[key] = struct{}{}

		if row.ExecContextID.Valid && row.WaitType.Valid && row.WaitDurationMs.Valid {
			seen := seenWaitTasks[key]
			if seen == nil {
				seen = make(map[int64]struct{})
				seenWaitTasks[key] = seen
			}
			seen[row.ExecContextID.Int64] = struct{}{}
			if state.waits.observe(row) && !state.capWarned {
				state.capWarned = true
				c.logger.Warn(
					"wait occurrence cap reached; dropping further wait episodes for request",
					"database", row.DatabaseName,
					"session_id", row.SessionID,
					"request_id", row.RequestID,
					"query_hash", row.QueryHash,
					"cap", maxWaitOccurrencesPerRequest,
				)
			}
		}
	}

	for key := range activeKeys {
		c.samples[key].waits.closeMissing(seenWaitTasks[key])
	}

	type completedSample struct {
		key   querySampleKey
		state *querySampleState
	}

	var completed []completedSample
	for key, state := range c.samples {
		if _, active := activeKeys[key]; active {
			continue
		}
		delete(c.samples, key)
		if c.sampleMinDuration > 0 && time.Duration(state.lastRow.ElapsedTimeMillis)*time.Millisecond < c.sampleMinDuration {
			continue
		}
		completed = append(completed, completedSample{key: key, state: state})
	}

	slices.SortFunc(completed, func(a, b completedSample) int {
		if diff := cmp.Compare(b.state.lastRow.ElapsedTimeMillis, a.state.lastRow.ElapsedTimeMillis); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(b.state.lastRow.CPUTimeMillis, a.state.lastRow.CPUTimeMillis); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.key.startNanos, b.key.startNanos); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.key.sessionID, b.key.sessionID); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.key.requestID, b.key.requestID); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.key.database, b.key.database); diff != 0 {
			return diff
		}
		return cmp.Compare(a.key.queryHash, b.key.queryHash)
	})

	var emittedTotal int
	var emittedPerQuery map[queryMetricsKey]int
	if c.maxSamplesPerQuery > 0 {
		emittedPerQuery = make(map[queryMetricsKey]int)
	}

	for _, candidate := range completed {
		if c.maxSamplesPerCollect > 0 && emittedTotal >= c.maxSamplesPerCollect {
			break
		}
		if c.maxSamplesPerQuery > 0 {
			qKey := queryMetricsKey{
				database:  candidate.state.lastRow.DatabaseName,
				queryHash: candidate.state.lastRow.QueryHash,
			}
			if emittedPerQuery[qKey] >= c.maxSamplesPerQuery {
				continue
			}
			emittedPerQuery[qKey]++
		}
		emittedTotal++
		c.emitSample(candidate.state)
	}
}

func newQuerySampleKey(row querySampleRow) querySampleKey {
	return querySampleKey{
		sessionID:  row.SessionID,
		requestID:  row.RequestID,
		startNanos: row.StartTime.UnixNano(),
		database:   row.DatabaseName,
		queryHash:  row.QueryHash,
	}
}

func (t *queryWaitTracker) observe(row querySampleRow) bool {
	duration := time.Duration(row.WaitDurationMs.Int64) * time.Millisecond
	if duration < 0 {
		duration = 0
	}
	identity := queryWaitIdentity{
		execContextID:     row.ExecContextID.Int64,
		waitType:          row.WaitType.String,
		resource:          row.Resource.String,
		blockingSessionID: row.BlockingSessionID,
	}

	if occurrenceIdx, ok := t.openByTask[identity.execContextID]; ok {
		occurrence := &t.occurrences[occurrenceIdx]
		if occurrence.identity == identity && duration >= occurrence.duration {
			occurrence.duration = duration
			return false
		}
		delete(t.openByTask, identity.execContextID)
	}

	if len(t.occurrences) >= maxWaitOccurrencesPerRequest {
		t.dropped++
		return true
	}

	t.occurrences = append(t.occurrences, queryWaitOccurrence{
		identity: identity,
		duration: duration,
	})
	t.openByTask[identity.execContextID] = len(t.occurrences) - 1
	return false
}

func (t *queryWaitTracker) closeMissing(seen map[int64]struct{}) {
	for taskID := range t.openByTask {
		if _, ok := seen[taskID]; !ok {
			delete(t.openByTask, taskID)
		}
	}
}

func (c *QuerySamples) emitSample(state *querySampleState) {
	timestamp := state.lastSeenAt.UnixNano()
	if !state.lastRow.StartTime.IsZero() {
		timestamp = state.lastRow.StartTime.UnixNano()
	}
	c.entryHandler.Chan() <- database_observability.BuildLokiEntryWithTimestamp(
		logging.LevelInfo,
		database_observability.OP_QUERY_SAMPLE,
		c.buildQuerySampleLine(state.lastRow),
		timestamp,
	)

	for _, wait := range state.waits.occurrences {
		if wait.identity.waitType == "" {
			continue
		}
		if c.waitEventMinDuration > 0 && wait.duration < c.waitEventMinDuration {
			continue
		}
		c.entryHandler.Chan() <- database_observability.BuildLokiEntryWithTimestamp(
			logging.LevelInfo,
			database_observability.OP_WAIT_EVENT_V2,
			c.buildWaitEventLine(state.lastRow, wait),
			timestamp,
		)
	}
}

func (c *QuerySamples) buildQuerySampleLine(row querySampleRow) string {
	line := fmt.Sprintf(
		`database=%s user=%s original_login=%s host=%s program=%s client_address=%s`,
		strconv.Quote(row.DatabaseName),
		strconv.Quote(row.LoginName.String),
		strconv.Quote(row.OriginalLoginName.String),
		strconv.Quote(row.HostName.String),
		strconv.Quote(row.ProgramName.String),
		strconv.Quote(row.ClientAddress.String),
	)
	if row.ClientPort.Valid {
		line += fmt.Sprintf(` client_port="%d"`, row.ClientPort.Int64)
	}
	line += fmt.Sprintf(
		` session_id="%d" request_id="%d" query_hash=%s cpu_time="%dms" elapsed_time=%q elapsed_time_ms="%d" reads="%d" writes="%d" logical_reads="%d" row_count="%d"`,
		row.SessionID,
		row.RequestID,
		strconv.Quote(row.QueryHash),
		row.CPUTimeMillis,
		(time.Duration(row.ElapsedTimeMillis) * time.Millisecond).String(),
		row.ElapsedTimeMillis,
		row.Reads,
		row.Writes,
		row.LogicalReads,
		row.RowCount,
	)

	if row.StatementText.Valid {
		if traceparent := database_observability.TryExtractTraceParent(row.StatementText.String); traceparent != "" {
			line += " traceparent=" + strconv.Quote(traceparent)
		}
		if c.disableQueryRedaction {
			line += " query=" + strconv.Quote(row.StatementText.String)
		}
	}
	return line
}

func (c *QuerySamples) buildWaitEventLine(row querySampleRow, wait queryWaitOccurrence) string {
	line := fmt.Sprintf(
		`database=%s user=%s session_id="%d" request_id="%d" exec_context_id="%d" query_hash=%s wait_event_type=%s wait_event_name=%s`,
		strconv.Quote(row.DatabaseName),
		strconv.Quote(row.LoginName.String),
		row.SessionID,
		row.RequestID,
		wait.identity.execContextID,
		strconv.Quote(row.QueryHash),
		strconv.Quote(classifySQLServerWaitEventType(wait.identity.waitType)),
		strconv.Quote(wait.identity.waitType),
	)
	if wait.identity.blockingSessionID.Valid {
		line += fmt.Sprintf(` blocking_session_id="%d"`, wait.identity.blockingSessionID.Int64)
	}
	return line + fmt.Sprintf(` wait_time=%s`, strconv.Quote(wait.duration.String()))
}

// buildQuerySamplesStatement returns the statement that samples the requests
// running the given query_hashes in the connected database.
func buildQuerySamplesStatement(hashes, excludedUsers, includedUsers []string, excludeCurrentUser bool) (string, []any, error) {
	return buildQuerySamplesStatementForDatabases(nil, hashes, excludedUsers, includedUsers, excludeCurrentUser)
}

// buildDatabasesQuerySamplesStatement returns the statement that samples the
// requests running the given query_hashes in any of the given databases.
func buildDatabasesQuerySamplesStatement(databases, hashes, excludedUsers, includedUsers []string, excludeCurrentUser bool) (string, []any, error) {
	if len(databases) == 0 {
		return "", nil, fmt.Errorf("cannot build query samples statement without databases")
	}
	return buildQuerySamplesStatementForDatabases(databases, hashes, excludedUsers, includedUsers, excludeCurrentUser)
}

// buildQuerySamplesStatementForDatabases fills selectQuerySamplesTemplate. An
// empty databases filters requests to the connected database.
func buildQuerySamplesStatementForDatabases(databases, hashes, excludedUsers, includedUsers []string, excludeCurrentUser bool) (string, []any, error) {
	hashes = uniqueSorted(hashes)
	databases = uniqueSorted(databases)
	hashPlaceholders := make([]string, 0, len(hashes))
	args := make([]any, 0, len(databases)+len(hashes)+len(excludedUsers)+len(includedUsers))

	databaseClause := "r.database_id = DB_ID()"
	if len(databases) > 0 {
		databasePlaceholders := make([]string, 0, len(databases))
		for i, database := range databases {
			name := fmt.Sprintf("d%d", i)
			databasePlaceholders = append(databasePlaceholders, "@"+name)
			args = append(args, sql.Named(name, database))
		}
		databaseClause = fmt.Sprintf("DB_NAME(r.database_id) IN (%s)", strings.Join(databasePlaceholders, ", "))
	}

	for i, queryHash := range hashes {
		raw, err := hex.DecodeString(queryHash)
		if err != nil {
			return "", nil, fmt.Errorf("failed to decode tracked query hash %q: %w", queryHash, err)
		}
		if len(raw) != QUERY_HASH_BYTE_LEN {
			return "", nil, fmt.Errorf("invalid tracked query hash length %d for %q, expected %d bytes", len(raw), queryHash, QUERY_HASH_BYTE_LEN)
		}
		name := fmt.Sprintf("h%d", i)
		hashPlaceholders = append(hashPlaceholders, "@"+name)
		args = append(args, sql.Named(name, raw))
	}
	if len(hashPlaceholders) == 0 {
		return "", nil, fmt.Errorf("cannot build query samples statement without query hashes")
	}

	userClause := ""
	if len(excludedUsers) > 0 {
		userPlaceholders := make([]string, 0, len(excludedUsers))
		for i, user := range excludedUsers {
			name := fmt.Sprintf("u%d", i)
			userPlaceholders = append(userPlaceholders, "@"+name)
			args = append(args, sql.Named(name, user))
		}
		userClause = fmt.Sprintf("AND s.original_login_name NOT IN (%s)", strings.Join(userPlaceholders, ", "))
	}
	if len(includedUsers) > 0 {
		userPlaceholders := make([]string, 0, len(includedUsers))
		for i, user := range includedUsers {
			name := fmt.Sprintf("iu%d", i)
			userPlaceholders = append(userPlaceholders, "@"+name)
			args = append(args, sql.Named(name, user))
		}
		inClause := fmt.Sprintf("AND s.original_login_name IN (%s)", strings.Join(userPlaceholders, ", "))
		if userClause != "" {
			userClause += " " + inClause
		} else {
			userClause = inClause
		}
	}

	args = append(args, sql.Named("exclude_current_user", excludeCurrentUser), sql.Named("collector_app_name", AppName), sql.Named("collector_marker", QueryMarker))

	return fmt.Sprintf(selectQuerySamplesTemplate, databaseClause, strings.Join(hashPlaceholders, ", "), userClause), args, nil
}

func uniqueSorted(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	values = slices.Clone(values)
	slices.Sort(values)
	return slices.Compact(values)
}

func (c *QuerySamples) databaseExcluded(database string) bool {
	for _, excluded := range c.excludeDatabases {
		if strings.EqualFold(database, excluded) {
			return true
		}
	}
	if len(c.includeDatabases) > 0 {
		for _, included := range c.includeDatabases {
			if strings.EqualFold(database, included) {
				return false
			}
		}
		return true
	}
	return false
}

func classifySQLServerWaitEventType(waitType string) string {
	waitType = strings.ToUpper(waitType)

	if hasAnyPrefix(waitType, replicationWaitEventPrefixes...) || hasAnyValue(waitType, replicationWaitEventNames...) {
		return database_observability.WAIT_EVENT_TYPE_REPLICATION
	}
	if strings.HasPrefix(waitType, "LCK_M_") {
		return database_observability.WAIT_EVENT_TYPE_LOCK
	}
	if hasAnyValue(waitType, networkWaitEventNames...) {
		return database_observability.WAIT_EVENT_TYPE_NETWORK
	}
	if hasAnyPrefix(waitType, ioWaitEventPrefixes...) || hasAnyValue(waitType, ioWaitEventNames...) {
		return database_observability.WAIT_EVENT_TYPE_IO
	}
	if hasAnyPrefix(waitType, engineWaitEventPrefixes...) || hasAnyValue(waitType, engineWaitEventNames...) {
		return database_observability.WAIT_EVENT_TYPE_ENGINE
	}
	return database_observability.WAIT_EVENT_TYPE_OTHER
}

func hasAnyPrefix(value string, prefixes ...string) bool {
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			return true
		}
	}
	return false
}

func hasAnyValue(value string, values ...string) bool {
	return slices.Contains(values, value)
}
