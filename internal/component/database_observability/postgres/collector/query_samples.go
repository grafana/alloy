package collector

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/golang-lru/v2/expirable"
	"github.com/lib/pq"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/component/database_observability/postgres/fingerprint"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const (
	QuerySamplesCollector = "query_samples"
)

const (
	stateActive         = "active"
	stateIdle           = "idle"
	stateIdleTxnAborted = "idle in transaction (aborted)"
)

const selectPgStatActivity = `
	SELECT
		clock_timestamp() as now,
		d.datname,
		s.pid,
		s.leader_pid,
		s.usename,
		s.application_name,
		s.client_addr,
		s.client_port,
		s.backend_type,
		s.backend_start,
		s.backend_xid,
		s.backend_xmin,
		s.xact_start,
		s.state,
		s.state_change,
		s.wait_event_type,
		s.wait_event,
		pg_blocking_pids(s.pid) as blocked_by_pids,
		s.query_start,
		s.query_id,
		s.query
	FROM pg_stat_activity s
		JOIN pg_database d ON s.datid = d.oid AND NOT d.datistemplate AND d.datallowconn
	WHERE
		s.pid != pg_backend_pid() AND
		(
			s.backend_type != 'client backend' OR
			(
				coalesce(TRIM(s.query), '') != '' AND
				s.query_id != 0
			)
		)
		AND d.datname NOT IN %s
		%s
		%s
`

const excludeCurrentUserClause = `AND s.usesysid != (select oid from pg_roles where rolname = current_user)`

type QuerySamplesInfo struct {
	DatabaseName    sql.NullString
	DatabaseID      int
	PID             int
	LeaderPID       sql.NullInt64
	UserSysID       int
	Username        sql.NullString
	ApplicationName sql.NullString
	ClientAddr      sql.NullString
	ClientPort      sql.NullInt32
	StateChange     sql.NullTime
	Now             time.Time
	BackendStart    sql.NullTime
	XactStart       sql.NullTime
	QueryStart      sql.NullTime
	WaitEventType   sql.NullString
	WaitEvent       sql.NullString
	State           sql.NullString
	BackendType     sql.NullString
	BackendXID      sql.NullInt64
	BackendXmin     sql.NullInt64
	QueryID         sql.NullInt64
	Query           sql.NullString
	BlockedByPIDs   pq.Int64Array
}

type QuerySamplesArguments struct {
	DB                            *sql.DB
	CollectInterval               time.Duration
	ExcludeDatabases              []string
	IncludeDatabases              []string
	ExcludeUsers                  []string
	IncludeUsers                  []string
	EntryHandler                  loki.EntryHandler
	Logger                        *slog.Logger
	DisableQueryRedaction         bool
	ExcludeCurrentUser            bool
	EnablePreClassifiedWaitEvents bool
	MaxSamplesPerQuery            int
	MaxSamplesPerCollect          int
}

type QuerySamples struct {
	dbConnection                  *sql.DB
	collectInterval               time.Duration
	excludeDatabases              []string
	includeDatabases              []string
	excludeUsers                  []string
	includeUsers                  []string
	entryHandler                  loki.EntryHandler
	disableQueryRedaction         bool
	excludeCurrentUser            bool
	enablePreClassifiedWaitEvents bool
	maxSamplesPerQuery            int
	maxSamplesPerCollect          int

	logger  *slog.Logger
	running *atomic.Bool
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup

	// in-memory state of running samples
	samples map[SampleKey]*SampleState
	// keep track of idle keys that were already emitted to avoid duplicates
	idleEmitted *expirable.LRU[SampleKey, struct{}]
}

// SampleKey uses (PID, QueryID, QueryStartNs) so concurrent executions of the same
// query across backends/transactions are uniquely tracked between scrapes.
type SampleKey struct {
	PID          int
	QueryID      int64
	QueryStartNs int64
}

func newSampleKey(pid int, queryID int64, queryStart sql.NullTime) SampleKey {
	key := SampleKey{PID: pid, QueryID: queryID, QueryStartNs: 0}
	if queryStart.Valid {
		key.QueryStartNs = queryStart.Time.UnixNano()
	}
	return key
}

// SampleState buffers per-sample state across scrapes and is emitted once the
// query turns idle or disappears, avoiding partial/duplicate emissions.
type SampleState struct {
	LastRow     QuerySamplesInfo
	LastSeenAt  time.Time
	LastCpuTime string // last cpu_time observed under CPU condition
	tracker     WaitEventTracker
	// EndAt is the time we determined the sample ended (idle transition
	// or when it was only observed idle), used to compute the xact_time
	// and query_time durations on the emitted query_sample entry.
	EndAt sql.NullTime
}

type querySampleQueryKey struct {
	database    string
	queryID     int64
	fingerprint string
}

func (s *SampleState) updateCpuTime(sample QuerySamplesInfo) {
	if !sample.WaitEventType.Valid && !sample.WaitEvent.Valid && sample.State.String == stateActive {
		s.LastCpuTime = calculateDuration(sample.StateChange, sample.Now)
	}
}

// setEndedAt sets EndAt and LastSeenAt based on the sample's state change or clock_timestamp if not available
func (s *SampleState) setEndedAt(sample QuerySamplesInfo) {
	if sample.StateChange.Valid {
		s.EndAt = sample.StateChange
		s.LastSeenAt = sample.StateChange.Time
		return
	}
	s.EndAt = sql.NullTime{Time: sample.Now, Valid: true}
	s.LastSeenAt = sample.Now
}

// WaitEventTracker coalesces consecutive identical wait events
// to reduce log volume while preserving timing.
type WaitEventTracker struct {
	waitEvents []WaitEventOccurrence
	openIdx    int // -1 means none open
}

func newWaitEventTracker() WaitEventTracker {
	return WaitEventTracker{waitEvents: []WaitEventOccurrence{}, openIdx: -1}
}

func (t *WaitEventTracker) CloseOpen()                        { t.openIdx = -1 }
func (t *WaitEventTracker) WaitEvents() []WaitEventOccurrence { return t.waitEvents }

// WaitEventOccurrence tracks a continuous occurrence of the same wait event
// with the same blocked_by_pids set. wait_time at emit time is
// LastTimestamp - waitStartedAt; waitStartedAt is anchored on state_change
// but offset to priorLastSeen when a prior wait identity ended before this
// one began (PG's state_change is stable across wait_event changes, so
// without the offset every secondary occurrence would re-credit the full
// state duration).
type WaitEventOccurrence struct {
	WaitEventType string
	WaitEvent     string
	BlockedByPIDs []int64 // normalized set (sorted, unique)
	LastState     string
	LastTimestamp time.Time
	waitStartedAt time.Time
}

// WaitEventIdentity defines the identity of a wait-event occurrence (type, event, blocked_by set)
type WaitEventIdentity struct {
	eventType string
	event     string
	blockedBy []int64 // normalized
}

func (w WaitEventIdentity) Equal(other WaitEventIdentity) bool {
	if w.eventType != other.eventType || w.event != other.event {
		return false
	}
	return equalPIDSets(w.blockedBy, other.blockedBy)
}

func NewQuerySamples(args QuerySamplesArguments) (*QuerySamples, error) {
	const emittedCacheSize = 1000 // pg_stat_statements default max number of statements to track
	const emittedCacheTTL = 10 * time.Minute

	return &QuerySamples{
		dbConnection:                  args.DB,
		collectInterval:               args.CollectInterval,
		excludeDatabases:              args.ExcludeDatabases,
		includeDatabases:              args.IncludeDatabases,
		excludeUsers:                  args.ExcludeUsers,
		includeUsers:                  args.IncludeUsers,
		entryHandler:                  args.EntryHandler,
		disableQueryRedaction:         args.DisableQueryRedaction,
		excludeCurrentUser:            args.ExcludeCurrentUser,
		enablePreClassifiedWaitEvents: args.EnablePreClassifiedWaitEvents,
		maxSamplesPerQuery:            args.MaxSamplesPerQuery,
		maxSamplesPerCollect:          args.MaxSamplesPerCollect,
		logger:                        args.Logger.With("collector", QuerySamplesCollector),
		running:                       &atomic.Bool{},
		samples:                       map[SampleKey]*SampleState{},
		idleEmitted:                   expirable.NewLRU[SampleKey, struct{}](emittedCacheSize, nil, emittedCacheTTL),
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
	ctx, cancel := context.WithCancel(ctx)
	c.ctx = ctx
	c.cancel = cancel

	c.wg.Go(func() {
		defer c.running.Store(false)

		ticker := time.NewTicker(c.collectInterval)
		defer ticker.Stop()

		for {
			if err := c.fetchQuerySample(c.ctx); err != nil {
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

func (c *QuerySamples) Stopped() bool {
	return !c.running.Load()
}

func (c *QuerySamples) Stop() {
	if c.cancel != nil {
		c.cancel()
	}
	c.wg.Wait()
}

func (c *QuerySamples) fetchQuerySample(ctx context.Context) error {
	excludeCurrentUserClauseField := ""
	if c.excludeCurrentUser {
		excludeCurrentUserClauseField = excludeCurrentUserClause
	}

	databasesClause := buildDatabaseFilterClause(c.excludeDatabases, c.includeDatabases, "d.datname")
	usersClause := buildUserFilterClause(c.excludeUsers, c.includeUsers, "s.usename")
	// nosemgrep: go.lang.security.audit.database.string-formatted-query.string-formatted-query
	query := fmt.Sprintf(selectPgStatActivity, databasesClause, excludeCurrentUserClauseField, usersClause) // #nosec G201 -- filter values are quote-escaped before interpolation
	rows, err := c.dbConnection.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("failed to query pg_stat_activity: %w", err)
	}

	defer rows.Close()

	activeKeys := map[SampleKey]struct{}{}

	for rows.Next() {
		sample, scanErr := c.scanRow(rows)
		if scanErr != nil {
			c.logger.Error("failed to scan pg_stat_activity", "err", scanErr)
			continue
		}

		key, procErr := c.processRow(sample)
		if procErr != nil {
			c.logger.Debug("invalid pg_stat_activity set", "queryid", sample.QueryID.Int64, "err", procErr)
			continue
		}

		// Handle idle states specially: emit finalized sample once
		if isIdleState(sample.State.String) {
			if st, hadActive := c.samples[key]; hadActive {
				st.setEndedAt(sample)
				st.LastRow.State = sample.State
				c.idleEmitted.Add(key, struct{}{}) // is actually emitted or dropped at the end of the loop
			} else if _, already := c.idleEmitted.Get(key); !already {
				// new idle sample not yet seen -> create a new sample state to track and emit it
				newIdleState := &SampleState{LastRow: sample, tracker: newWaitEventTracker()}
				newIdleState.setEndedAt(sample)
				newIdleState.LastRow.State = sample.State
				c.samples[key] = newIdleState
				c.idleEmitted.Add(key, struct{}{}) // is actually emitted or dropped at the end of the loop
			}
			continue
		}

		// Non-idle: keep tracking as active
		c.upsertActiveSample(key, sample)
		activeKeys[key] = struct{}{}
		continue
	}

	if err := rows.Err(); err != nil {
		c.logger.Error("failed to iterate pg_stat_activity rows", "err", err)
		return err
	}

	var completed []*SampleState
	for key, st := range c.samples {
		if _, stillActive := activeKeys[key]; stillActive && !st.EndAt.Valid {
			continue
		}

		delete(c.samples, key)
		completed = append(completed, st)
	}
	c.emitSamplesWithLimits(completed)
	return nil
}

func (c *QuerySamples) emitSamplesWithLimits(samples []*SampleState) {
	if c.maxSamplesPerQuery == 0 && c.maxSamplesPerCollect == 0 {
		for _, sample := range samples {
			c.emitSample(sample)
		}
		return
	}

	slices.SortFunc(samples, func(a, b *SampleState) int {
		if diff := cmp.Compare(querySampleDuration(b), querySampleDuration(a)); diff != 0 {
			return diff
		}
		aCPUTime, _ := time.ParseDuration(a.LastCpuTime)
		bCPUTime, _ := time.ParseDuration(b.LastCpuTime)
		if diff := cmp.Compare(bCPUTime, aCPUTime); diff != 0 {
			return diff
		}
		if diff := a.LastRow.QueryStart.Time.Compare(b.LastRow.QueryStart.Time); diff != 0 {
			return diff
		}
		if diff := cmp.Compare(a.LastRow.PID, b.LastRow.PID); diff != 0 {
			return diff
		}
		return cmp.Compare(a.LastRow.QueryID.Int64, b.LastRow.QueryID.Int64)
	})

	var emittedTotal int
	var emittedPerQuery map[querySampleQueryKey]int
	if c.maxSamplesPerQuery > 0 {
		emittedPerQuery = make(map[querySampleQueryKey]int)
	}

	for _, sample := range samples {
		if c.maxSamplesPerCollect > 0 && emittedTotal >= c.maxSamplesPerCollect {
			break
		}
		if c.maxSamplesPerQuery > 0 {
			key := sample.queryKey()
			if key.queryID != 0 || key.fingerprint != "" {
				if emittedPerQuery[key] >= c.maxSamplesPerQuery {
					continue
				}
				emittedPerQuery[key]++
			}
		}
		emittedTotal++
		c.emitSample(sample)
	}
}

func (s *SampleState) queryKey() querySampleQueryKey {
	row := &s.LastRow
	key := querySampleQueryKey{database: row.DatabaseName.String, queryID: row.QueryID.Int64}
	if fingerprint.Supported() && row.Query.Valid && strings.TrimSpace(row.Query.String) != "" {
		if fp, err := fingerprint.Fingerprint(row.Query.String); err == nil {
			key.fingerprint = fp
		}
	}
	return key
}

func querySampleDuration(state *SampleState) time.Duration {
	if !state.LastRow.QueryStart.Valid {
		return 0
	}

	end := state.LastRow.Now
	if state.EndAt.Valid {
		end = state.EndAt.Time
	}
	return end.Sub(state.LastRow.QueryStart.Time)
}

func (c *QuerySamples) scanRow(rows *sql.Rows) (QuerySamplesInfo, error) {
	sample := QuerySamplesInfo{}
	scanArgs := []any{
		&sample.Now,
		&sample.DatabaseName,
		&sample.PID,
		&sample.LeaderPID,
		&sample.Username,
		&sample.ApplicationName,
		&sample.ClientAddr,
		&sample.ClientPort,
		&sample.BackendType,
		&sample.BackendStart,
		&sample.BackendXID,
		&sample.BackendXmin,
		&sample.XactStart,
		&sample.State,
		&sample.StateChange,
		&sample.WaitEventType,
		&sample.WaitEvent,
		&sample.BlockedByPIDs,
		&sample.QueryStart,
		&sample.QueryID,
		&sample.Query,
	}
	err := rows.Scan(scanArgs...)
	return sample, err
}

func (c *QuerySamples) processRow(sample QuerySamplesInfo) (SampleKey, error) {
	if err := c.validateQuerySample(sample); err != nil {
		return SampleKey{}, err
	}
	key := newSampleKey(sample.PID, sample.QueryID.Int64, sample.QueryStart)
	return key, nil
}

func (c *QuerySamples) validateQuerySample(sample QuerySamplesInfo) error {
	if sample.Query.Valid && sample.Query.String == "<insufficient privilege>" {
		return fmt.Errorf("insufficient privilege to access query sample set: %+v", sample)
	}

	if !sample.DatabaseName.Valid {
		return fmt.Errorf("database name is not valid. sample set: %+v", sample)
	}

	return nil
}

func (c *QuerySamples) upsertActiveSample(key SampleKey, sample QuerySamplesInfo) {
	state, existed := c.samples[key]
	if !existed {
		state = &SampleState{tracker: newWaitEventTracker()}
		c.samples[key] = state
	}

	var priorLastSeen time.Time
	if existed {
		priorLastSeen = state.LastSeenAt
	}

	state.LastRow = sample
	state.LastSeenAt = sample.Now
	state.updateCpuTime(sample)
	state.LastRow.State = sample.State
	state.tracker.upsertWaitEvent(sample, sample.Now, priorLastSeen)
}

func (t *WaitEventTracker) upsertWaitEvent(sample QuerySamplesInfo, now time.Time, priorLastSeen time.Time) {
	if sample.WaitEventType.Valid && sample.WaitEvent.Valid {
		current := WaitEventIdentity{
			eventType: sample.WaitEventType.String,
			event:     sample.WaitEvent.String,
			blockedBy: normalizePIDs(sample.BlockedByPIDs),
		}
		if t.openIdx >= 0 {
			we := t.waitEvents[t.openIdx]
			existing := WaitEventIdentity{eventType: we.WaitEventType, event: we.WaitEvent, blockedBy: we.BlockedByPIDs}
			if existing.Equal(current) {
				we.LastState = sample.State.String
				we.LastTimestamp = now
				t.waitEvents[t.openIdx] = we
				return
			}
			t.openIdx = -1
		}

		waitStartedAt := time.Time{}
		if sample.StateChange.Valid {
			waitStartedAt = sample.StateChange.Time
		}
		if !priorLastSeen.IsZero() && priorLastSeen.After(waitStartedAt) {
			waitStartedAt = priorLastSeen
		}
		if waitStartedAt.IsZero() {
			waitStartedAt = now
		}

		newOcc := WaitEventOccurrence{
			WaitEventType: current.eventType,
			WaitEvent:     current.event,
			BlockedByPIDs: current.blockedBy,
			LastState:     sample.State.String,
			LastTimestamp: now,
			waitStartedAt: waitStartedAt,
		}
		t.waitEvents = append(t.waitEvents, newOcc)
		t.openIdx = len(t.waitEvents) - 1
		return
	}

	if t.openIdx >= 0 {
		t.openIdx = -1
	}
}

func (c *QuerySamples) emitSample(state *SampleState) {
	sampleLabels := c.buildQuerySampleLabelsWithEnd(state, state.EndAt)
	ts := state.LastSeenAt.UnixNano()
	if state.LastRow.QueryStart.Valid {
		ts = state.LastRow.QueryStart.Time.UnixNano()
	}
	c.entryHandler.Chan() <- database_observability.BuildLokiEntryWithTimestamp(
		logging.LevelInfo,
		database_observability.OP_QUERY_SAMPLE,
		sampleLabels,
		ts,
	)

	for _, we := range state.tracker.WaitEvents() {
		if we.WaitEventType == "" || we.WaitEvent == "" {
			continue
		}
		waitTime := we.LastTimestamp.Sub(we.waitStartedAt)
		if waitTime < 0 {
			waitTime = 0
		}
		waitTimeStr := waitTime.String()

		var op, labels string
		if c.enablePreClassifiedWaitEvents {
			op = database_observability.OP_WAIT_EVENT_V2
			labels = c.buildWaitEventV2Labels(state, we, waitTimeStr)
		} else {
			op = database_observability.OP_WAIT_EVENT
			labels = c.buildWaitEventLabels(state, we, waitTimeStr)
		}

		c.entryHandler.Chan() <- database_observability.BuildLokiEntryWithTimestamp(
			logging.LevelInfo,
			op,
			labels,
			ts,
		)
	}

}

func (c *QuerySamples) buildQuerySampleLabelsWithEnd(state *SampleState, endAt sql.NullTime) string {
	leaderPID := ""
	if state.LastRow.LeaderPID.Valid {
		leaderPID = fmt.Sprintf(`%d`, state.LastRow.LeaderPID.Int64)
	}
	end := state.LastRow.Now
	if endAt.Valid {
		end = endAt.Time
	}
	xactDuration := calculateDuration(state.LastRow.XactStart, end)
	queryDuration := calculateDuration(state.LastRow.QueryStart, end)

	clientAddr := ""
	if state.LastRow.ClientAddr.Valid {
		clientAddr = state.LastRow.ClientAddr.String
		if state.LastRow.ClientPort.Valid {
			clientAddr = fmt.Sprintf("%s:%d", clientAddr, state.LastRow.ClientPort.Int32)
		}
	}

	labels := fmt.Sprintf(
		`datname=%s pid="%d" leader_pid="%s" user=%s app=%s client=%s backend_type=%s state=%s xid="%d" xmin="%d" xact_time="%s" query_time="%s" queryid="%d"`,
		strconv.Quote(state.LastRow.DatabaseName.String),
		state.LastRow.PID,
		leaderPID,
		strconv.Quote(state.LastRow.Username.String),
		strconv.Quote(state.LastRow.ApplicationName.String),
		strconv.Quote(clientAddr),
		strconv.Quote(state.LastRow.BackendType.String),
		strconv.Quote(state.LastRow.State.String),
		state.LastRow.BackendXID.Int64,
		state.LastRow.BackendXmin.Int64,
		xactDuration,
		queryDuration,
		state.LastRow.QueryID.Int64,
	)
	if state.LastCpuTime != "" {
		labels = fmt.Sprintf(`%s cpu_time=%q`, labels, state.LastCpuTime)
	}
	if c.disableQueryRedaction && state.LastRow.Query.Valid {
		labels = fmt.Sprintf(`%s query=%s`, labels, strconv.Quote(state.LastRow.Query.String))
	}

	if state.LastRow.Query.Valid {
		traceparent := database_observability.TryExtractTraceParent(state.LastRow.Query.String)
		if traceparent != "" {
			labels = fmt.Sprintf(`%s traceparent=%s`, labels, strconv.Quote(traceparent))
		}
	}

	return labels
}

func (c *QuerySamples) buildWaitEventLabels(state *SampleState, we WaitEventOccurrence, waitTime string) string {
	waitEventFullName := fmt.Sprintf("%s:%s", we.WaitEventType, we.WaitEvent)
	leaderPID := ""
	if state.LastRow.LeaderPID.Valid {
		leaderPID = fmt.Sprintf(`%d`, state.LastRow.LeaderPID.Int64)
	}
	return fmt.Sprintf(
		`datname=%s pid="%d" leader_pid="%s" user=%s backend_type=%s state=%s xid="%d" xmin="%d" wait_time="%s" wait_event_type=%s wait_event=%s wait_event_name=%s blocked_by_pids="%v" queryid="%d"`,
		strconv.Quote(state.LastRow.DatabaseName.String),
		state.LastRow.PID,
		leaderPID,
		strconv.Quote(state.LastRow.Username.String),
		strconv.Quote(state.LastRow.BackendType.String),
		strconv.Quote(we.LastState),
		state.LastRow.BackendXID.Int64,
		state.LastRow.BackendXmin.Int64,
		waitTime,
		strconv.Quote(we.WaitEventType),
		strconv.Quote(we.WaitEvent),
		strconv.Quote(waitEventFullName),
		we.BlockedByPIDs,
		state.LastRow.QueryID.Int64,
	)
}

func calculateDuration(nullableTime sql.NullTime, currentTime time.Time) string {
	if !nullableTime.Valid {
		return ""
	}
	return currentTime.Sub(nullableTime.Time).Round(time.Nanosecond).String()
}

func normalizePIDs(pids pq.Int64Array) []int64 {
	seen := make(map[int64]struct{}, len(pids))
	out := make([]int64, 0, len(pids))
	for _, pid := range pids {
		if _, ok := seen[pid]; ok {
			continue
		}
		seen[pid] = struct{}{}
		out = append(out, pid)
	}
	slices.Sort(out)
	return out
}

func equalPIDSets(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func isIdleState(state string) bool {
	if state == stateIdle || state == stateIdleTxnAborted {
		return true
	}
	return false
}

func (c *QuerySamples) buildWaitEventV2Labels(state *SampleState, we WaitEventOccurrence, waitTime string) string {
	waitEventFullName := fmt.Sprintf("%s:%s", we.WaitEventType, we.WaitEvent)
	leaderPID := ""
	if state.LastRow.LeaderPID.Valid {
		leaderPID = fmt.Sprintf(`%d`, state.LastRow.LeaderPID.Int64)
	}
	return fmt.Sprintf(
		`datname=%s pid="%d" leader_pid="%s" user=%s backend_type=%s state=%s xid="%d" xmin="%d" wait_time="%s" wait_event_type=%s wait_event=%s wait_event_name=%s blocked_by_pids="%v" queryid="%d"`,
		strconv.Quote(state.LastRow.DatabaseName.String),
		state.LastRow.PID,
		leaderPID,
		strconv.Quote(state.LastRow.Username.String),
		strconv.Quote(state.LastRow.BackendType.String),
		strconv.Quote(we.LastState),
		state.LastRow.BackendXID.Int64,
		state.LastRow.BackendXmin.Int64,
		waitTime,
		strconv.Quote(classifyPostgresWaitEventType(we.WaitEventType, we.WaitEvent)),
		strconv.Quote(we.WaitEvent),
		strconv.Quote(waitEventFullName),
		we.BlockedByPIDs,
		state.LastRow.QueryID.Int64,
	)
}

var postgresReplicationWaitEventPrefixes = []string{
	"SyncRep",
	"WalSender",
	"WalReceiver",
	"Recovery",
	"LogicalApply",
	"LogicalLauncher",
	"LogicalSync",
	"LogicalParallelApply",
	"LogicalRep",
	"ReplicationSlot",
	"ReplicationOrigin",
}

func isPostgresReplicationWaitEvent(waitEvent string) bool {
	for _, p := range postgresReplicationWaitEventPrefixes {
		if strings.HasPrefix(waitEvent, p) {
			return true
		}
	}
	return false
}

func classifyPostgresWaitEventType(rawType, waitEvent string) string {
	if isPostgresReplicationWaitEvent(waitEvent) {
		return database_observability.WAIT_EVENT_TYPE_REPLICATION
	}
	switch rawType {
	case "IO":
		return database_observability.WAIT_EVENT_TYPE_IO
	case "Client":
		return database_observability.WAIT_EVENT_TYPE_NETWORK
	case "Lock":
		return database_observability.WAIT_EVENT_TYPE_LOCK
	case "LWLock", "BufferPin", "IPC":
		return database_observability.WAIT_EVENT_TYPE_ENGINE
	default:
		return database_observability.WAIT_EVENT_TYPE_OTHER
	}
}
