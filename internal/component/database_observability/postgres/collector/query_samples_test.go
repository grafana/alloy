package collector

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	pgfingerprint "github.com/grafana/alloy/internal/component/database_observability/postgres/fingerprint"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/syncbuffer"
)

var errMockQuerySamplesFailed = errors.New("test-error")
var columns = []string{
	"now", "datname", "pid", "leader_pid",
	"usename", "application_name", "client_addr", "client_port",
	"backend_type", "backend_start", "backend_xid", "backend_xmin",
	"xact_start", "state", "state_change", "wait_event_type",
	"wait_event", "blocked_by_pids", "query_start", "query_id", "query",
}

func TestQuerySamples_FetchQuerySamples(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	// Define different timestamps for testing durations
	stateChangeTime := now.Add(-10 * time.Second) // 10 seconds ago
	queryStartTime := now.Add(-30 * time.Second)  // 30 seconds ago
	xactStartTime := now.Add(-2 * time.Minute)    // 2 minutes ago
	backendStartTime := now.Add(-1 * time.Hour)   // 1 hour ago

	testCases := []struct {
		name                  string
		setupMock             func(mock sqlmock.Sqlmock)
		disableQueryRedaction bool
		expectedLabels        []model.LabelSet
		expectedLines         []string
		expectedTimestamps    []time.Time
	}{
		{
			name: "active query without wait event",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, "testdb", 100, sql.NullInt64{},
						"testuser", "testapp", "127.0.0.1", 5432,
						"client backend", backendStartTime, sql.NullInt32{Int32: 500, Valid: true}, sql.NullInt32{Int32: 400, Valid: true},
						xactStartTime, "active", stateChangeTime, sql.NullString{},
						sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 123, Valid: true},
						"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
					))
				// Second scrape: empty to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
			},
			expectedLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_SAMPLE},
			},
			expectedLines: []string{
				`level="info" datname="testdb" pid="100" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="500" xmin="400" xact_time="2m0s" query_time="30s" queryid="123" cpu_time="10s"`,
			},
			expectedTimestamps: []time.Time{queryStartTime},
		},
		{
			name: "parallel query with leader PID",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, "testdb", 101, sql.NullInt64{Int64: 100, Valid: true},
						"testuser", "testapp", "127.0.0.1", 5432,
						"parallel worker", now, sql.NullInt32{}, sql.NullInt32{},
						now, "active", now, sql.NullString{},
						sql.NullString{}, nil, now, sql.NullInt64{Int64: 123, Valid: true},
						"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
					))
				// Second scrape: empty to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
			},
			expectedLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_SAMPLE},
			},
			expectedLines: []string{
				`level="info" datname="testdb" pid="101" leader_pid="100" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="parallel worker" state="active" xid="0" xmin="0" xact_time="0s" query_time="0s" queryid="123" cpu_time="0s"`,
			},
			expectedTimestamps: []time.Time{now},
		},
		{
			name: "query with wait event",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, "testdb", 102, sql.NullInt64{},
						"testuser", "testapp", "127.0.0.1", 5432,
						"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
						xactStartTime, "waiting", stateChangeTime, sql.NullString{String: "Lock", Valid: true},
						sql.NullString{String: "relation", Valid: true}, pq.Int64Array{103, 104}, queryStartTime, sql.NullInt64{Int64: 124, Valid: true},
						"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
					))
				// Second scrape: empty to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
			},
			expectedLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_SAMPLE},
				{"op": database_observability.OP_WAIT_EVENT},
			},
			expectedLines: []string{
				`level="info" datname="testdb" pid="102" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="waiting" xid="0" xmin="0" xact_time="2m0s" query_time="30s" queryid="124"`,
				`level="info" datname="testdb" pid="102" leader_pid="" user="testuser" backend_type="client backend" state="waiting" xid="0" xmin="0" wait_time="10s" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[103 104]" queryid="124"`,
			},
			// Both sample and wait_event collapse to query_start.
			expectedTimestamps: []time.Time{queryStartTime, queryStartTime},
		},
		{
			name: "query with redaction disabled",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, "testdb", 106, sql.NullInt64{},
						"testuser", "testapp", "127.0.0.1", 5432,
						"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
						xactStartTime, "active", stateChangeTime, sql.NullString{},
						sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 128, Valid: true},
						"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
					))
				// Second scrape: empty to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
			},
			disableQueryRedaction: true,
			expectedLabels: []model.LabelSet{
				{"op": database_observability.OP_QUERY_SAMPLE},
			},
			expectedLines: []string{
				`level="info" datname="testdb" pid="106" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="2m0s" query_time="30s" queryid="128" cpu_time="10s" query="SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'"`,
			},
			expectedTimestamps: []time.Time{queryStartTime},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			logBuffer := syncbuffer.Buffer{}
			logger, err := logging.New(&logBuffer, logging.Options{
				Level:  logging.LevelDebug,
				Format: logging.FormatLogfmt,
			})
			require.NoError(t, err)

			lokiClient := loki.NewCollectingHandler()
			defer lokiClient.Stop()

			sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
				DB:                    db,
				CollectInterval:       time.Millisecond,
				EntryHandler:          lokiClient,
				Logger:                logger.Slog(),
				DisableQueryRedaction: tc.disableQueryRedaction,
				ExcludeCurrentUser:    true,
			})
			require.NoError(t, err)
			require.NotNil(t, sampleCollector)

			tc.setupMock(mock)

			require.NoError(t, sampleCollector.Start(t.Context()))

			require.Eventually(t, func() bool {
				return len(lokiClient.Received()) == len(tc.expectedLines)
			}, 5*time.Second, 100*time.Millisecond)

			entries := lokiClient.Received()
			for i, entry := range entries {
				if !reflect.DeepEqual(entry.Labels, tc.expectedLabels[i]) {
					t.Errorf("expected label %v, got %v", tc.expectedLabels[i], entry.Labels)
				}
				require.Equal(t, tc.expectedLines[i], entry.Line)
				// Verify that BuildLokiEntryWithTimestamp is setting the timestamp correctly
				expectedTimestamp := time.Unix(0, tc.expectedTimestamps[i].UnixNano())
				require.True(t, entry.Timestamp.Equal(expectedTimestamp))
			}

			sampleCollector.Stop()
			require.Eventually(t, func() bool {
				return sampleCollector.Stopped()
			}, 5*time.Second, 100*time.Millisecond)

			require.Eventually(t, func() bool {
				return mock.ExpectationsWereMet() == nil
			}, 5*time.Second, 100*time.Millisecond)
		})
	}
}

func TestQuerySamples_with_traceparent_comments(t *testing.T) {
	t.Run("query with DisableQueryRedaction = false", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		now := time.Now()
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 106, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", now.Add(-1*time.Hour), sql.NullInt32{}, sql.NullInt32{},
				now.Add(-2*time.Minute), "active", now.Add(-10*time.Second), sql.NullString{},
				sql.NullString{}, nil, now.Add(-30*time.Second), sql.NullInt64{Int64: 128, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /*traceparent='00-00bd5199fe2a4c8506368b55ef212cf1-d49c5e2fb232379b-01'*/",
			))

		// Second scrape: empty to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)
		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                 db,
			CollectInterval:    time.Millisecond,
			EntryHandler:       lokiClient,
			Logger:             logger.Slog(),
			ExcludeCurrentUser: true,
		})
		require.NoError(t, err)
		require.NotNil(t, sampleCollector)

		require.NoError(t, sampleCollector.Start(t.Context()))
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 100*time.Millisecond)

		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, lokiClient.Received()[0].Labels)
		assert.Equal(t,
			`level="info" datname="testdb" pid="106" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="2m0s" query_time="30s" queryid="128" cpu_time="10s" traceparent="00-00bd5199fe2a4c8506368b55ef212cf1-d49c5e2fb232379b-01"`,
			lokiClient.Received()[0].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("query with DisableQueryRedaction = true", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		now := time.Now()
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 106, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", now.Add(-1*time.Hour), sql.NullInt32{}, sql.NullInt32{},
				now.Add(-2*time.Minute), "active", now.Add(-10*time.Second), sql.NullString{},
				sql.NullString{}, nil, now.Add(-30*time.Second), sql.NullInt64{Int64: 128, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /*traceparent='00-00bd5199fe2a4c8506368b55ef212cf1-d49c5e2fb232379b-01'*/",
			))

		// Second scrape: empty to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)
		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)
		require.NotNil(t, sampleCollector)
		require.NoError(t, sampleCollector.Start(t.Context()))
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 100*time.Millisecond)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, lokiClient.Received()[0].Labels)

		assert.Equal(t,
			`level="info" datname="testdb" pid="106" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="2m0s" query_time="30s" queryid="128" cpu_time="10s" query="SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /*traceparent='00-00bd5199fe2a4c8506368b55ef212cf1-d49c5e2fb232379b-01'*/" traceparent="00-00bd5199fe2a4c8506368b55ef212cf1-d49c5e2fb232379b-01"`,
			lokiClient.Received()[0].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("query with truncated traceparent omits traceparent label", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		now := time.Now()
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 106, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", now.Add(-1*time.Hour), sql.NullInt32{}, sql.NullInt32{},
				now.Add(-2*time.Minute), "active", now.Add(-10*time.Second), sql.NullString{},
				sql.NullString{}, nil, now.Add(-30*time.Second), sql.NullInt64{Int64: 128, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /*traceparent='00-00bd5199fe2a4c8506368b55ef21",
			))

		// Second scrape: empty to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)
		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)
		require.NotNil(t, sampleCollector)

		require.NoError(t, sampleCollector.Start(t.Context()))
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 100*time.Millisecond)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, lokiClient.Received()[0].Labels)

		assert.Equal(t,
			`level="info" datname="testdb" pid="106" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="2m0s" query_time="30s" queryid="128" cpu_time="10s" query="SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /*traceparent='00-00bd5199fe2a4c8506368b55ef21"`,
			lokiClient.Received()[0].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 100*time.Millisecond)
	})
}

func TestBuildQuerySampleLabelsWithEndEscapesLogfmtValues(t *testing.T) {
	queryText := "SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /* \"quoted\"\nC:\\tmp\\file */"
	state := &SampleState{
		LastRow: QuerySamplesInfo{
			DatabaseName:    sql.NullString{String: `test"db`, Valid: true},
			Username:        sql.NullString{String: "test\\user", Valid: true},
			ApplicationName: sql.NullString{String: "line one\nline two", Valid: true},
			BackendType:     sql.NullString{String: "client backend", Valid: true},
			State:           sql.NullString{String: "active", Valid: true},
			Query:           sql.NullString{String: queryText, Valid: true},
			Now:             time.Now(),
		},
	}
	collector := &QuerySamples{disableQueryRedaction: true}

	require.Equal(t, `datname="test\"db" pid="0" leader_pid="" user="test\\user" app="line one\nline two" client="" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="" query_time="" queryid="0" query="SELECT * FROM users WHERE id = 123 AND email = 'test@example.com' /* \"quoted\"\nC:\\tmp\\file */"`, collector.buildQuerySampleLabelsWithEnd(state, sql.NullTime{}))
}

// TestQuerySamples_FetchQuerySamples_ErrorCases tests scenarios where errors occur
// and no Loki entries are produced.
func TestQuerySamples_FetchQuerySamples_ErrorCases(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()

	testCases := []struct {
		name                  string
		setupMock             func(mock sqlmock.Sqlmock)
		disableQueryRedaction bool
		expectedErrorLine     string
	}{
		{
			name: "insufficient privilege query",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, "testdb", 103, sql.NullInt64{},
						"testuser", "testapp", "127.0.0.1", 5432,
						"client backend", now, sql.NullInt32{}, sql.NullInt32{},
						now, "active", now, sql.NullString{},
						sql.NullString{}, nil, now, sql.NullInt64{Int64: 125, Valid: true},
						"<insufficient privilege>",
					))
				// Second scrape: empty to complete cycle
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
				// Return error to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).
					WillReturnError(errMockQuerySamplesFailed)
			},
			disableQueryRedaction: false,
			expectedErrorLine:     `err="insufficient privilege to access query`,
		},
		{
			name: "null database name",
			setupMock: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns).AddRow(
						now, sql.NullString{Valid: false}, 104, sql.NullInt64{},
						"testuser", "testapp", "127.0.0.1", 5432,
						"client backend", now, sql.NullInt32{}, sql.NullInt32{},
						now, "active", now, sql.NullString{},
						sql.NullString{}, nil, now, sql.NullInt64{Int64: 126, Valid: true},
						"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
					))
				// Second scrape: empty to complete cycle
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
					WillReturnRows(sqlmock.NewRows(columns))
				// Return error to trigger finalization
				mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).
					WillReturnError(errMockQuerySamplesFailed)
			},
			expectedErrorLine: `err="database name is not valid`,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			logBuffer := syncbuffer.Buffer{}
			logger, err := logging.New(&logBuffer, logging.Options{
				Level:  logging.LevelDebug,
				Format: logging.FormatLogfmt,
			})
			require.NoError(t, err)

			lokiClient := loki.NewCollectingHandler()
			defer lokiClient.Stop()

			sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
				DB:                    db,
				CollectInterval:       time.Millisecond,
				EntryHandler:          lokiClient,
				Logger:                logger.Slog(),
				DisableQueryRedaction: tc.disableQueryRedaction,
				ExcludeCurrentUser:    true,
			})
			require.NoError(t, err)
			require.NotNil(t, sampleCollector)

			tc.setupMock(mock)

			require.NoError(t, sampleCollector.Start(t.Context()))

			// Wait for the expected error to be logged
			require.Eventually(t, func() bool {
				return strings.Contains(logBuffer.String(), tc.expectedErrorLine)
			}, 5*time.Second, 100*time.Millisecond)

			// Wait for the error to be returned, indicating all expected queries completed
			require.Eventually(t, func() bool {
				return strings.Contains(logBuffer.String(), errMockQuerySamplesFailed.Error())
			}, 5*time.Second, 100*time.Millisecond)

			// Verify no Loki entries were produced
			require.Empty(t, lokiClient.Received())

			sampleCollector.Stop()
			require.Eventually(t, func() bool {
				return sampleCollector.Stopped()
			}, 5*time.Second, 100*time.Millisecond)

			require.Eventually(t, func() bool {
				return mock.ExpectationsWereMet() == nil
			}, 5*time.Second, 100*time.Millisecond)
		})
	}
}

func TestQuerySamples_FinalizationScenarios(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	stateChangeTime := now.Add(-10 * time.Second)
	queryStartTime := now.Add(-30 * time.Second)
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	columns := []string{
		"now", "datname", "pid", "leader_pid",
		"usename", "application_name", "client_addr", "client_port",
		"backend_type", "backend_start", "backend_xid", "backend_xmin",
		"xact_start", "state", "state_change", "wait_event_type",
		"wait_event", "blocked_by_pids", "query_start", "query_id",
		"query",
	}

	t.Run("finalize on disappear after active scrape", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// First scrape: active row
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 1000, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 10, Valid: true}, sql.NullInt32{Int32: 20, Valid: true},
				xactStartTime, "active", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 999, Valid: true},
				"SELECT * FROM t",
			))
		// Second scrape: no rows -> finalize
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 1)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="1000" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="10" xmin="20" xact_time="2m0s" query_time="30s" queryid="999" cpu_time="10s" query="SELECT * FROM t"`, entries[0].Line)
		expectedTimestamp := time.Unix(0, queryStartTime.UnixNano())
		require.True(t, entries[0].Timestamp.Equal(expectedTimestamp))

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("wait-event merges across scrapes with normalized PID set", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})

		require.NoError(t, err)
		// Scrape 1: wait event with unordered/dup PIDs.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 300, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-10*time.Second), sql.NullString{String: "Lock", Valid: true},
				sql.NullString{String: "relation", Valid: true}, pq.Int64Array{104, 103}, now, sql.NullInt64{Int64: 124, Valid: true},
				"UPDATE users SET status = 'active'",
			))
		// Scrape 2: same wait, normalized PIDs.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 300, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-10*time.Second), sql.NullString{String: "Lock", Valid: true},
				sql.NullString{String: "relation", Valid: true}, pq.Int64Array{103, 104}, now, sql.NullInt64{Int64: 124, Valid: true},
				"UPDATE users SET status = 'active'",
			))
		// Scrape 3: disappear, finalize.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="300" leader_pid="" user="testuser" backend_type="client backend" state="waiting" xid="0" xmin="0" wait_time="10s" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[103 104]" queryid="124"`, entries[1].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("wait-event closes on no-wait row; single occurrence emitted", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: wait event
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 301, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "active", stateChangeTime, sql.NullString{String: "Lock", Valid: true},
				sql.NullString{String: "relation", Valid: true}, pq.Int64Array{103, 104}, now, sql.NullInt64{Int64: 555, Valid: true},
				"UPDATE users SET status = 'active'",
			))
		// Scrape 2: active with no wait -> close occurrence
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 301, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "active", now, sql.NullString{},
				sql.NullString{}, nil, now, sql.NullInt64{Int64: 555, Valid: true},
				"UPDATE users SET status = 'active'",
			))
		// Scrape 3: disappear
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="301" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="active" xid="0" xmin="0" xact_time="2m0s" query_time="0s" queryid="555" cpu_time="0s" query="UPDATE users SET status = 'active'"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="301" leader_pid="" user="testuser" backend_type="client backend" state="active" xid="0" xmin="0" wait_time="10s" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[103 104]" queryid="555"`, entries[1].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("cpu persists across waits", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: active CPU snapshot (10s).
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 402, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "active", now.Add(-10*time.Second), sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 9002, Valid: true},
				"SELECT * FROM t",
			))
		// Scrape 2 at now+5s: waiting on IO. Bounded by 5s prior-scrape gap.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now.Add(5*time.Second), "testdb", 402, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-7*time.Second), sql.NullString{String: "IO", Valid: true},
				sql.NullString{String: "DataFileRead", Valid: true}, pq.Int64Array{501}, queryStartTime, sql.NullInt64{Int64: 9002, Valid: true},
				"SELECT * FROM t",
			))
		// Scrape 3: disappear -> finalize
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="402" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="waiting" xid="0" xmin="0" xact_time="2m5s" query_time="35s" queryid="9002" cpu_time="10s" query="SELECT * FROM t"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="402" leader_pid="" user="testuser" backend_type="client backend" state="waiting" xid="0" xmin="0" wait_time="5s" wait_event_type="IO" wait_event="DataFileRead" wait_event_name="IO:DataFileRead" blocked_by_pids="[501]" queryid="9002"`, entries[1].Line)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("wait-event starts new occurrence on set change", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: wait event set A.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 403, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-5*time.Second), sql.NullString{String: "Lock", Valid: true},
				sql.NullString{String: "relation", Valid: true}, pq.Int64Array{103}, queryStartTime, sql.NullInt64{Int64: 9003, Valid: true},
				"UPDATE t SET c=1",
			))
		// Scrape 2 at now+3s: PID set changes, new occurrence B.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now.Add(3*time.Second), "testdb", 403, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-5*time.Second), sql.NullString{String: "Lock", Valid: true},
				sql.NullString{String: "relation", Valid: true}, pq.Int64Array{103, 104}, queryStartTime, sql.NullInt64{Int64: 9003, Valid: true},
				"UPDATE t SET c=1",
			))
		// Scrape 3: disappear → finalize.
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 3
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 3)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="403" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="waiting" xid="0" xmin="0" xact_time="2m3s" query_time="33s" queryid="9003" query="UPDATE t SET c=1"`, entries[0].Line)
		// A (brand-new) wait_time = LastTimestamp(now) - boundedStart(state_change=now-5s) = 5s.
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="403" leader_pid="" user="testuser" backend_type="client backend" state="waiting" xid="0" xmin="0" wait_time="5s" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[103]" queryid="9003"`, entries[1].Line)
		// B (new occurrence after identity change) wait_time =
		//   LastTimestamp(now+3s) - boundedStart(max(state_change=now-5s, priorLastSeen=now)) = 3s.
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[2].Labels)
		require.Equal(t, `level="info" datname="testdb" pid="403" leader_pid="" user="testuser" backend_type="client backend" state="waiting" xid="0" xmin="0" wait_time="3s" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[103 104]" queryid="9003"`, entries[2].Line)
		// All three entries collapse to the sample's query_start.
		expectedTs := time.Unix(0, queryStartTime.UnixNano())
		require.True(t, entries[0].Timestamp.Equal(expectedTs))
		require.True(t, entries[1].Timestamp.Equal(expectedTs))
		require.True(t, entries[2].Timestamp.Equal(expectedTs))

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})
}

func TestQuerySamples_IdleScenarios(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	stateChangeTime := now.Add(-10 * time.Second)
	queryStartTime := now.Add(-30 * time.Second)
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	columns := []string{
		"now", "datname", "pid", "leader_pid",
		"usename", "application_name", "client_addr", "client_port",
		"backend_type", "backend_start", "backend_xid", "backend_xmin",
		"xact_start", "state", "state_change", "wait_event_type",
		"wait_event", "blocked_by_pids", "query_start", "query_id",
		"query",
	}

	t.Run("emit at idle state with end at state_change", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: active row
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2000, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 11, Valid: true}, sql.NullInt32{Int32: 22, Valid: true},
				xactStartTime, "active", now.Add(-10*time.Second), sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 20002, Valid: true},
				"SELECT * FROM t",
			))
		// Scrape 2: same key turns idle; state_change denotes end
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2000, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 11, Valid: true}, sql.NullInt32{Int32: 22, Valid: true},
				xactStartTime, "idle", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 20002, Valid: true},
				"SELECT * FROM t",
			))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 1)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Contains(t, entries[0].Line, `query_time="20s"`)
		require.Contains(t, entries[0].Line, `cpu_time="10s"`)
		expectedTs := time.Unix(0, queryStartTime.UnixNano())
		require.True(t, entries[0].Timestamp.Equal(expectedTs))

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("idle-only emitted once and deduped across scrapes", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: only idle row
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2001, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 0, Valid: false}, sql.NullInt32{Int32: 0, Valid: false},
				xactStartTime, "idle", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 20003, Valid: true},
				"SELECT * FROM users",
			))
		// Scrape 2: same idle row again -> should not re-emit
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2001, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 0, Valid: false}, sql.NullInt32{Int32: 0, Valid: false},
				xactStartTime, "idle", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 20003, Valid: true},
				"SELECT * FROM users",
			))
		// Return error to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).
			WillReturnError(errMockQuerySamplesFailed)

		require.NoError(t, sampleCollector.Start(t.Context()))

		// Wait for all mock queries to complete
		require.Eventually(t, func() bool {
			return strings.Contains(logBuffer.String(), errMockQuerySamplesFailed.Error())
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 1)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Contains(t, entries[0].Line, `query_time="20s"`)
		expectedTs := time.Unix(0, queryStartTime.UnixNano())
		require.True(t, entries[0].Timestamp.Equal(expectedTs))

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("idle in transaction (aborted) emitted once and deduped across scrapes", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: idle in transaction (aborted)
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2100, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "idle in transaction (aborted)", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 21002, Valid: true},
				"SELECT 1",
			))
		// Scrape 2: same idle row again -> should not re-emit
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 2100, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "idle in transaction (aborted)", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 21002, Valid: true},
				"SELECT 1",
			))
		// Return error to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).
			WillReturnError(errMockQuerySamplesFailed)

		require.NoError(t, sampleCollector.Start(t.Context()))

		// Wait for all mock queries to complete
		require.Eventually(t, func() bool {
			return strings.Contains(logBuffer.String(), errMockQuerySamplesFailed.Error())
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 1)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		// End timestamp should match state_change
		expectedTs := time.Unix(0, queryStartTime.UnixNano())
		require.True(t, entries[0].Timestamp.Equal(expectedTs))

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("two idle-only keys emit separately and dedup individually", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                    db,
			CollectInterval:       time.Millisecond,
			EntryHandler:          lokiClient,
			Logger:                logger.Slog(),
			DisableQueryRedaction: true,
			ExcludeCurrentUser:    true,
		})
		require.NoError(t, err)

		// Scrape 1: two idle-only rows with different keys (PID/QueryID)
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow(
					now, "testdb", 2200, sql.NullInt64{},
					"testuser", "testapp", "127.0.0.1", 5432,
					"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
					xactStartTime, "idle", stateChangeTime, sql.NullString{},
					sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 22002, Valid: true},
					"SELECT * FROM a",
				).
				AddRow(
					now, "testdb", 2300, sql.NullInt64{},
					"testuser", "testapp", "127.0.0.1", 5432,
					"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
					xactStartTime, "idle", stateChangeTime, sql.NullString{},
					sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 23002, Valid: true},
					"SELECT * FROM b",
				))
		// Scrape 2: same idle rows again -> should not re-emit
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).
				AddRow(
					now, "testdb", 2200, sql.NullInt64{},
					"testuser", "testapp", "127.0.0.1", 5432,
					"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
					xactStartTime, "idle", stateChangeTime, sql.NullString{},
					sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 22002, Valid: true},
					"SELECT * FROM a",
				).
				AddRow(
					now, "testdb", 2300, sql.NullInt64{},
					"testuser", "testapp", "127.0.0.1", 5432,
					"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
					xactStartTime, "idle", stateChangeTime, sql.NullString{},
					sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 23002, Valid: true},
					"SELECT * FROM b",
				))
		// Return error to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).
			WillReturnError(errMockQuerySamplesFailed)

		require.NoError(t, sampleCollector.Start(t.Context()))

		// Wait for all mock queries to complete
		require.Eventually(t, func() bool {
			return strings.Contains(logBuffer.String(), errMockQuerySamplesFailed.Error())
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		// Both entries should be OP_QUERY_SAMPLE
		for _, e := range entries {
			require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, e.Labels)
		}
		// Ensure both queryids are present among the two entries
		var seen22002, seen23002 bool
		for _, e := range entries {
			if strings.Contains(e.Line, `queryid="22002"`) {
				seen22002 = true
			}
			if strings.Contains(e.Line, `queryid="23002"`) {
				seen23002 = true
			}
		}
		require.True(t, seen22002 && seen23002)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})
}

func TestQuerySamples_ExcludeCurrentUser(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	stateChangeTime := now.Add(-10 * time.Second)
	queryStartTime := now.Add(-30 * time.Second)
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	testCases := []struct {
		name               string
		excludeCurrentUser bool
		expectedQuery      string
	}{
		{
			name:               "ExcludeCurrentUser enabled",
			excludeCurrentUser: true,
			expectedQuery:      fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, ""),
		},
		{
			name:               "ExcludeCurrentUser disabled",
			excludeCurrentUser: false,
			expectedQuery:      fmt.Sprintf(selectPgStatActivity, exclusionClause, "", ""),
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			logBuffer := syncbuffer.Buffer{}
			logger, err := logging.New(&logBuffer, logging.Options{
				Level:  logging.LevelDebug,
				Format: logging.FormatLogfmt,
			})
			require.NoError(t, err)

			lokiClient := loki.NewCollectingHandler()
			defer lokiClient.Stop()

			sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
				DB:                 db,
				CollectInterval:    time.Millisecond,
				EntryHandler:       lokiClient,
				Logger:             logger.Slog(),
				ExcludeCurrentUser: tc.excludeCurrentUser,
			})
			require.NoError(t, err)
			require.NotNil(t, sampleCollector)

			// First scrape: expect query with correct SQL format
			mock.ExpectQuery(tc.expectedQuery).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows(columns).AddRow(
					now, "testdb", 100, sql.NullInt64{},
					"testuser", "testapp", "127.0.0.1", 5432,
					"client backend", backendStartTime, sql.NullInt32{Int32: 500, Valid: true}, sql.NullInt32{Int32: 400, Valid: true},
					xactStartTime, "active", stateChangeTime, sql.NullString{},
					sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 123, Valid: true},
					"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
				))

			// Second scrape: empty to trigger finalization
			mock.ExpectQuery(tc.expectedQuery).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows(columns))

			err = sampleCollector.Start(t.Context())
			require.NoError(t, err)

			require.Eventually(t, func() bool {
				return len(lokiClient.Received()) == 1
			}, 5*time.Second, 100*time.Millisecond)

			entries := lokiClient.Received()
			require.Len(t, entries, 1)

			sampleCollector.Stop()
			require.Eventually(t, func() bool {
				return sampleCollector.Stopped()
			}, 5*time.Second, 100*time.Millisecond)

			require.Eventually(t, func() bool {
				return mock.ExpectationsWereMet() == nil
			}, 5*time.Second, 100*time.Millisecond)
		})
	}
}

func TestQuerySamples_ExcludeDatabases(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	stateChangeTime := now.Add(-10 * time.Second)
	queryStartTime := now.Add(-30 * time.Second)
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	logBuffer := syncbuffer.Buffer{}
	logger, err := logging.New(&logBuffer, logging.Options{
		Level:  logging.LevelDebug,
		Format: logging.FormatLogfmt,
	})
	require.NoError(t, err)

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	// Exclude "excluded_db" database
	sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
		DB:               db,
		CollectInterval:  time.Millisecond,
		ExcludeDatabases: []string{"excluded_db"},
		EntryHandler:     lokiClient,
		Logger:           logger.Slog(),
	})
	require.NoError(t, err)
	require.NotNil(t, sampleCollector)

	// Verify the query uses the custom exclusion clause that includes both default and user-provided exclusions
	expectedQuery := fmt.Sprintf(selectPgStatActivity, buildExcludedDatabasesClause([]string{"excluded_db"}), "", "")

	// First scrape: return only non-excluded database rows (simulating SQL-level filtering)
	mock.ExpectQuery(expectedQuery).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(
				now, "included_db", 101, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 501, Valid: true}, sql.NullInt32{Int32: 401, Valid: true},
				xactStartTime, "active", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 456, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
			))

	// Second scrape: empty to trigger finalization
	mock.ExpectQuery(expectedQuery).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns))

	err = sampleCollector.Start(t.Context())
	require.NoError(t, err)

	// Only the included_db sample should be emitted
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 1
	}, 5*time.Second, 100*time.Millisecond)

	entries := lokiClient.Received()
	require.Len(t, entries, 1)

	// Verify only included_db logs were emitted
	for _, entry := range entries {
		require.Contains(t, entry.Line, "included_db", "included database should appear in logs")
	}

	sampleCollector.Stop()
	require.Eventually(t, func() bool {
		return sampleCollector.Stopped()
	}, 5*time.Second, 100*time.Millisecond)

	require.Eventually(t, func() bool {
		return mock.ExpectationsWereMet() == nil
	}, 5*time.Second, 100*time.Millisecond)
}

func TestQuerySamples_IncludeDatabasesAndUsers(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	logBuffer := syncbuffer.Buffer{}
	logger, err := logging.New(&logBuffer, logging.Options{
		Level:  logging.LevelDebug,
		Format: logging.FormatLogfmt,
	})
	require.NoError(t, err)

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
		DB:               db,
		CollectInterval:  time.Millisecond,
		IncludeDatabases: []string{"included_db"},
		IncludeUsers:     []string{"included_user"},
		EntryHandler:     lokiClient,
		Logger:           logger.Slog(),
	})
	require.NoError(t, err)

	expectedDatabasesClause := buildDatabaseFilterClause(nil, []string{"included_db"}, "d.datname")
	expectedUsersClause := buildUserFilterClause(nil, []string{"included_user"}, "s.usename")
	expectedQuery := fmt.Sprintf(selectPgStatActivity, expectedDatabasesClause, "", expectedUsersClause)

	mock.ExpectQuery(expectedQuery).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns))

	require.NoError(t, sampleCollector.fetchQuerySample(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQuerySamples_ExcludeUsers(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	stateChangeTime := now.Add(-10 * time.Second)
	queryStartTime := now.Add(-30 * time.Second)
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	logBuffer := syncbuffer.Buffer{}
	logger, err := logging.New(&logBuffer, logging.Options{
		Level:  logging.LevelDebug,
		Format: logging.FormatLogfmt,
	})
	require.NoError(t, err)

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
		DB:              db,
		CollectInterval: time.Millisecond,
		ExcludeUsers:    []string{"excluded_user"},
		EntryHandler:    lokiClient,
		Logger:          logger.Slog(),
	})
	require.NoError(t, err)
	require.NotNil(t, sampleCollector)

	expectedExcludedUsersClause := buildExcludedUsersClause([]string{"excluded_user"}, "s.usename")
	expectedQuery := fmt.Sprintf(selectPgStatActivity, exclusionClause, "", expectedExcludedUsersClause)

	mock.ExpectQuery(expectedQuery).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns).
			AddRow(
				now, "testdb", 101, sql.NullInt64{},
				"included_user", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{Int32: 501, Valid: true}, sql.NullInt32{Int32: 401, Valid: true},
				xactStartTime, "active", stateChangeTime, sql.NullString{},
				sql.NullString{}, nil, queryStartTime, sql.NullInt64{Int64: 456, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
			))

	mock.ExpectQuery(expectedQuery).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns))

	err = sampleCollector.Start(t.Context())
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 1
	}, 5*time.Second, 100*time.Millisecond)

	entries := lokiClient.Received()
	require.Len(t, entries, 1)
	require.Contains(t, entries[0].Line, "included_user")

	sampleCollector.Stop()
	require.Eventually(t, func() bool {
		return sampleCollector.Stopped()
	}, 5*time.Second, 100*time.Millisecond)

	require.Eventually(t, func() bool {
		return mock.ExpectationsWereMet() == nil
	}, 5*time.Second, 100*time.Millisecond)
}

func TestQuerySamples_WaitEvents_PreClassifiedFlag(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	now := time.Now()
	xactStartTime := now.Add(-2 * time.Minute)
	backendStartTime := now.Add(-1 * time.Hour)

	t.Run("flag OFF emits only OP_WAIT_EVENT", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                            db,
			CollectInterval:               time.Millisecond,
			EntryHandler:                  lokiClient,
			Logger:                        logger.Slog(),
			ExcludeCurrentUser:            true,
			EnablePreClassifiedWaitEvents: false,
		})
		require.NoError(t, err)
		require.NotNil(t, sampleCollector)

		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 500, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-5*time.Second), sql.NullString{String: "IO", Valid: true},
				sql.NullString{String: "DataFileRead", Valid: true}, pq.Int64Array{}, now, sql.NullInt64{Int64: 5001, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
			))
		// Second scrape: empty to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		// The wait_event entry must contain the raw wait_event_type, not a classified value
		require.Contains(t, entries[1].Line, `wait_event_type="IO"`)
		require.NotContains(t, entries[1].Line, `wait_event_type="IO Wait"`)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})

	t.Run("flag ON emits only OP_WAIT_EVENT_V2 with classified wait_event_type", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                            db,
			CollectInterval:               time.Millisecond,
			EntryHandler:                  lokiClient,
			Logger:                        logger.Slog(),
			ExcludeCurrentUser:            true,
			EnablePreClassifiedWaitEvents: true,
		})
		require.NoError(t, err)
		require.NotNil(t, sampleCollector)

		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns).AddRow(
				now, "testdb", 501, sql.NullInt64{},
				"testuser", "testapp", "127.0.0.1", 5432,
				"client backend", backendStartTime, sql.NullInt32{}, sql.NullInt32{},
				xactStartTime, "waiting", now.Add(-5*time.Second), sql.NullString{String: "IO", Valid: true},
				sql.NullString{String: "DataFileRead", Valid: true}, pq.Int64Array{}, now.Add(-30*time.Second), sql.NullInt64{Int64: 5002, Valid: true},
				"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
			))
		// Second scrape: empty to trigger finalization
		mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows(columns))

		require.NoError(t, sampleCollector.Start(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.True(t, now.Add(-30*time.Second).Equal(time.Unix(0, entries[0].Timestamp.UnixNano())))
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
		require.True(t, now.Add(-30*time.Second).Equal(time.Unix(0, entries[1].Timestamp.UnixNano())))
		// The wait_event_v2 entry must contain the classified wait_event_type
		require.Contains(t, entries[1].Line, `wait_event_type="IO Wait"`)
		// Must not contain a raw "IO" as wait_event_type value
		require.NotContains(t, entries[1].Line, `wait_event_type="IO"`)

		sampleCollector.Stop()
		require.Eventually(t, func() bool {
			return sampleCollector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		require.Eventually(t, func() bool {
			return mock.ExpectationsWereMet() == nil
		}, 5*time.Second, 100*time.Millisecond)
	})
}

// A new occurrence opened on a sample that already had a no-wait scrape
// gets its wait_time bounded by the priorLastSeen offset, not by the
// (potentially far older) state_change. Pins the multi-wait inflation fix.
func TestQuerySamples_WaitEventBoundedByPriorScrape(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t0 := time.Now()
	t1 := t0.Add(5 * time.Second)
	stateChange := t0.Add(-1 * time.Hour) // PG keeps state_change anchored on the active transition
	queryStart := t0.Add(-1 * time.Hour)
	xactStart := t0.Add(-1 * time.Hour)
	backendStart := t0.Add(-2 * time.Hour)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	// Scrape 1 at t0: active, no wait. Sample stored; state.LastSeenAt = t0.
	mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns).AddRow(
			t0, "testdb", 710, sql.NullInt64{},
			"testuser", "testapp", "127.0.0.1", 5432,
			"client backend", backendStart, sql.NullInt32{}, sql.NullInt32{},
			xactStart, "active", stateChange, sql.NullString{},
			sql.NullString{}, nil, queryStart,
			sql.NullInt64{Int64: 8888, Valid: true},
			"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
		))
	// Scrape 2 at t0+5s: now Lock:relation. stateAge from state_change would be
	// 1h+5s; boundedStart picks priorLastSeen=t0 instead, so the emitted
	// wait_time is the 5s gap.
	mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns).AddRow(
			t1, "testdb", 710, sql.NullInt64{},
			"testuser", "testapp", "127.0.0.1", 5432,
			"client backend", backendStart, sql.NullInt32{}, sql.NullInt32{},
			xactStart, "waiting", stateChange, sql.NullString{String: "Lock", Valid: true},
			sql.NullString{String: "relation", Valid: true}, pq.Int64Array{}, queryStart,
			sql.NullInt64{Int64: 8888, Valid: true},
			"SELECT * FROM users WHERE id = 123 AND email = 'test@example.com'",
		))
	// Scrape 3: disappear, finalize.
	mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows(columns))

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	sampleCollector, err := NewQuerySamples(QuerySamplesArguments{
		DB:                 db,
		CollectInterval:    time.Millisecond,
		EntryHandler:       lokiClient,
		Logger:             logging.NewSlogNop(),
		ExcludeCurrentUser: true,
	})
	require.NoError(t, err)

	require.NoError(t, sampleCollector.Start(t.Context()))
	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 100*time.Millisecond)

	entries := lokiClient.Received()
	require.Len(t, entries, 2)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `wait_time="5s"`, "wait_time bounded by priorLastSeen offset, not 1h stateAge")
	// Both entries stamp at query_start (1h before t0), not at the scrape time.
	expectedTs := time.Unix(0, queryStart.UnixNano())
	require.True(t, entries[0].Timestamp.Equal(expectedTs))
	require.True(t, entries[1].Timestamp.Equal(expectedTs))

	sampleCollector.Stop()
	require.Eventually(t, func() bool { return sampleCollector.Stopped() }, 5*time.Second, 100*time.Millisecond)
	require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 100*time.Millisecond)
}

func TestQuerySamples_applies_MaxSamplesPerQuery_to_rows_result(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewQuerySamples(QuerySamplesArguments{
		DB:                 db,
		EntryHandler:       lokiClient,
		Logger:             util.TestAlloyLogger(t).Slog(),
		ExcludeCurrentUser: true,
		MaxSamplesPerQuery: 1,
	})
	require.NoError(t, err)

	startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	query := "SELECT * FROM orders WHERE id = 1"
	makeIdleRow := func(database string, pid int, duration time.Duration) []driver.Value {
		endAt := startedAt.Add(duration)
		return []driver.Value{
			endAt, database, pid, sql.NullInt64{},
			"testuser", "testapp", "127.0.0.1", 5432,
			"client backend", nil, nil, nil,
			nil, stateIdle, endAt, nil,
			nil, nil, startedAt, sql.NullInt64{Int64: 42, Valid: true},
			query,
		}
	}

	rows := sqlmock.NewRows(columns).
		AddRow(makeIdleRow("shop", 101, 100*time.Millisecond)...).
		AddRow(makeIdleRow("shop", 102, 300*time.Millisecond)...). // expected to be the only retained sample because of the longest elapsed time
		AddRow(makeIdleRow("shop", 103, 200*time.Millisecond)...)
	mock.ExpectQuery(fmt.Sprintf(selectPgStatActivity, exclusionClause, excludeCurrentUserClause, "")).RowsWillBeClosed().
		WillReturnRows(rows)

	require.NoError(t, collector.fetchQuerySample(t.Context()))
	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
	require.NoError(t, mock.ExpectationsWereMet())

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Equal(t, `level="info" datname="shop" pid="102" leader_pid="" user="testuser" app="testapp" client="127.0.0.1:5432" backend_type="client backend" state="idle" xid="0" xmin="0" xact_time="" query_time="300ms" queryid="42"`, entries[0].Line)

	expectedTimestamp := time.Unix(0, startedAt.UnixNano())
	require.True(t, entries[0].Timestamp.Equal(expectedTimestamp))
	require.Empty(t, collector.samples)
}

func Test_emitSamplesWithLimits_applies_MaxSamplesPerQueryAndPerCollect(t *testing.T) {
	makeSample := func(database string, pid int, queryID int64, query string, startedAt time.Time, elapsed, cpuTime, waitTime time.Duration) *SampleState {
		endAt := startedAt.Add(elapsed)
		state := &SampleState{
			LastRow: QuerySamplesInfo{
				DatabaseName: sql.NullString{String: database, Valid: true},
				PID:          pid,
				QueryID:      sql.NullInt64{Int64: queryID, Valid: true},
				Query:        sql.NullString{String: query, Valid: true},
				QueryStart:   sql.NullTime{Time: startedAt, Valid: true},
				Now:          endAt,
				State:        sql.NullString{String: stateActive, Valid: true},
			},
			LastSeenAt: endAt,
			EndAt:      sql.NullTime{Time: endAt, Valid: true},
			tracker:    newWaitEventTracker(),
		}
		if cpuTime > 0 {
			state.LastCpuTime = cpuTime.String()
		}
		if waitTime > 0 {
			state.tracker.waitEvents = append(state.tracker.waitEvents, WaitEventOccurrence{
				WaitEventType: "Lock",
				WaitEvent:     "relation",
				LastState:     "waiting",
				LastTimestamp: endAt,
				waitStartedAt: endAt.Add(-waitTime),
			})
		}
		return state
	}
	t.Run("per-query cap keeps longest samples and their waits", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		collector, err := NewQuerySamples(QuerySamplesArguments{
			EntryHandler:       handler,
			Logger:             util.TestAlloyLogger(t).Slog(),
			MaxSamplesPerQuery: 2,
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		collector.emitSamplesWithLimits([]*SampleState{
			makeSample("shop", 101, 42, "SELECT * FROM orders WHERE id = 1", startedAt, 100*time.Millisecond, 10*time.Millisecond, time.Millisecond), // with MaxSamplesPerQuery: 2, this sample will be dropped
			makeSample("billing", 104, 42, "SELECT * FROM orders WHERE id = 1", startedAt, 50*time.Millisecond, 0, 0),                                // same query ID and text in another database, so it has its own per-query budget
			makeSample("shop", 102, 42, "SELECT * FROM orders WHERE id = 1", startedAt, 300*time.Millisecond, 20*time.Millisecond, time.Millisecond),
			makeSample("shop", 103, 42, "SELECT * FROM orders WHERE id = 1", startedAt, 300*time.Millisecond, 80*time.Millisecond, time.Millisecond),
		})

		require.Eventually(t, func() bool { return len(handler.Received()) == 5 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="103" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="300ms" queryid="42" cpu_time="80ms"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="103" leader_pid="" user="" backend_type="" state="waiting" xid="0" xmin="0" wait_time="1ms" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[]" queryid="42"`, entries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[2].Labels)
		require.Equal(t, `level="info" datname="shop" pid="102" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="300ms" queryid="42" cpu_time="20ms"`, entries[2].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[3].Labels)
		require.Equal(t, `level="info" datname="shop" pid="102" leader_pid="" user="" backend_type="" state="waiting" xid="0" xmin="0" wait_time="1ms" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[]" queryid="42"`, entries[3].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[4].Labels)
		require.Equal(t, `level="info" datname="billing" pid="104" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="50ms" queryid="42"`, entries[4].Line)
	})

	t.Run("per-collection cap applies across query IDs", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		collector, err := NewQuerySamples(QuerySamplesArguments{
			EntryHandler:         handler,
			Logger:               util.TestAlloyLogger(t).Slog(),
			MaxSamplesPerCollect: 2,
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		collector.emitSamplesWithLimits([]*SampleState{
			makeSample("shop", 201, 1, "SELECT * FROM orders", startedAt, 100*time.Millisecond, 0, 0), // with MaxSamplesPerCollect: 2, this sample will be dropped
			makeSample("shop", 202, 2, "SELECT * FROM users", startedAt, 200*time.Millisecond, 0, 0),
			makeSample("shop", 203, 3, "SELECT * FROM products", startedAt, 300*time.Millisecond, 0, 0),
		})

		require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Len(t, entries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="203" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="300ms" queryid="3"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="202" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="200ms" queryid="2"`, entries[1].Line)
	})

	t.Run("samples dropped by the per-query cap do not use the per-collection budget", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery("pg_stat_activity").WillReturnRows(sqlmock.NewRows([]string{"pid"}))

		collector, err := NewQuerySamples(QuerySamplesArguments{
			DB:                   db,
			EntryHandler:         handler,
			Logger:               util.TestAlloyLogger(t).Slog(),
			MaxSamplesPerQuery:   1,
			MaxSamplesPerCollect: 2,
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		for _, state := range []*SampleState{
			makeSample("shop", 201, 1, "SELECT * FROM orders", startedAt, 500*time.Millisecond, 0, time.Millisecond),
			makeSample("shop", 202, 1, "SELECT * FROM orders", startedAt, 400*time.Millisecond, 0, time.Millisecond), // expected to be dropped by query cap
			makeSample("shop", 203, 2, "SELECT * FROM users", startedAt, 350*time.Millisecond, 0, time.Millisecond),
			makeSample("shop", 204, 3, "SELECT * FROM products", startedAt, 300*time.Millisecond, 0, time.Millisecond), // expected to be dropped by collect cap
		} {
			row := &state.LastRow
			collector.samples[newSampleKey(row.PID, row.QueryID.Int64, row.QueryStart)] = state
		}

		require.NoError(t, collector.fetchQuerySample(t.Context()))
		require.Empty(t, collector.samples)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Eventually(t, func() bool { return len(handler.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="201" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="500ms" queryid="1"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="201" leader_pid="" user="" backend_type="" state="waiting" xid="0" xmin="0" wait_time="1ms" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[]" queryid="1"`, entries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[2].Labels)
		require.Equal(t, `level="info" datname="shop" pid="203" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="350ms" queryid="2"`, entries[2].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT}, entries[3].Labels)
		require.Equal(t, `level="info" datname="shop" pid="203" leader_pid="" user="" backend_type="" state="waiting" xid="0" xmin="0" wait_time="1ms" wait_event_type="Lock" wait_event="relation" wait_event_name="Lock:relation" blocked_by_pids="[]" queryid="2"`, entries[3].Line)
	})

	t.Run("per-query cap keys include the SQL text fingerprint", func(t *testing.T) {
		if !pgfingerprint.Supported() {
			t.Skip("SQL fingerprinting requires cgo")
		}

		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		collector, err := NewQuerySamples(QuerySamplesArguments{
			EntryHandler:       handler,
			Logger:             util.TestAlloyLogger(t).Slog(),
			MaxSamplesPerQuery: 1,
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		collector.emitSamplesWithLimits([]*SampleState{
			makeSample("shop", 301, 42, "SELECT * FROM public.orders", startedAt, 100*time.Millisecond, 0, 0),
			makeSample("shop", 302, 42, "SELECT * FROM orders", startedAt, 200*time.Millisecond, 0, 0),
		})

		require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="302" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="200ms" queryid="42"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="301" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="100ms" queryid="42"`, entries[1].Line)
	})

	t.Run("equal duration and CPU use query start, PID, and query ID as tie-breakers", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		collector, err := NewQuerySamples(QuerySamplesArguments{
			EntryHandler:         handler,
			Logger:               util.TestAlloyLogger(t).Slog(),
			MaxSamplesPerCollect: 3,
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		collector.emitSamplesWithLimits([]*SampleState{
			makeSample("shop", 202, 1, "SELECT * FROM orders", startedAt, time.Second, 10*time.Millisecond, 0),
			makeSample("shop", 201, 3, "SELECT * FROM orders", startedAt, time.Second, 10*time.Millisecond, 0),
			makeSample("shop", 201, 1, "SELECT * FROM orders", startedAt, time.Second, 10*time.Millisecond, 0),
			makeSample("shop", 100, 1, "SELECT * FROM orders", startedAt.Add(time.Second), time.Second, 10*time.Millisecond, 0),
		})

		require.Eventually(t, func() bool { return len(handler.Received()) == 3 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="201" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="1s" queryid="1" cpu_time="10ms"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="201" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="1s" queryid="3" cpu_time="10ms"`, entries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[2].Labels)
		require.Equal(t, `level="info" datname="shop" pid="202" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="1s" queryid="1" cpu_time="10ms"`, entries[2].Line)
	})

	t.Run("zero limits leave all samples uncapped", func(t *testing.T) {
		handler := loki.NewCollectingHandler()
		defer handler.Stop()
		collector, err := NewQuerySamples(QuerySamplesArguments{
			EntryHandler: handler,
			Logger:       util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startedAt := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
		collector.emitSamplesWithLimits([]*SampleState{
			makeSample("shop", 401, 42, "SELECT * FROM orders", startedAt, 1*time.Second, 0, 0),
			makeSample("shop", 402, 42, "SELECT * FROM orders", startedAt, 2*time.Second, 0, 0),
			makeSample("shop", 403, 42, "SELECT * FROM orders", startedAt, 3*time.Second, 0, 0),
		})

		require.Eventually(t, func() bool { return len(handler.Received()) == 3 }, 5*time.Second, 20*time.Millisecond)
		entries := handler.Received()
		require.Len(t, entries, 3)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
		require.Equal(t, `level="info" datname="shop" pid="401" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="1s" queryid="42"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[1].Labels)
		require.Equal(t, `level="info" datname="shop" pid="402" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="2s" queryid="42"`, entries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[2].Labels)
		require.Equal(t, `level="info" datname="shop" pid="403" leader_pid="" user="" app="" client="" backend_type="" state="active" xid="0" xmin="0" xact_time="" query_time="3s" queryid="42"`, entries[2].Line)
	})
}

func TestClassifyPostgresWaitEventType(t *testing.T) {
	testCases := []struct {
		name     string
		rawType  string
		event    string
		expected string
	}{
		// IO
		{"IO_DataFileRead", "IO", "DataFileRead", "IO Wait"},
		{"IO_AuroraStorageLogAllocate", "IO", "AuroraStorageLogAllocate", "IO Wait"},
		{"IO_SnapbuildSync", "IO", "SnapbuildSync", "IO Wait"},

		// Network
		{"Client_ClientRead", "Client", "ClientRead", "Network Wait"},
		{"Client_ClientWrite", "Client", "ClientWrite", "Network Wait"},

		// Lock (cascade)
		{"Lock_relation", "Lock", "relation", "Lock Wait"},
		{"Lock_transactionid", "Lock", "transactionid", "Lock Wait"},
		{"Lock_extend", "Lock", "extend", "Lock Wait"},

		// Engine
		{"LWLock_BufferMapping", "LWLock", "BufferMapping", "Engine Wait"},
		{"LWLock_BufferContent", "LWLock", "BufferContent", "Engine Wait"},
		{"LWLock_WALInsert", "LWLock", "WALInsert", "Engine Wait"},
		{"LWLock_LockManager", "LWLock", "LockManager", "Engine Wait"},
		{"LWLock_pg_stat_statements", "LWLock", "pg_stat_statements", "Engine Wait"},
		{"BufferPin", "BufferPin", "BufferPin", "Engine Wait"},
		{"IPC_BufferIO", "IPC", "BufferIO", "Engine Wait"},
		{"IPC_MessageQueueSend", "IPC", "MessageQueueSend", "Engine Wait"},
		{"IPC_ParallelFinish", "IPC", "ParallelFinish", "Engine Wait"},

		// Replication: name-rule wins over the raw type (Client/Activity/IPC/Timeout
		// all route here when the event name matches the replication prefix list).
		{"Client_WalSenderWaitForWAL", "Client", "WalSenderWaitForWAL", "Replication Wait"},
		{"Activity_WalSenderMain", "Activity", "WalSenderMain", "Replication Wait"},
		{"IPC_SyncRep", "IPC", "SyncRep", "Replication Wait"},
		{"Timeout_RecoveryApplyDelay", "Timeout", "RecoveryApplyDelay", "Replication Wait"},
		{"LogicalApplyOffsetUpdate", "IPC", "LogicalApplyOffsetUpdate", "Replication Wait"},
		{"LogicalApplySendData", "IPC", "LogicalApplySendData", "Replication Wait"},
		{"WalReceiverMain", "Activity", "WalReceiverMain", "Replication Wait"},
		{"WalReceiverWaitStart", "IPC", "WalReceiverWaitStart", "Replication Wait"},
		{"ReplicationSlotDrop", "IPC", "ReplicationSlotDrop", "Replication Wait"},
		{"ReplicationOriginDrop", "IPC", "ReplicationOriginDrop", "Replication Wait"},
		// PG 17+ replication-slot sync between primary and standby.
		{"ReplicationSlotsyncMain", "Activity", "ReplicationSlotsyncMain", "Replication Wait"},
		// Standby recovery conflicts.
		{"RecoveryConflictSnapshot", "IPC", "RecoveryConflictSnapshot", "Replication Wait"},
		{"RecoveryConflictBufferpin", "IPC", "RecoveryConflictBufferpin", "Replication Wait"},

		// Other
		{"Activity_AutoVacuumMain", "Activity", "AutoVacuumMain", "Other Wait"},
		{"Timeout_SpinDelay", "Timeout", "SpinDelay", "Other Wait"},
		{"Timeout_PgSleep", "Timeout", "PgSleep", "Other Wait"},
		{"Extension", "Extension", "Extension", "Other Wait"},
		{"InjectionPoint", "InjectionPoint", "InjectionPoint", "Other Wait"},
		// PG 17+ WAL summarizer is for incremental backup, not replication.
		{"WalSummarizerWal", "Activity", "WalSummarizerWal", "Other Wait"},

		// idle row appears with empty type and event name "idle"
		{"idle_event", "", "idle", "Other Wait"},
		{"unknown_type", "unknown_type", "Whatever", "Other Wait"},
		{"empty", "", "", "Other Wait"},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			result := classifyPostgresWaitEventType(tc.rawType, tc.event)
			require.Equal(t, tc.expected, result)
		})
	}
}
