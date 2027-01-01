package collector

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/util"
)

var querySampleColumns = []string{
	"now",
	"database_name",
	"session_id",
	"request_id",
	"start_time",
	"login_name",
	"original_login_name",
	"host_name",
	"program_name",
	"client_net_address",
	"client_tcp_port",
	"query_hash",
	"cpu_time",
	"total_elapsed_time",
	"reads",
	"writes",
	"logical_reads",
	"row_count",
	"statement_text",
	"exec_context_id",
	"wait_type",
	"wait_duration_ms",
	"blocking_session_id",
	"resource_description",
}

var (
	querySampleNow   = time.Date(2026, 9, 9, 13, 0, 10, 0, time.UTC)
	querySampleStart = querySampleNow.Add(-10 * time.Second)
)

func querySampleValues(overrides ...func([]driver.Value)) []driver.Value {
	values := []driver.Value{
		querySampleNow,
		testDatabase,
		int64(51),
		int64(0),
		querySampleStart,
		"app_user",
		"app_login",
		"app-host",
		"orders-api",
		"10.0.0.2",
		int64(54321),
		queryHashBytes,
		int64(90_000),
		int64(10_000),
		int64(7),
		int64(3),
		int64(42),
		int64(5),
		"SELECT * FROM orders /*traceparent='00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01'*/",
		int64(2),
		"LCK_M_S",
		int64(250),
		int64(77),
		"keylock hobtid=42 dbid=5",
	}
	for _, override := range overrides {
		override(values)
	}
	return values
}

func querySampleRows(rows ...[]driver.Value) *sqlmock.Rows {
	result := sqlmock.NewRows(querySampleColumns)
	for _, row := range rows {
		result.AddRow(row...)
	}
	return result
}

// registeredHashes returns the registry applySnapshot admits new requests
// from, with the given hashes registered for testDatabase.
func registeredHashes(hashes ...string) map[queryMetricsKey]struct{} {
	registered := make(map[queryMetricsKey]struct{}, len(hashes))
	for _, hash := range hashes {
		registered[queryMetricsKey{database: testDatabase, queryHash: hash}] = struct{}{}
	}
	return registered
}

// fakeSampleTracker is a fakeTracker that also reports the databases
// query_samples may sample with discovery.
type fakeSampleTracker struct {
	fakeTracker
	accessible map[string]struct{}
}

func (f fakeSampleTracker) AccessibleDatabases() map[string]struct{} {
	return f.accessible
}

// sampleTrackerFor returns a tracker of the given hashes in testDatabase,
// which is accessible.
func sampleTrackerFor(hashes ...string) fakeSampleTracker {
	return fakeSampleTracker{
		fakeTracker: fakeTracker{hashes: map[string][]string{testDatabase: hashes}},
		accessible:  map[string]struct{}{testDatabase: {}},
	}
}

func newQuerySamplesForTest(t *testing.T, db *sql.DB, handler loki.EntryHandler, tracker QuerySampleTracker, opts ...func(*QuerySamplesArguments)) *QuerySamples {
	t.Helper()
	args := QuerySamplesArguments{
		DB:              db,
		CollectInterval: time.Minute,
		Tracker:         tracker,
		EntryHandler:    handler,
		Logger:          util.TestAlloyLogger(t).Slog(),
	}
	for _, opt := range opts {
		opt(&args)
	}
	collector, err := NewQuerySamples(args)
	require.NoError(t, err)
	return collector
}

func expectQuerySamples(t *testing.T, mock sqlmock.Sqlmock, hashes, users []string, rows *sqlmock.Rows) {
	t.Helper()
	query, args, err := buildQuerySamplesStatement(hashes, users, nil, false)
	require.NoError(t, err)
	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(rows)
}

func TestBuildQuerySamplesStatement(t *testing.T) {
	query, args, err := buildQuerySamplesStatement(
		[]string{"ffeeddccbbaa9988", testHash, testHash},
		[]string{"admin", "monitor"}, nil, false)
	require.NoError(t, err)
	require.Contains(t, query, `r.query_hash IN (@h0, @h1)`)
	require.Contains(t, query, `s.original_login_name NOT IN (@u0, @u1)`)
	require.Equal(t, []driver.Value{
		sql.Named("h0", queryHashBytes),
		sql.Named("h1", []byte{0xff, 0xee, 0xdd, 0xcc, 0xbb, 0xaa, 0x99, 0x88}),
		sql.Named("u0", "admin"),
		sql.Named("u1", "monitor"),
		sql.Named("exclude_current_user", false),
		sql.Named("collector_app_name", "grafana:alloy:database_observability"),
		sql.Named("collector_marker", "/* grafana:alloy:database_observability */"),
	}, namedArgs(args))

	query, args, err = buildQuerySamplesStatement([]string{testHash}, nil, nil, false)
	require.NoError(t, err)
	require.NotContains(t, query, "original_login_name NOT IN")
	require.Contains(t, query, `AND r.database_id = DB_ID()`)
	require.Len(t, args, 4)

	query, args, err = buildDatabasesQuerySamplesStatement([]string{"db_b", "db_a", "db_b"}, []string{testHash}, nil, nil, false)
	require.NoError(t, err)
	require.Contains(t, query, `AND DB_NAME(r.database_id) IN (@d0, @d1)`)
	require.NotContains(t, query, "DB_ID()")
	require.Equal(t, []driver.Value{
		sql.Named("d0", "db_a"),
		sql.Named("d1", "db_b"),
		sql.Named("h0", queryHashBytes),
		sql.Named("exclude_current_user", false),
		sql.Named("collector_app_name", "grafana:alloy:database_observability"),
		sql.Named("collector_marker", "/* grafana:alloy:database_observability */"),
	}, namedArgs(args))
	_, _, err = buildDatabasesQuerySamplesStatement(nil, []string{testHash}, nil, nil, false)
	require.ErrorContains(t, err, "without databases")

	_, _, err = buildQuerySamplesStatement(nil, nil, nil, false)
	require.ErrorContains(t, err, "without query hashes")
	_, _, err = buildQuerySamplesStatement([]string{"not-hex"}, nil, nil, false)
	require.ErrorContains(t, err, "failed to decode")
	_, _, err = buildQuerySamplesStatement([]string{"0011"}, nil, nil, false)
	require.ErrorContains(t, err, "expected 8 bytes")

	query, args, err = buildQuerySamplesStatement(
		[]string{testHash},
		[]string{"admin"},
		[]string{"app_reader", "batch_user"},
		false,
	)
	require.NoError(t, err)
	require.Contains(t, query, `s.original_login_name NOT IN (@u0) AND s.original_login_name IN (@iu0, @iu1)`)
	require.Equal(t, []driver.Value{
		sql.Named("h0", queryHashBytes),
		sql.Named("u0", "admin"),
		sql.Named("iu0", "app_reader"),
		sql.Named("iu1", "batch_user"),
		sql.Named("exclude_current_user", false),
		sql.Named("collector_app_name", "grafana:alloy:database_observability"),
		sql.Named("collector_marker", "/* grafana:alloy:database_observability */"),
	}, namedArgs(args))
}

func TestNewQuerySamplesNormalizesExcludedUsers(t *testing.T) {
	collector, err := NewQuerySamples(QuerySamplesArguments{
		Logger:       util.TestAlloyLogger(t).Slog(),
		ExcludeUsers: []string{"monitor", "admin", "monitor"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"admin", "monitor"}, collector.excludeUsers)
}

func TestNewQuerySamplesMergesExcludedDatabases(t *testing.T) {
	collector, err := NewQuerySamples(QuerySamplesArguments{
		Logger:           util.TestAlloyLogger(t).Slog(),
		ExcludeDatabases: []string{"books_store", "tempdb", "books_store"},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"master", "model", "msdb", "tempdb", "books_store"}, collector.excludeDatabases)
	require.True(t, collector.databaseExcluded("TempDB"))
}

func TestQuerySamples_NoTrackerIsNoOp(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	collector := newQuerySamplesForTest(t, db, handler, nil)
	require.NoError(t, collector.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, handler.Received())
}

func TestQuerySamples_SkipsUnavailableQueryStore(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	collector := newQuerySamplesForTest(t, db, handler, sampleTrackerFor(testHash))
	mockSelectQueryStoreState(mock, "OFF")

	require.NoError(t, collector.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, handler.Received())
}

func TestQuerySamples_DiscoverySamplesTrackedQueriesOfEachDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	const otherHash = "aabbccddeeff0011"
	otherHashBytes := []byte{0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x00, 0x11}
	tracker := fakeSampleTracker{
		fakeTracker: fakeTracker{hashes: map[string][]string{
			"db_a":     {testHash},
			"db_b":     {otherHash},
			"excluded": {testHash},
		}},
		accessible: map[string]struct{}{"db_a": {}, "db_b": {}, "excluded": {}},
	}
	collector := newQuerySamplesForTest(t, db, handler, tracker, func(args *QuerySamplesArguments) {
		args.DiscoverDatabases = true
		args.ExcludeDatabases = []string{"excluded"}
	})

	inDatabase := func(database string, sessionID int64, hash []byte) []driver.Value {
		return querySampleValues(func(values []driver.Value) {
			values[1] = database
			values[2] = sessionID
			values[11] = hash
		})
	}

	// No Query Store preflight runs: one statement samples every tracked,
	// non-excluded database.
	query, args, err := buildDatabasesQuerySamplesStatement([]string{"db_a", "db_b"}, []string{testHash, otherHash}, nil, nil, false)
	require.NoError(t, err)
	mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().
		WillReturnRows(querySampleRows(
			inDatabase("db_a", 51, queryHashBytes),
			// db_b runs a query_hash that's only tracked for db_a.
			inDatabase("db_b", 52, queryHashBytes),
			inDatabase("db_b", 53, otherHashBytes),
		))
	require.NoError(t, collector.collect(t.Context()))
	require.Len(t, collector.samples, 2)

	// The admitted requests finish.
	mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().WillReturnRows(querySampleRows())
	require.NoError(t, collector.collect(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(handler.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
	var samples []string
	for _, entry := range handler.Received() {
		if entry.Labels["op"] == database_observability.OP_QUERY_SAMPLE {
			samples = append(samples, entry.Line)
		}
	}
	require.Len(t, samples, 2)
	require.Contains(t, samples[0], `database="db_a"`)
	require.Contains(t, samples[0], `session_id="51"`)
	require.Contains(t, samples[1], `database="db_b"`)
	require.Contains(t, samples[1], `session_id="53"`)
}

func TestQuerySamples_DiscoveryStopsSamplingADatabaseThatIsNoLongerAccessible(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	tracker := fakeSampleTracker{
		fakeTracker: fakeTracker{hashes: map[string][]string{"db_a": {testHash}, "db_b": {testHash}}},
		accessible:  map[string]struct{}{"db_a": {}, "db_b": {}},
	}
	collector := newQuerySamplesForTest(t, db, handler, tracker, func(args *QuerySamplesArguments) {
		args.DiscoverDatabases = true
	})

	inDatabase := func(database string, sessionID int64) []driver.Value {
		return querySampleValues(func(values []driver.Value) {
			values[1] = database
			values[2] = sessionID
		})
	}

	query, args, err := buildDatabasesQuerySamplesStatement([]string{"db_a", "db_b"}, []string{testHash}, nil, nil, false)
	require.NoError(t, err)
	mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().
		WillReturnRows(querySampleRows(inDatabase("db_a", 51), inDatabase("db_b", 52)))
	require.NoError(t, collector.collect(t.Context()))
	require.Len(t, collector.samples, 2)

	// The latest listing no longer returns db_b, although its query_hash is
	// still tracked: db_b isn't sampled, and its admitted request is dropped
	// without being emitted.
	delete(tracker.accessible, "db_b")
	query, args, err = buildDatabasesQuerySamplesStatement([]string{"db_a"}, []string{testHash}, nil, nil, false)
	require.NoError(t, err)
	mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().WillReturnRows(querySampleRows())
	require.NoError(t, collector.collect(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	for _, entry := range handler.Received() {
		require.Contains(t, entry.Line, `database="db_a"`)
	}
	require.Empty(t, collector.samples)
}

func TestQuerySamples_DiscoverySamplesNothingBeforeTheFirstListing(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	tracker := fakeSampleTracker{fakeTracker: fakeTracker{hashes: map[string][]string{"db_a": {testHash}}}}
	collector := newQuerySamplesForTest(t, db, handler, tracker, func(args *QuerySamplesArguments) {
		args.DiscoverDatabases = true
	})

	// An unexpected sampling statement would fail the collection.
	require.NoError(t, collector.collect(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, collector.samples)
}

func TestQuerySamples_SkipsExcludedDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	collector := newQuerySamplesForTest(t, db, handler, sampleTrackerFor(testHash), func(args *QuerySamplesArguments) {
		args.ExcludeDatabases = []string{"BOOKS_STORE"}
	})
	mockSelectQueryStoreState(mock, "READ_WRITE")

	require.NoError(t, collector.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, handler.Received())
}

func TestQuerySamples_IncludeDatabases(t *testing.T) {
	collector, err := NewQuerySamples(QuerySamplesArguments{
		Logger:           util.TestAlloyLogger(t).Slog(),
		IncludeDatabases: []string{"books_store"},
	})
	require.NoError(t, err)
	require.False(t, collector.databaseExcluded("BOOKS_STORE"))
	require.True(t, collector.databaseExcluded("other_db"))
	require.True(t, collector.databaseExcluded("master"))
}

func TestQuerySamples_CollectAndFinalize(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()

	users := []string{"alloy_monitor"}
	collector := newQuerySamplesForTest(t, db, handler, sampleTrackerFor(testHash), func(args *QuerySamplesArguments) {
		args.ExcludeUsers = users
	})

	expectQuerySamples(t, mock, []string{testHash}, users, querySampleRows(querySampleValues()))
	require.NoError(t, collector.collect(context.Background()))
	require.Len(t, collector.samples, 1)
	require.Empty(t, handler.Received())

	expectQuerySamples(t, mock, []string{testHash}, users, querySampleRows())
	require.NoError(t, collector.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
	require.True(t, entries[0].Timestamp.Equal(querySampleStart))
	require.Equal(t, entries[0].Timestamp, entries[1].Timestamp)

	require.Contains(t, entries[0].Line, `database="books_store"`)
	require.Contains(t, entries[0].Line, `query_hash="0011223344556677"`)
	require.Contains(t, entries[0].Line, `client_address="10.0.0.2"`)
	require.Contains(t, entries[0].Line, `client_port="54321"`)
	require.Contains(t, entries[0].Line, `session_id="51" request_id="0"`)
	require.Contains(t, entries[0].Line, `cpu_time="90000ms"`)
	require.Contains(t, entries[0].Line, `elapsed_time="10s" elapsed_time_ms="10000"`)
	require.Contains(t, entries[0].Line, `traceparent="00-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-bbbbbbbbbbbbbbbb-01"`)
	require.NotContains(t, entries[0].Line, ` query=`)

	require.Contains(t, entries[1].Line, `wait_event_type="Lock Wait"`)
	require.Contains(t, entries[1].Line, `wait_event_name="LCK_M_S"`)
	require.Contains(t, entries[1].Line, `exec_context_id="2"`)
	require.Contains(t, entries[1].Line, `blocking_session_id="77"`)
	require.Contains(t, entries[1].Line, `wait_time="250ms"`)
}

func TestQuerySamples_OmitsClientPortWhenUnavailable(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash)
	row := querySampleRow{
		Now:           querySampleNow,
		DatabaseName:  testDatabase,
		SessionID:     51,
		RequestID:     0,
		StartTime:     querySampleStart,
		QueryHash:     testHash,
		ClientAddress: sql.NullString{String: "10.0.0.2", Valid: true},
	}

	collector.applySnapshot([]querySampleRow{row}, registered)
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool { return len(handler.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
	require.Contains(t, handler.Received()[0].Line, `client_address="10.0.0.2"`)
	require.NotContains(t, handler.Received()[0].Line, `client_port=`)

	row.ClientPort = sql.NullInt64{Valid: true}
	collector.applySnapshot([]querySampleRow{row}, registered)
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	require.Contains(t, handler.Received()[1].Line, `client_port="0"`)
}

func TestQuerySamples_OmitsBlockingSessionIDWhenUnavailable(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash)
	row := querySampleRow{
		Now:            querySampleNow,
		DatabaseName:   testDatabase,
		SessionID:      51,
		RequestID:      0,
		StartTime:      querySampleStart,
		QueryHash:      testHash,
		ExecContextID:  sql.NullInt64{Int64: 2, Valid: true},
		WaitType:       sql.NullString{String: "LCK_M_S", Valid: true},
		WaitDurationMs: sql.NullInt64{Int64: 100, Valid: true},
	}

	collector.applySnapshot([]querySampleRow{row}, registered)
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, handler.Received()[1].Labels)
	require.NotContains(t, handler.Received()[1].Line, `blocking_session_id=`)

	row.BlockingSessionID = sql.NullInt64{Valid: true}
	collector.applySnapshot([]querySampleRow{row}, registered)
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool { return len(handler.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
	require.Contains(t, handler.Received()[3].Line, `blocking_session_id="0"`)
}

func TestQuerySamples_RawQueryIsOptInAndQuoted(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler:          handler,
		Logger:                util.TestAlloyLogger(t).Slog(),
		DisableQueryRedaction: true,
	})
	require.NoError(t, err)

	row := querySampleRow{
		Now:           querySampleNow,
		DatabaseName:  testDatabase,
		SessionID:     51,
		RequestID:     0,
		StartTime:     querySampleStart,
		QueryHash:     testHash,
		StatementText: sql.NullString{String: "SELECT \"secret\"\nFROM t", Valid: true},
	}
	collector.applySnapshot([]querySampleRow{row}, registeredHashes(testHash))
	collector.applySnapshot(nil, registeredHashes(testHash))

	require.Eventually(t, func() bool { return len(handler.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
	require.Contains(t, handler.Received()[0].Line, `query="SELECT \"secret\"\nFROM t"`)
}

func TestQuerySamples_TaskWaitTracking(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	base := querySampleRow{
		Now:           querySampleNow,
		DatabaseName:  testDatabase,
		SessionID:     51,
		RequestID:     0,
		StartTime:     querySampleStart,
		QueryHash:     testHash,
		ExecContextID: sql.NullInt64{Int64: 2, Valid: true},
		WaitType:      sql.NullString{String: "LCK_M_S", Valid: true},
		WaitDurationMs: sql.NullInt64{
			Int64: 100,
			Valid: true,
		},
		Resource: sql.NullString{String: "keylock", Valid: true},
	}
	registered := registeredHashes(testHash)
	collector.applySnapshot([]querySampleRow{base}, registered)

	extended := base
	extended.Now = extended.Now.Add(time.Second)
	extended.WaitDurationMs.Int64 = 250
	collector.applySnapshot([]querySampleRow{extended}, registered)

	reset := extended
	reset.Now = reset.Now.Add(time.Second)
	reset.WaitDurationMs.Int64 = 50
	collector.applySnapshot([]querySampleRow{reset}, registered)

	notWaiting := reset
	notWaiting.Now = notWaiting.Now.Add(time.Second)
	notWaiting.ExecContextID = sql.NullInt64{}
	notWaiting.WaitType = sql.NullString{}
	notWaiting.WaitDurationMs = sql.NullInt64{}
	collector.applySnapshot([]querySampleRow{notWaiting}, registered)

	waitAgain := reset
	waitAgain.Now = waitAgain.Now.Add(2 * time.Second)
	waitAgain.WaitDurationMs.Int64 = 20
	collector.applySnapshot([]querySampleRow{waitAgain}, registered)
	collector.applySnapshot(nil, registered)

	require.Eventually(t, func() bool { return len(handler.Received()) == 4 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	for _, entry := range entries[1:] {
		require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entry.Labels)
	}
	require.Contains(t, entries[1].Line, `wait_time="250ms"`)
	require.Contains(t, entries[2].Line, `wait_time="50ms"`)
	require.Contains(t, entries[3].Line, `wait_time="20ms"`)
}

func TestQuerySamples_WaitOccurrencesAreCapped(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash)
	base := querySampleRow{
		Now:            querySampleNow,
		DatabaseName:   testDatabase,
		SessionID:      51,
		RequestID:      0,
		StartTime:      querySampleStart,
		QueryHash:      testHash,
		ExecContextID:  sql.NullInt64{Int64: 2, Valid: true},
		WaitType:       sql.NullString{String: "LCK_M_S", Valid: true},
		WaitDurationMs: sql.NullInt64{Int64: 100, Valid: true},
	}

	const extra = 5
	for i := 0; i < maxWaitOccurrencesPerRequest+extra; i++ {
		row := base
		row.Now = querySampleNow.Add(time.Duration(i) * time.Second)
		// A unique resource each poll changes the wait identity, forcing a new
		// occurrence attempt on every snapshot.
		row.Resource = sql.NullString{String: fmt.Sprintf("keylock-%d", i), Valid: true}
		collector.applySnapshot([]querySampleRow{row}, registered)
	}

	key := newQuerySampleKey(base)
	state, ok := collector.samples[key]
	require.True(t, ok, "request should still be tracked")
	require.Len(t, state.waits.occurrences, maxWaitOccurrencesPerRequest, "occurrences are capped")
	require.Equal(t, extra, state.waits.dropped, "occurrence attempts beyond the cap are counted as dropped")
	require.True(t, state.capWarned, "the cap crossing is recorded once")

	// Tearing down the request flushes at most one wait event per retained
	// occurrence (plus the query sample), so the emission burst is bounded by the cap.
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool {
		return len(handler.Received()) == maxWaitOccurrencesPerRequest+1
	}, 5*time.Second, 20*time.Millisecond)
}

func TestQuerySamples_ParallelWaitsProduceOneSample(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	first := querySampleRow{
		Now:           querySampleNow,
		DatabaseName:  testDatabase,
		SessionID:     51,
		RequestID:     0,
		StartTime:     querySampleStart,
		QueryHash:     testHash,
		ExecContextID: sql.NullInt64{Int64: 2, Valid: true},
		WaitType:      sql.NullString{String: "PAGEIOLATCH_SH", Valid: true},
		WaitDurationMs: sql.NullInt64{
			Int64: 20,
			Valid: true,
		},
	}
	second := first
	second.ExecContextID.Int64 = 3
	second.WaitType.String = "CXPACKET"
	second.WaitDurationMs.Int64 = 30

	collector.applySnapshot([]querySampleRow{first, second}, registeredHashes(testHash))
	collector.applySnapshot(nil, registeredHashes(testHash))

	require.Eventually(t, func() bool { return len(handler.Received()) == 3 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Contains(t, entries[1].Line, `wait_event_type="IO Wait"`)
	require.Contains(t, entries[2].Line, `wait_event_type="Engine Wait"`)
}

func TestQuerySamples_RegistryControlsAdmissionAndPinsExistingRequests(t *testing.T) {
	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	admitted := querySampleRow{
		Now:          querySampleNow,
		DatabaseName: testDatabase,
		SessionID:    51,
		RequestID:    0,
		StartTime:    querySampleStart,
		QueryHash:    testHash,
	}
	collector.applySnapshot([]querySampleRow{admitted}, registeredHashes(testHash))

	updated := admitted
	updated.Now = updated.Now.Add(time.Second)
	newRequest := updated
	newRequest.SessionID = 52
	collector.applySnapshot([]querySampleRow{updated, newRequest}, registeredHashes())

	require.Len(t, collector.samples, 1, "the admitted request remains pinned while a new request is rejected")
	collector.applySnapshot(nil, registeredHashes())
	require.Eventually(t, func() bool { return len(handler.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
}

func TestQuerySamples_CollectKeepsAdmittedHashPinned(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	tracker := sampleTrackerFor(testHash)
	collector := newQuerySamplesForTest(t, db, handler, tracker)

	expectQuerySamples(t, mock, []string{testHash}, nil, querySampleRows(querySampleValues()))
	require.NoError(t, collector.collect(context.Background()))
	require.Len(t, collector.samples, 1)

	tracker.hashes[testDatabase] = nil
	expectQuerySamples(t, mock, []string{testHash}, nil, querySampleRows(querySampleValues()))
	require.NoError(t, collector.collect(context.Background()))
	require.Len(t, collector.samples, 1)

	expectQuerySamples(t, mock, []string{testHash}, nil, querySampleRows())
	require.NoError(t, collector.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
}

func TestQuerySamples_ConcurrentRequestsAndRequestIDReuse(t *testing.T) {
	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	first := querySampleRow{
		Now:          querySampleNow,
		DatabaseName: testDatabase,
		SessionID:    51,
		RequestID:    0,
		StartTime:    querySampleStart,
		QueryHash:    testHash,
	}
	second := first
	second.SessionID = 52
	reused := first
	reused.StartTime = first.StartTime.Add(time.Second)

	registered := registeredHashes(testHash)
	collector.applySnapshot([]querySampleRow{first, second, reused}, registered)
	require.Len(t, collector.samples, 3)
	collector.applySnapshot(nil, registered)
	require.Eventually(t, func() bool { return len(handler.Received()) == 3 }, 5*time.Second, 20*time.Millisecond)
}

func TestQuerySamples_DatabaseSwitchCompletesSampleAndReadmits(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler: handler,
		Logger:       util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	inTracked := querySampleRow{
		Now:            querySampleNow,
		DatabaseName:   testDatabase,
		SessionID:      51,
		RequestID:      0,
		StartTime:      querySampleStart,
		QueryHash:      testHash,
		ExecContextID:  sql.NullInt64{Int64: 0, Valid: true},
		WaitType:       sql.NullString{String: "LCK_M_S", Valid: true},
		WaitDurationMs: sql.NullInt64{Int64: 100, Valid: true},
	}
	// The same batch moves on with USE and runs the same statement in a
	// database where its query_hash isn't tracked.
	inUntracked := inTracked
	inUntracked.Now = inUntracked.Now.Add(time.Second)
	inUntracked.DatabaseName = "other_db"
	inUntracked.WaitType.String = "PAGEIOLATCH_SH"
	inUntracked.WaitDurationMs.Int64 = 300

	registered := registeredHashes(testHash)
	collector.applySnapshot([]querySampleRow{inTracked}, registered)
	require.Len(t, collector.samples, 1)
	collector.applySnapshot([]querySampleRow{inUntracked}, registered)

	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Contains(t, entries[0].Line, `database="books_store"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `database="books_store"`)
	require.Contains(t, entries[1].Line, `wait_event_name="LCK_M_S"`)
	require.Contains(t, entries[1].Line, `wait_time="100ms"`)
	require.Empty(t, collector.samples, "the request in the untracked database isn't admitted")
}

func TestQuerySamples_QueryAndRowErrorsPreserveState(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector := newQuerySamplesForTest(t, db, handler, sampleTrackerFor(testHash))

	collector.applySnapshot([]querySampleRow{{
		Now:          querySampleNow,
		DatabaseName: testDatabase,
		SessionID:    51,
		RequestID:    0,
		StartTime:    querySampleStart,
		QueryHash:    testHash,
	}}, registeredHashes(testHash))

	query, args, err := buildQuerySamplesStatement([]string{testHash}, nil, nil, false)
	require.NoError(t, err)
	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(query).WithArgs(namedArgs(args)...).WillReturnError(errors.New("permission denied"))
	require.ErrorContains(t, collector.collect(context.Background()), "permission denied")
	require.Len(t, collector.samples, 1)
	require.Empty(t, handler.Received())

	rows := querySampleRows(querySampleValues(), querySampleValues(func(values []driver.Value) {
		values[2] = int64(52)
	})).RowError(1, errors.New("row failed"))
	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(rows)
	require.ErrorContains(t, collector.collect(context.Background()), "row failed")
	require.Len(t, collector.samples, 1)
	require.Empty(t, handler.Received())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQuerySamples_StartStop(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()
	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector := newQuerySamplesForTest(t, db, handler, nil)

	require.NoError(t, collector.Start(t.Context()))
	require.Eventually(t, func() bool { return !collector.Stopped() }, 5*time.Second, 20*time.Millisecond)
	collector.Stop()
	require.True(t, collector.Stopped())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestClassifySQLServerWaitEventType(t *testing.T) {
	testCases := []struct {
		waitType string
		expected string
	}{
		{waitType: "HADR_FILESTREAM_IOMGR_IOCOMPLETION", expected: "Replication Wait"},
		{waitType: "DBMIRROR_SEND", expected: "Replication Wait"},
		{waitType: "REPL_SCHEMA_ACCESS", expected: "Replication Wait"},
		{waitType: "FCB_REPLICA_READ", expected: "Replication Wait"},
		{waitType: "LCK_M_S", expected: "Lock Wait"},
		{waitType: "PAGEIOLATCH_SH", expected: "IO Wait"},
		{waitType: "WRITELOG", expected: "IO Wait"},
		{waitType: "ASYNC_NETWORK_IO", expected: "Network Wait"},
		{waitType: "PAGELATCH_EX", expected: "Engine Wait"},
		{waitType: "CXPACKET", expected: "Engine Wait"},
		{waitType: "RESOURCE_SEMAPHORE_QUERY_COMPILE", expected: "Engine Wait"},
		{waitType: "WAITFOR", expected: "Other Wait"},
	}

	for _, tc := range testCases {
		t.Run(tc.waitType, func(t *testing.T) {
			require.Equal(t, tc.expected, classifySQLServerWaitEventType(tc.waitType))
		})
	}
}

func TestQuerySamples_SampleMinDurationDropsShortRequestsAndWaits(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler:      handler,
		Logger:            util.TestAlloyLogger(t).Slog(),
		SampleMinDuration: 100 * time.Millisecond,
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash)
	shortReq := querySampleRow{
		Now:               querySampleNow,
		DatabaseName:      testDatabase,
		SessionID:         51,
		RequestID:         0,
		StartTime:         querySampleStart,
		QueryHash:         testHash,
		ElapsedTimeMillis: 50,
		ExecContextID:     sql.NullInt64{Int64: 2, Valid: true},
		WaitType:          sql.NullString{String: "LCK_M_S", Valid: true},
		WaitDurationMs:    sql.NullInt64{Int64: 40, Valid: true},
	}
	growingReq := querySampleRow{
		Now:               querySampleNow,
		DatabaseName:      testDatabase,
		SessionID:         52,
		RequestID:         0,
		StartTime:         querySampleStart,
		QueryHash:         testHash,
		ElapsedTimeMillis: 20,
		ExecContextID:     sql.NullInt64{Int64: 2, Valid: true},
		WaitType:          sql.NullString{String: "PAGEIOLATCH_SH", Valid: true},
		WaitDurationMs:    sql.NullInt64{Int64: 15, Valid: true},
	}

	// Poll 1: both start below 100ms
	collector.applySnapshot([]querySampleRow{shortReq, growingReq}, registered)

	// Poll 2: shortReq completes at 50ms (< 100ms, dropped); growingReq grows to 150ms
	growingReq.Now = querySampleNow.Add(time.Second)
	growingReq.ElapsedTimeMillis = 150
	growingReq.WaitDurationMs.Int64 = 120
	collector.applySnapshot([]querySampleRow{growingReq}, registered)

	// Poll 3: growingReq completes at 150ms (>= 100ms, emitted)
	collector.applySnapshot(nil, registered)

	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Contains(t, entries[0].Line, `session_id="52"`)
	require.Contains(t, entries[0].Line, `elapsed_time_ms="150"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `session_id="52"`)
	require.Contains(t, entries[1].Line, `wait_time="120ms"`)
}

func TestQuerySamples_WaitEventMinDurationFiltersWaitOccurrences(t *testing.T) {
	defer goleak.VerifyNone(t)

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler:         handler,
		Logger:               util.TestAlloyLogger(t).Slog(),
		WaitEventMinDuration: 10 * time.Millisecond,
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash)
	base := querySampleRow{
		Now:               querySampleNow,
		DatabaseName:      testDatabase,
		SessionID:         51,
		RequestID:         0,
		StartTime:         querySampleStart,
		QueryHash:         testHash,
		ElapsedTimeMillis: 100,
	}

	// Task 1 has a 2ms wait (never grows above 10ms -> dropped).
	// Task 2 starts at 0ms on Poll 1 and grows to 25ms on Poll 2 (-> emitted).
	task1 := base
	task1.ExecContextID = sql.NullInt64{Int64: 1, Valid: true}
	task1.WaitType = sql.NullString{String: "CXPACKET", Valid: true}
	task1.WaitDurationMs = sql.NullInt64{Int64: 2, Valid: true}

	task2 := base
	task2.ExecContextID = sql.NullInt64{Int64: 2, Valid: true}
	task2.WaitType = sql.NullString{String: "LCK_M_S", Valid: true}
	task2.WaitDurationMs = sql.NullInt64{Int64: 0, Valid: true}

	collector.applySnapshot([]querySampleRow{task1, task2}, registered)

	task2Poll2 := task2
	task2Poll2.Now = querySampleNow.Add(time.Second)
	task2Poll2.WaitDurationMs.Int64 = 25
	collector.applySnapshot([]querySampleRow{task2Poll2}, registered)

	collector.applySnapshot(nil, registered)

	require.Eventually(t, func() bool { return len(handler.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `wait_event_name="LCK_M_S"`)
	require.Contains(t, entries[1].Line, `wait_time="25ms"`)
}

func TestQuerySamples_MaxSamplesPerQueryAndPerCollect(t *testing.T) {
	defer goleak.VerifyNone(t)

	const otherHash = "8899aabbccddeeff"

	handler := loki.NewCollectingHandler()
	defer handler.Stop()
	collector, err := NewQuerySamples(QuerySamplesArguments{
		EntryHandler:         handler,
		Logger:               util.TestAlloyLogger(t).Slog(),
		MaxSamplesPerQuery:   2,
		MaxSamplesPerCollect: 3,
	})
	require.NoError(t, err)

	registered := registeredHashes(testHash, otherHash)

	makeRow := func(sessionID int64, hash string, elapsedMs, cpuMs int64, waitType string) querySampleRow {
		return querySampleRow{
			Now:               querySampleNow,
			DatabaseName:      testDatabase,
			SessionID:         sessionID,
			RequestID:         0,
			StartTime:         querySampleStart,
			QueryHash:         hash,
			ElapsedTimeMillis: elapsedMs,
			CPUTimeMillis:     cpuMs,
			ExecContextID:     sql.NullInt64{Int64: 1, Valid: true},
			WaitType:          sql.NullString{String: waitType, Valid: true},
			WaitDurationMs:    sql.NullInt64{Int64: 50, Valid: true},
		}
	}

	// testHash has 3 requests:
	// - session 51: 100ms elapsed, 10ms cpu (dropped by MaxSamplesPerQuery=2)
	// - session 52: 300ms elapsed, 20ms cpu (kept, rank #1 overall)
	// - session 53: 300ms elapsed, 80ms cpu (kept, CPU tie-breaker puts it ahead of 52)
	// otherHash has 2 requests:
	// - session 61: 250ms elapsed, 50ms cpu (kept, 3rd overall under MaxSamplesPerCollect=3)
	// - session 62: 200ms elapsed, 40ms cpu (dropped by MaxSamplesPerCollect=3)
	snapshot := []querySampleRow{
		makeRow(51, testHash, 100, 10, "LCK_M_S"),
		makeRow(52, testHash, 300, 20, "LCK_M_X"),
		makeRow(53, testHash, 300, 80, "PAGEIOLATCH_SH"),
		makeRow(61, otherHash, 250, 50, "WRITELOG"),
		makeRow(62, otherHash, 200, 40, "CXPACKET"),
	}

	collector.applySnapshot(snapshot, registered)
	collector.applySnapshot(nil, registered)

	// 3 admitted samples, each with 1 wait event = 6 entries total.
	// Throttled sessions (51 and 62) must not emit either query_sample or wait_event_v2.
	require.Eventually(t, func() bool { return len(handler.Received()) == 6 }, 5*time.Second, 20*time.Millisecond)
	entries := handler.Received()

	// Entry pairs in priority order: session 53, session 52, session 61
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[0].Labels)
	require.Contains(t, entries[0].Line, `session_id="53"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `session_id="53"`)

	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[2].Labels)
	require.Contains(t, entries[2].Line, `session_id="52"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[3].Labels)
	require.Contains(t, entries[3].Line, `session_id="52"`)

	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_SAMPLE}, entries[4].Labels)
	require.Contains(t, entries[4].Line, `session_id="61"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_WAIT_EVENT_V2}, entries[5].Labels)
	require.Contains(t, entries[5].Line, `session_id="61"`)

	for _, entry := range entries {
		require.NotContains(t, entry.Line, `session_id="51"`)
		require.NotContains(t, entry.Line, `session_id="62"`)
	}
}
