package collector

import (
	"context"
	"database/sql/driver"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/DataDog/go-sqllexer"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/util"
)

type fakeTracker struct {
	hashes map[string][]string
}

func (f fakeTracker) GetQueryHashes(database string) []string {
	return f.hashes[database]
}

func trackerFor(hashes ...string) QueryTracker {
	return fakeTracker{hashes: map[string][]string{testDatabase: hashes}}
}

func mockQueryTextRows(rows ...[]driver.Value) *sqlmock.Rows {
	r := sqlmock.NewRows([]string{"query_hash", "query_sql_text"})
	for _, row := range rows {
		r.AddRow(row...)
	}
	return r
}

// namedArgs converts the collector's []any of sql.Named parameters into the
// []driver.Value that sqlmock's WithArgs expects.
func namedArgs(args []any) []driver.Value {
	out := make([]driver.Value, len(args))
	for i, a := range args {
		out[i] = a
	}
	return out
}

// expectQueryText sets up the two queries one collect cycle runs: the Query
// Store state preflight and the query text fetch filtered to hashes.
func expectQueryText(t *testing.T, mock sqlmock.Sqlmock, hashes []string, rows ...[]driver.Value) {
	t.Helper()

	query, args, err := buildQueryTextStatement(hashes, false)
	require.NoError(t, err)

	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(mockQueryTextRows(rows...))
}

func TestQueryDetails_NoTrackerIsNoOp(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         nil,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestQueryDetails_EmptyTrackerEmitsNothing(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		// Tracker is present but tracks nothing yet: no text query must run.
		Tracker: fakeTracker{hashes: map[string][]string{}},
		Logger:  util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mockSelectQueryStoreState(mock, "READ_WRITE")

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestQueryDetails_SkipsWhenQueryStoreUnavailable(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	// Query Store is OFF: no text query must run and nothing is emitted.
	mockSelectQueryStoreState(mock, "OFF")

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestQueryDetails_ObfuscatesAndTrimsQueryTextWithoutNormalizingStructure(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	tableRegistry := NewTableRegistry()
	tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{
		{database: testDatabase, schema: "dbo", tableName: "orders"},
		{database: testDatabase, schema: "dbo", tableName: "customers"},
	})

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		TableRegistry:   tableRegistry,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	queryText := "(@minTotal decimal(18,2))SELECT *\n\tFROM [dbo].[orders] o /* pick up the big ones */\n\tJOIN customers c ON c.id = o.customer_id\n\tWHERE o.total > 100 -- trailing comment\n\t"

	expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, queryText})

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 20*time.Millisecond)

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" querytext="SELECT *\n\tFROM [dbo].[orders] o  \n\tJOIN customers c ON c.id = o.customer_id\n\tWHERE o.total > ?"`, entries[0].Line)

	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"dbo.orders\",\"validated\":true},{\"table\":\"customers\",\"validated\":true}]"`, entries[1].Line)
}

func TestQueryDetails_ReadsPlanCacheOnReadOnlyReplica(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	query, args, err := buildPlanCacheQueryTextStatement([]string{testHash}, false)
	require.NoError(t, err)
	mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(mockQueryTextRows([]driver.Value{queryHashBytes, "SELECT title FROM books WHERE id = @id"}))

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" querytext="SELECT title FROM books WHERE id = @id"`, entries[0].Line)
}

func TestQueryDetailsMarksUpdateAliasAsNotValidated(t *testing.T) {
	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	tableRegistry := NewTableRegistry()
	tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{
		{database: testDatabase, schema: "dbo", tableName: "rentals"},
	})

	c, err := NewQueryDetails(QueryDetailsArguments{
		EntryHandler:  lokiClient,
		TableRegistry: tableRegistry,
		Logger:        util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	c.emit(testDatabase, testHash, `UPDATE r
		SET r.status = @p2
		FROM rentals r
		INNER JOIN (
			SELECT TOP (@p1) id
			FROM rentals
			WHERE status = @p3
		) target ON r.id = target.id`)

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 20*time.Millisecond)

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `\"table\":\"rentals\",\"validated\":true`)
	require.Contains(t, entries[1].Line, `\"table\":\"r\",\"validated\":false`)
}

func TestSQLServerQueryTextSanitizationPreservesStructure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "aliases and literal lists",
			input: `SELECT [Id] AS [OrderId] FROM [dbo].[Orders] AS orders WHERE [Id] IN (1, 2, 3)`,
			want:  `SELECT [Id] AS [OrderId] FROM [dbo].[Orders] AS orders WHERE [Id] IN (?, ?, ?)`,
		},
		{
			name:  "numeric bind declaration and compact operators",
			input: `(@1 int)SELECT * FROM values_table WHERE value!=42 AND flags&1=1`,
			want:  `SELECT * FROM values_table WHERE value!=? AND flags&?=?`,
		},
		{
			name:  "multiple parameter Query Store prefix",
			input: "(@p4 nvarchar(4000),@p1 bit,@p2 float,@p3 datetimeoffset(7))UPDATE k6_testing.k6_test_configs\n\tSET enabled = @p1, check_in_count = check_in_count + 1\n\tWHERE test_name = @p4",
			want:  "UPDATE k6_testing.k6_test_configs\n\tSET enabled = @p1, check_in_count = check_in_count + ?\n\tWHERE test_name = @p4",
		},
		{
			name:  "named bind and Unicode string",
			input: `SELECT [Id] FROM [sales].[Orders] WHERE [Id] = @orderId AND [Status] = N'ACTIVE'`,
			want:  `SELECT [Id] FROM [sales].[Orders] WHERE [Id] = @orderId AND [Status] = N?`,
		},
		{
			name:  "comments are removed without treating markers in strings as comments",
			input: "SELECT '--literal', value/* separator */FROM values_table -- trailing comment\nWHERE id = 7",
			want:  "SELECT ?, value FROM values_table  \nWHERE id = ?",
		},
	}

	obfuscator := sqllexer.NewObfuscator()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			commentFree, err := stripSQLServerComments(tt.input)
			require.NoError(t, err)
			statementText := stripSQLServerParameterDeclarations(commentFree)
			require.Equal(t, tt.want, obfuscator.Obfuscate(statementText, sqllexer.WithDBMS(sqllexer.DBMSSQLServer)))
		})
	}
}

func TestStripSQLServerParameterDeclarations(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "single parameter",
			input: `(@p1 bigint)SELECT stock FROM books WHERE id = @p1`,
			want:  `SELECT stock FROM books WHERE id = @p1`,
		},
		{
			name:  "multiple parameters with nested type modifiers",
			input: `(@p4 nvarchar(4000),@p1 bit,@p2 decimal(18,2),@p3 datetimeoffset(7))UPDATE configs SET enabled = @p1 WHERE name = @p4`,
			want:  `UPDATE configs SET enabled = @p1 WHERE name = @p4`,
		},
		{
			name:  "user-defined type modifiers and whitespace",
			input: " \n(@items [dbo].[ItemList] READONLY, @count int OUTPUT)\nEXEC process_items @items, @count OUTPUT",
			want:  "\nEXEC process_items @items, @count OUTPUT",
		},
		{
			name:  "ordinary statement",
			input: `SELECT * FROM books`,
			want:  `SELECT * FROM books`,
		},
		{
			name:  "parenthesized subquery",
			input: `(SELECT id FROM books) UNION ALL SELECT id FROM archives`,
			want:  `(SELECT id FROM books) UNION ALL SELECT id FROM archives`,
		},
		{
			name:  "parenthesized expression",
			input: `(@value + 1) SELECT * FROM books`,
			want:  `(@value + 1) SELECT * FROM books`,
		},
		{
			name:  "parameter without type",
			input: `(@p1)SELECT * FROM books`,
			want:  `(@p1)SELECT * FROM books`,
		},
		{
			name:  "unterminated declaration",
			input: `(@p1 decimal(18,2) SELECT * FROM books`,
			want:  `(@p1 decimal(18,2) SELECT * FROM books`,
		},
		{
			name:  "declaration without statement",
			input: `(@p1 bigint)`,
			want:  `(@p1 bigint)`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, stripSQLServerParameterDeclarations(tt.input))
		})
	}
}

func TestStripSQLServerCommentsRejectsInvalidSQL(t *testing.T) {
	t.Parallel()

	_, err := stripSQLServerComments("SELECT 1 /* unterminated")
	require.Error(t, err)
}

func TestQueryDetails_DedupesRepeatedHashWithinCycle(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	// The same query_hash maps to two query_text_id rows; only the first is emitted.
	expectQueryText(
		t, mock, []string{testHash},
		[]driver.Value{queryHashBytes, "SELECT * FROM foo WHERE id = 1"},
		[]driver.Value{queryHashBytes, "SELECT * FROM foo WHERE id = 2"},
	)

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 20*time.Millisecond)
	require.Len(t, lokiClient.Received(), 2)
}

func TestQueryDetails_ThrottlesWithinEmitInterval(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryMetricsKey{database: testDatabase, queryHash: testHash}

	poll := func() {
		t.Helper()
		expectQueryText(t, mock, []string{testHash},
			[]driver.Value{queryHashBytes, "SELECT * FROM foo WHERE id = 1"})
		require.NoError(t, c.collect(context.Background()))
	}

	// First cycle emits the association + parsed table (2 entries).
	poll()
	require.Equal(t, base, c.lastEmissionByQuery[key].LastEmittedAt)

	// Second cycle within EmitInterval: the query still runs but nothing new is emitted.
	c.now = func() time.Time { return base.Add(database_observability.EmitInterval / 2) }
	poll()
	require.Equal(t, base, c.lastEmissionByQuery[key].LastEmittedAt)

	// Once EmitInterval has elapsed, the query is emitted again (2 more entries).
	afterInterval := base.Add(database_observability.EmitInterval + time.Minute)
	c.now = func() time.Time { return afterInterval }
	poll()
	require.Equal(t, afterInterval, c.lastEmissionByQuery[key].LastEmittedAt)

	require.NoError(t, mock.ExpectationsWereMet())
	lokiClient.Stop()
	require.Len(t, lokiClient.Received(), 4)
}

func TestQueryDetails_RetriesWhenSchemaRegistryIsNotReady(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	tableRegistry := NewTableRegistry()
	c, err := NewQueryDetails(QueryDetailsArguments{
		DB:              db,
		CollectInterval: time.Minute,
		EntryHandler:    lokiClient,
		Tracker:         trackerFor(testHash),
		TableRegistry:   tableRegistry,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryMetricsKey{database: testDatabase, queryHash: testHash}
	poll := func() {
		t.Helper()
		expectQueryText(t, mock, []string{testHash},
			[]driver.Value{queryHashBytes, "SELECT * FROM foo WHERE id = 1"})
		require.NoError(t, c.collect(context.Background()))
	}

	// Poll 1: database is not yet in tableRegistry; emit immediately with validated="false"
	// and mark the query as pending validation.
	poll()
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, base, c.lastEmissionByQuery[key].LastEmittedAt)
	require.NotEmpty(t, c.lastEmissionByQuery[key].MissingSchemas)

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"foo\",\"validated\":false}]"`, entries[1].Line)

	// Poll 2: within EmitInterval and database still absent (e.g. excluded or failing);
	// throttled so it does not re-emit on every cycle.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll()
	require.Equal(t, base, c.lastEmissionByQuery[key].LastEmittedAt)
	require.NotEmpty(t, c.lastEmissionByQuery[key].MissingSchemas)

	// Poll 3: within EmitInterval, schema collection populates the database;
	// bypasses EmitInterval once to re-emit with validated="true".
	tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{
		{database: testDatabase, schema: "dbo", tableName: "foo"},
	})
	readyAt := base.Add(2 * time.Minute)
	c.now = func() time.Time { return readyAt }
	poll()
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 4
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, readyAt, c.lastEmissionByQuery[key].LastEmittedAt)
	require.Empty(t, c.lastEmissionByQuery[key].MissingSchemas)

	entries = lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[2].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[3].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"foo\",\"validated\":true}]"`, entries[3].Line)

	// Poll 4: within EmitInterval and already validated; throttled normally.
	c.now = func() time.Time { return base.Add(3 * time.Minute) }
	poll()
	require.Equal(t, readyAt, c.lastEmissionByQuery[key].LastEmittedAt)

	require.NoError(t, mock.ExpectationsWereMet())
	lokiClient.Stop()
	require.Len(t, lokiClient.Received(), 4)
}

func TestQueryDetails_Throttling(t *testing.T) {
	t.Run("distinct query_hashes are throttled independently", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		otherHash := "8899aabbccddeeff"
		otherHashBytes := []byte{0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
		trackedHashes := map[string][]string{testDatabase: {testHash}}
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    lokiClient,
			Tracker:         fakeTracker{hashes: trackedHashes},
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startTime := time.Now()
		firstKey := queryMetricsKey{database: testDatabase, queryHash: testHash}
		secondKey := queryMetricsKey{database: testDatabase, queryHash: otherHash}
		poll := func(elapsed time.Duration, hashes []string, rows ...[]driver.Value) {
			t.Helper()
			trackedHashes[testDatabase] = hashes
			c.now = func() time.Time { return startTime.Add(elapsed) }
			expectQueryText(t, mock, hashes, rows...)
			require.NoError(t, c.collect(context.Background()))
		}

		poll(0, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM [dbo].[first_table]"})
		poll(time.Minute, []string{testHash, otherHash},
			[]driver.Value{queryHashBytes, "SELECT * FROM [dbo].[first_table]"},
			[]driver.Value{otherHashBytes, "SELECT * FROM [dbo].[second_table]"},
		) // assertion below shows the first query is throttled

		require.Equal(t, startTime, c.lastEmissionByQuery[firstKey].LastEmittedAt)
		require.Equal(t, startTime.Add(time.Minute), c.lastEmissionByQuery[secondKey].LastEmittedAt)
		lokiClient.Stop()
		entries := lokiClient.Received()
		require.Len(t, entries, 4)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
		require.Contains(t, entries[0].Line, `query_hash="`+testHash+`"`)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[2].Labels)
		require.Contains(t, entries[2].Line, `query_hash="`+otherHash+`"`)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[3].Labels)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query is throttled for EmitInterval time period", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()

		tableRegistry := NewTableRegistry()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    logs,
			Tracker:         trackerFor(testHash),
			TableRegistry:   tableRegistry,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startTime := time.Now()
		key := queryMetricsKey{database: testDatabase, queryHash: testHash}
		poll := func(elapsed time.Duration, includeQuery bool) {
			t.Helper()
			c.now = func() time.Time { return startTime.Add(elapsed) }
			if includeQuery {
				expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM [dbo].[some_table]"})
			} else {
				expectQueryText(t, mock, []string{testHash})
			}
			require.NoError(t, c.collect(context.Background()))
		}

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		poll(0, true)
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 2: successful scan, query no longer present
		poll(database_observability.EmitInterval/3, false)
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 3: query is back before EmitInterval expires: stays throttled
		poll(2*database_observability.EmitInterval/3, true)
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 4: query is present, EmitInterval has expired, query is emitted again
		poll(database_observability.EmitInterval+time.Second, true)
		require.Equal(t, startTime.Add(database_observability.EmitInterval+time.Second), c.lastEmissionByQuery[key].LastEmittedAt)

		// One query emission created two entries; assertion of 4 confirms emission after Poll 1 and Poll 4
		require.NoError(t, mock.ExpectationsWereMet())
		logs.Stop()
		require.Len(t, logs.Received(), 4)
	})

	t.Run("pruneThrottle removes queries absent after EmitInterval throttle state", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    lokiClient,
			Tracker:         trackerFor(testHash),
			TableRegistry:   NewTableRegistry(),
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startTime := time.Now()
		key := queryMetricsKey{database: testDatabase, queryHash: testHash}
		poll := func(elapsed time.Duration, includeQuery bool) {
			t.Helper()
			c.now = func() time.Time { return startTime.Add(elapsed) }
			if includeQuery {
				expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM [dbo].[some_table]"})
			} else {
				expectQueryText(t, mock, []string{testHash})
			}
			require.NoError(t, c.collect(context.Background()))
		}

		// Poll 1: query is present but no database metadata is available, so both throttle maps contain it.
		poll(0, true)
		require.Contains(t, c.lastEmissionByQuery, key)
		require.NotEmpty(t, c.lastEmissionByQuery[key].MissingSchemas)

		// Poll 2: query absent, EmitInterval expired: both entries are pruned.
		poll(database_observability.EmitInterval+time.Second, false)
		require.NotContains(t, c.lastEmissionByQuery, key)
		require.Empty(t, c.lastEmissionByQuery[key].MissingSchemas)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("query with mixed validated/unvalidated schemas emits when unvalidated schema becomes available", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		tableRegistry := NewTableRegistry()
		customers := &tableInfo{database: testDatabase, schema: "dbo", tableName: "customers"}
		orders := &tableInfo{database: testDatabase, schema: "reporting", tableName: "orders"}
		tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{customers})
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    lokiClient,
			Tracker:         trackerFor(testHash),
			TableRegistry:   tableRegistry,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		startTime := time.Now()
		c.now = func() time.Time { return startTime }
		key := queryMetricsKey{database: testDatabase, queryHash: testHash}
		queryText := "SELECT * FROM [dbo].[customers] c JOIN [reporting].[orders] o ON c.id = o.customer_id JOIN [sys].[objects] s ON s.id = c.id"
		poll := func() {
			t.Helper()
			expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, queryText})
			require.NoError(t, c.collect(context.Background()))
		}

		// Poll 1: schema dbo is validated, while schemas reporting and sys are missing
		poll()
		require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
		require.Equal(t, map[string]struct{}{"reporting": {}, "sys": {}}, c.lastEmissionByQuery[key].MissingSchemas)
		require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"dbo.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":false},{\"table\":\"sys.objects\",\"validated\":false}]"`, lokiClient.Received()[1].Line)

		// Poll 2: throttled while both schemas are still missing
		c.now = func() time.Time { return startTime.Add(time.Minute) }
		poll()
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)
		require.Equal(t, map[string]struct{}{"reporting": {}, "sys": {}}, c.lastEmissionByQuery[key].MissingSchemas)
		require.Len(t, lokiClient.Received(), 2)

		// Poll 3: reporting metadata arrives while sys never does. The query re-emits because one of its missing schemas appeared
		tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{customers, orders})
		readyAt := startTime.Add(2 * time.Minute)
		c.now = func() time.Time { return readyAt }
		poll()
		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 4
		}, 5*time.Second, 20*time.Millisecond)
		require.Equal(t, readyAt, c.lastEmissionByQuery[key].LastEmittedAt)
		require.Equal(t, map[string]struct{}{"sys": {}}, c.lastEmissionByQuery[key].MissingSchemas)
		require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"dbo.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":true},{\"table\":\"sys.objects\",\"validated\":false}]"`, lokiClient.Received()[3].Line)

		// Poll 4: nothing changed since the retry, so the throttle holds.
		c.now = func() time.Time { return readyAt.Add(time.Minute) }
		poll()
		require.Equal(t, readyAt, c.lastEmissionByQuery[key].LastEmittedAt)
		require.Len(t, lokiClient.Received(), 4)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("scan query error preserves throttling", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    lokiClient,
			Tracker:         trackerFor(testHash),
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		key := queryMetricsKey{database: testDatabase, queryHash: testHash}
		startTime := time.Now()
		c.now = func() time.Time { return startTime }
		query, args, err := buildQueryTextStatement([]string{testHash}, false)
		require.NoError(t, err)

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM some_table"})
		require.NoError(t, c.collect(context.Background()))
		require.Contains(t, c.lastEmissionByQuery, key)
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 2: scan fails; nothing is emitted and previous emission time is unchanged
		c.now = func() time.Time { return startTime.Add(time.Minute) }
		mockSelectQueryStoreState(mock, "READ_WRITE")
		mock.ExpectQuery(query).WithArgs(namedArgs(args)...).WillReturnError(fmt.Errorf("query failed"))
		require.Error(t, c.collect(context.Background()))
		require.Equal(t, startTime, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 3: successful scan finds the same query within EmitInterval, so it stays throttled
		expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM some_table"})
		require.NoError(t, c.collect(context.Background()))

		// One query emission created two entries; assertion of 2 confirms no re-emission occurred during poll 2 and poll 3
		lokiClient.Stop()
		require.Len(t, lokiClient.Received(), 2)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("iteration error preserves throttling", func(t *testing.T) {
		defer goleak.VerifyNone(t)

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		logs := loki.NewCollectingHandler()
		defer logs.Stop()
		c, err := NewQueryDetails(QueryDetailsArguments{
			DB:              db,
			CollectInterval: time.Minute,
			EntryHandler:    logs,
			Tracker:         trackerFor(testHash),
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		key := queryMetricsKey{database: testDatabase, queryHash: testHash}
		initialEmissionAt := time.Now()
		c.now = func() time.Time { return initialEmissionAt }
		query, args, err := buildQueryTextStatement([]string{testHash}, false)
		require.NoError(t, err)

		// Poll 1: successful scan finds query, emits it, and records it for throttling
		expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM some_table"})
		require.NoError(t, c.collect(context.Background()))
		require.Contains(t, c.lastEmissionByQuery, key)
		require.Equal(t, initialEmissionAt, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 2: row iteration fails; nothing is emitted and previous emission time is unchanged
		c.now = func() time.Time { return initialEmissionAt.Add(time.Minute) }
		mockSelectQueryStoreState(mock, "READ_WRITE")
		mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().WillReturnRows(
			mockQueryTextRows([]driver.Value{queryHashBytes, "SELECT * FROM some_table"}).RowError(0, fmt.Errorf("iteration failed")),
		)
		require.Error(t, c.collect(context.Background()))
		require.Equal(t, initialEmissionAt, c.lastEmissionByQuery[key].LastEmittedAt)

		// Poll 3: successful scan finds the same query within EmitInterval, so it stays throttled
		expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, "SELECT * FROM some_table"})
		require.NoError(t, c.collect(context.Background()))
		logs.Stop()
		// One query emission created two entries; assertion of 2 confirms no re-emission occurred during poll 2 and poll 3
		require.Len(t, logs.Received(), 2)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestBuildQueryTextStatement(t *testing.T) {
	t.Parallel()

	t.Run("hashes fill the IN clause with binary params", func(t *testing.T) {
		query, args, err := buildQueryTextStatement([]string{testHash, "aabbccddeeff0011"}, false)
		require.NoError(t, err)
		require.Equal(t, fmt.Sprintf(selectQueryTextTemplate, "@h0, @h1"), query)
		require.Len(t, args, 4)
	})

	t.Run("invalid hex hash errors", func(t *testing.T) {
		_, _, err := buildQueryTextStatement([]string{"not_hex_string"}, false)
		require.Error(t, err)
	})
}
