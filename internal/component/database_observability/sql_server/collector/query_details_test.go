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
	require.Equal(t, base, c.lastEmittedAt[key])

	// Second cycle within EmitInterval: the query still runs but nothing new is emitted.
	c.now = func() time.Time { return base.Add(database_observability.EmitInterval / 2) }
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])

	// Once EmitInterval has elapsed, the query is emitted again (2 more entries).
	afterInterval := base.Add(database_observability.EmitInterval + time.Minute)
	c.now = func() time.Time { return afterInterval }
	poll()
	require.Equal(t, afterInterval, c.lastEmittedAt[key])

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
	require.Equal(t, base, c.lastEmittedAt[key])
	require.Contains(t, c.unvalidated, key)

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[0].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[1].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"foo\",\"validated\":false}]"`, entries[1].Line)

	// Poll 2: within EmitInterval and database still absent (e.g. excluded or failing);
	// throttled so it does not re-emit on every cycle.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])
	require.Contains(t, c.unvalidated, key)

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
	require.Equal(t, readyAt, c.lastEmittedAt[key])
	require.NotContains(t, c.unvalidated, key)

	entries = lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_ASSOCIATION}, entries[2].Labels)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_QUERY_PARSED_TABLE_NAMES_V2}, entries[3].Labels)
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"foo\",\"validated\":true}]"`, entries[3].Line)

	// Poll 4: within EmitInterval and already validated; throttled normally.
	c.now = func() time.Time { return base.Add(3 * time.Minute) }
	poll()
	require.Equal(t, readyAt, c.lastEmittedAt[key])

	require.NoError(t, mock.ExpectationsWereMet())
	lokiClient.Stop()
	require.Len(t, lokiClient.Received(), 4)
}

func TestQueryDetails_with_mixed_validated_unvalidated_schemas_emits_when_unvalidated_schema_becomes_available(t *testing.T) {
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

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryMetricsKey{database: testDatabase, queryHash: testHash}
	queryText := "SELECT * FROM [dbo].[customers] c JOIN [reporting].[orders] o ON c.id = o.customer_id JOIN [sys].[objects] s ON s.id = c.id"
	poll := func() {
		t.Helper()
		expectQueryText(t, mock, []string{testHash}, []driver.Value{queryHashBytes, queryText})
		require.NoError(t, c.collect(context.Background()))
	}

	// Poll 1: schema dbo is validated, while schemas reporting and sys are missing.
	poll()
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, map[string]struct{}{"reporting": {}, "sys": {}}, c.unvalidated[key])
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"dbo.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":false},{\"table\":\"sys.objects\",\"validated\":false}]"`, lokiClient.Received()[1].Line)

	// Poll 2: throttled while reporting is still missing.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll()
	require.Equal(t, base, c.lastEmittedAt[key])
	require.Contains(t, c.unvalidated[key], "reporting")
	require.Len(t, lokiClient.Received(), 2)

	// Poll 3: reporting metadata arrives while sys never does. Any missing schema appearing
	// triggers one retry, after which only sys is still tracked.
	tableRegistry.SetTablesForDatabase(testDatabase, []*tableInfo{customers, orders})
	readyAt := base.Add(2 * time.Minute)
	c.now = func() time.Time { return readyAt }
	poll()
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 4
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, readyAt, c.lastEmittedAt[key])
	require.Equal(t, map[string]struct{}{"sys": {}}, c.unvalidated[key])
	require.Equal(t, `level="info" database="books_store" query_hash="0011223344556677" tables="[{\"table\":\"dbo.customers\",\"validated\":true},{\"table\":\"reporting.orders\",\"validated\":true},{\"table\":\"sys.objects\",\"validated\":false}]"`, lokiClient.Received()[3].Line)

	// Poll 4: nothing changed since the retry, so the throttle holds.
	c.now = func() time.Time { return readyAt.Add(time.Minute) }
	poll()
	require.Equal(t, readyAt, c.lastEmittedAt[key])
	require.Len(t, lokiClient.Received(), 4)
	require.NoError(t, mock.ExpectationsWereMet())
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
