package collector

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	mssql "github.com/microsoft/go-mssqldb"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/syncbuffer"
)

func TestTableRegistryIsValid(t *testing.T) {
	registry := NewTableRegistry()
	registry.SetTablesForDatabase("books_store", []*tableInfo{
		{database: "books_store", schema: "dbo", tableName: "rentals"},
		{database: "books_store", schema: "dbo", tableName: "Order.Details"},
		{database: "books_store", schema: "dbo", tableName: "a]b"},
		{database: "books_store", schema: "sales", tableName: "Orders"},
		{database: "books_store", schema: "sales", tableName: "Order.Details"},
		{database: "books_store", schema: "archive", tableName: "Orders"},
	})
	require.True(t, registry.HasSchema("books_store", "dbo"))
	require.False(t, registry.HasSchema("missing", "dbo"))

	tests := []struct {
		name       string
		database   string
		parsedName string
		wantName   string
		wantValid  bool
	}{
		{
			name:       "unqualified table",
			database:   "books_store",
			parsedName: "rentals",
			wantName:   "rentals",
			wantValid:  true,
		},
		{
			name:       "schema qualified table",
			database:   "books_store",
			parsedName: "sales.Orders",
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "case insensitive fallback returns canonical name",
			database:   "books_store",
			parsedName: "SALES.orders",
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "same canonical unqualified name across schemas is valid",
			database:   "books_store",
			parsedName: "orders",
			wantName:   "Orders",
			wantValid:  true,
		},
		{
			name:       "bracket quoted unqualified table",
			database:   "books_store",
			parsedName: "[rentals]",
			wantName:   "rentals",
			wantValid:  true,
		},
		{
			name:       "double quoted unqualified table",
			database:   "books_store",
			parsedName: `"rentals"`,
			wantName:   "rentals",
			wantValid:  true,
		},
		{
			name:       "bracket quoted schema and table",
			database:   "books_store",
			parsedName: "[sales].[Orders]",
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "mixed quoting on schema and table",
			database:   "books_store",
			parsedName: "[sales].Orders",
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "unquoted schema with bracket quoted table",
			database:   "books_store",
			parsedName: "sales.[Orders]",
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "double quoted schema and table",
			database:   "books_store",
			parsedName: `"sales"."Orders"`,
			wantName:   "sales.Orders",
			wantValid:  true,
		},
		{
			name:       "bracket quoted unqualified table containing dot",
			database:   "books_store",
			parsedName: "[Order.Details]",
			wantName:   "Order.Details",
			wantValid:  true,
		},
		{
			name:       "bracket quoted schema qualified table containing dot",
			database:   "books_store",
			parsedName: "[sales].[Order.Details]",
			wantName:   "sales.Order.Details",
			wantValid:  true,
		},
		{
			name:       "escaped closing bracket in table name",
			database:   "books_store",
			parsedName: "[a]]b]",
			wantName:   "a]b",
			wantValid:  true,
		},
		{
			name:       "unterminated bracket quote is not valid",
			database:   "books_store",
			parsedName: "[rentals",
			wantName:   "[rentals",
			wantValid:  false,
		},
		{
			name:       "empty bracket quote is not valid",
			database:   "books_store",
			parsedName: "[]",
			wantName:   "[]",
			wantValid:  false,
		},
		{
			name:       "table alias is not valid",
			database:   "books_store",
			parsedName: "r",
			wantName:   "r",
			wantValid:  false,
		},
		{
			name:       "unknown database",
			database:   "missing",
			parsedName: "rentals",
			wantName:   "rentals",
			wantValid:  false,
		},
		{
			name:       "three part name is not guessed",
			database:   "books_store",
			parsedName: "books_store.dbo.rentals",
			wantName:   "books_store.dbo.rentals",
			wantValid:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotValid := registry.IsValid(tt.database, tt.parsedName)
			require.Equal(t, tt.wantName, gotName)
			require.Equal(t, tt.wantValid, gotValid)
		})
	}

	t.Run("prefers exact match across schemas over differently cased table in another schema", func(t *testing.T) {
		mixedCaseRegistry := NewTableRegistry()
		mixedCaseRegistry.SetTablesForDatabase("books_store", []*tableInfo{
			{database: "books_store", schema: "dbo", tableName: "Orders"},
			{database: "books_store", schema: "archive", tableName: "orders"},
		})

		gotName, gotValid := mixedCaseRegistry.IsValid("books_store", "Orders")
		require.True(t, gotValid)
		require.Equal(t, "Orders", gotName)

		gotName, gotValid = mixedCaseRegistry.IsValid("books_store", "orders")
		require.True(t, gotValid)
		require.Equal(t, "orders", gotName)

		gotName, gotValid = mixedCaseRegistry.IsValid("books_store", "ORDERS")
		require.False(t, gotValid)
		require.Equal(t, "ORDERS", gotName)
	})

	t.Run("rejects case insensitive collision within a schema even when another schema has a single match", func(t *testing.T) {
		collisionRegistry := NewTableRegistry()
		collisionRegistry.SetTablesForDatabase("books_store", []*tableInfo{
			{database: "books_store", schema: "dbo", tableName: "Orders"},
			{database: "books_store", schema: "dbo", tableName: "orders"},
			{database: "books_store", schema: "archive", tableName: "Orders"},
		})

		gotName, gotValid := collisionRegistry.IsValid("books_store", "ORDERS")
		require.False(t, gotValid)
		require.Equal(t, "ORDERS", gotName)
	})

	registry.SetTablesForDatabase("books_store", []*tableInfo{
		{database: "books_store", schema: "dbo", tableName: "books"},
	})
	_, oldTableValid := registry.IsValid("books_store", "rentals")
	require.False(t, oldTableValid)
	resolved, newTableValid := registry.IsValid("books_store", "books")
	require.True(t, newTableValid)
	require.Equal(t, "books", resolved)

	registry.SetTablesForDatabase("empty_database", nil)
	require.True(t, registry.HasSchema("empty_database", ""))
	resolved, valid := registry.IsValid("empty_database", "books")
	require.False(t, valid)
	require.Equal(t, "books", resolved)
}

func TestTableRegistryHasSchema(t *testing.T) {
	registry := NewTableRegistry()
	registry.SetTablesForDatabase("books_store", []*tableInfo{
		{database: "books_store", schema: "dbo", tableName: "rentals"},
		{database: "books_store", schema: "sales", tableName: "orders"},
	})
	registry.SetTablesForDatabase("empty_database", nil)

	t.Run("returns true for a collected schema", func(t *testing.T) {
		require.True(t, registry.HasSchema("books_store", "dbo"))
	})

	t.Run("matches schema names case insensitively", func(t *testing.T) {
		require.True(t, registry.HasSchema("books_store", "SALES"))
	})

	t.Run("returns false for an unknown schema", func(t *testing.T) {
		require.False(t, registry.HasSchema("books_store", "archive"))
	})

	t.Run("returns false for an unknown database", func(t *testing.T) {
		require.False(t, registry.HasSchema("missing", "dbo"))
	})

	t.Run("returns true for empty schema for a known database", func(t *testing.T) {
		require.True(t, registry.HasSchema("books_store", ""))
	})
}

func TestSchemaDetails(t *testing.T) {
	defer goleak.VerifyNone(t)

	t.Run("detect table schema", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"TABLE_CATALOG",
					"TABLE_SCHEMA",
					"TABLE_NAME",
					"TABLE_TYPE",
				}).AddRow(
					"some_db",
					"dbo",
					"some_table",
					"BASE TABLE",
				),
			)

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
					"column_name",
					"column_type",
					"is_nullable",
					"is_identity",
					"default_value",
					"is_primary_key",
				}).AddRow(
					"some_table", "id", "int", false, true, nil, true,
				).AddRow(
					"some_table", "category", "int", false, false, nil, false,
				),
			)

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
					"index_name",
					"seq_in_index",
					"column_name",
					"index_type",
					"is_unique",
					"is_nullable",
				}).AddRow(
					"some_table", "PK_some_table", 1, "id", "CLUSTERED", true, false,
				),
			)

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}).AddRow(
					"some_table", "fk_name", "category", "categories", "id",
				),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())
		resolved, valid := collector.GetTableRegistry().IsValid("some_db", "dbo.some_table")
		require.True(t, valid)
		require.Equal(t, "dbo.some_table", resolved)

		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"int","not_null":true,"auto_increment":true,"primary_key":true},{"name":"category","type":"int","not_null":true}],"indexes":[{"name":"PK_some_table","type":"CLUSTERED","columns":["id"],"unique":true,"nullable":false}],"foreign_keys":[{"name":"fk_name","column_name":"category","referenced_table_name":"categories","referenced_column_name":"id"}]}`))

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="dbo" table="some_table"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, fmt.Sprintf(`level="info" database="some_db" schema="dbo" table="some_table" table_spec="%s"`, expectedTableSpec), entries[1].Line)
	})

	t.Run("detect view schema", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"TABLE_CATALOG",
					"TABLE_SCHEMA",
					"TABLE_NAME",
					"TABLE_TYPE",
				}).AddRow(
					"some_db",
					"dbo",
					"some_view",
					"VIEW",
				),
			)

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_view"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
					"column_name",
					"column_type",
					"is_nullable",
					"is_identity",
					"default_value",
					"is_primary_key",
				}).AddRow(
					"some_view", "id", "int", true, false, nil, false,
				),
			)

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_view"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}))

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_view"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"int"}]}`))

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="dbo" table="some_view"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, fmt.Sprintf(`level="info" database="some_db" schema="dbo" table="some_view" table_spec="%s"`, expectedTableSpec), entries[1].Line)
	})

	t.Run("detect table with multi-column index", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
				}).AddRow("some_db", "dbo", "some_table", "BASE TABLE"),
			)

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name", "column_name", "column_type", "is_nullable",
					"is_identity", "default_value", "is_primary_key",
				}).
					AddRow("some_table", "id", "int", false, false, nil, true).
					AddRow("some_table", "name", "varchar", true, false, nil, false),
			)

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name", "index_name", "seq_in_index", "column_name",
					"index_type", "is_unique", "is_nullable",
				}).
					AddRow("some_table", "PK_some_table", 1, "id", "CLUSTERED", true, false).
					AddRow("some_table", "idx_name", 1, "id", "NONCLUSTERED", false, false).
					AddRow("some_table", "idx_name", 2, "name", "NONCLUSTERED", false, true),
			)

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"int","not_null":true,"primary_key":true},{"name":"name","type":"varchar"}],"indexes":[{"name":"PK_some_table","type":"CLUSTERED","columns":["id"],"unique":true,"nullable":false},{"name":"idx_name","type":"NONCLUSTERED","columns":["id","name"],"unique":false,"nullable":true}]}`))

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, fmt.Sprintf(`level="info" database="some_db" schema="dbo" table="some_table" table_spec="%s"`, expectedTableSpec), entries[1].Line)
	})

	t.Run("detect tables across multiple schemas in one bulk query", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
				}).
					AddRow("some_db", "schema_a", "table_a", "BASE TABLE").
					AddRow("some_db", "schema_b", "table_b", "BASE TABLE"),
			)

		// Per-schema follow-ups for both schemas.
		for _, tc := range []struct{ schema, table string }{
			{"schema_a", "table_a"},
			{"schema_b", "table_b"},
		} {
			mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{tc.table}))).WithArgs(tc.schema).RowsWillBeClosed().
				WillReturnRows(
					sqlmock.NewRows([]string{
						"table_name", "column_name", "column_type", "is_nullable",
						"is_identity", "default_value", "is_primary_key",
					}).AddRow(tc.table, "id", "int", false, false, nil, true),
				)

			mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{tc.table}))).WithArgs(tc.schema).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"table_name", "index_name", "seq_in_index", "column_name",
					"index_type", "is_unique", "is_nullable",
				}))

			mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{tc.table}))).WithArgs(tc.schema).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"table_name", "constraint_name", "column_name",
					"referenced_table_name", "referenced_column_name",
				}))
		}

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 4
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="schema_a" table="table_a"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[1].Labels)
		require.Equal(t, `level="info" database="some_db" schema="schema_b" table="table_b"`, entries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[2].Labels)
		require.Contains(t, entries[2].Line, `schema="schema_a" table="table_a"`)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[3].Labels)
		require.Contains(t, entries[3].Line, `schema="schema_b" table="table_b"`)
	})

	t.Run("second scrape within emit_interval emits OP_TABLE_DETECTION but not OP_CREATE_STATEMENT", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:           db,
			EntryHandler: lokiClient,
			Logger:       util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: tables list + metadata queries.
		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).AddRow("some_db", "dbo", "some_table", "BASE TABLE"))

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "column_name", "column_type", "is_nullable",
				"is_identity", "default_value", "is_primary_key",
			}).AddRow("some_table", "id", "int", false, true, nil, true))

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}).AddRow("some_table", "PK_some_table", 1, "id", "CLUSTERED", true, false))

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		// Second scrape: only the tables list. The scrape is throttled (still
		// within EmitInterval) so it must not trigger any metadata queries.
		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).AddRow("some_db", "dbo", "some_table", "BASE TABLE"))

		require.NoError(t, collector.extractSchema(t.Context()))
		fakeNow = fakeNow.Add(time.Minute) // well within EmitInterval
		require.NoError(t, collector.extractSchema(t.Context()))

		// First scrape emits OP_TABLE_DETECTION + OP_CREATE_STATEMENT; second
		// scrape emits only OP_TABLE_DETECTION (still emitted on every scrape).
		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 3
		}, 5*time.Second, 10*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[2].Labels)
	})

	t.Run("second scrape after emit_interval re-emits OP_CREATE_STATEMENT", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// Two scrapes' worth of expectations.
		for i := 0; i < 2; i++ {
			expectListDatabases(mock, "some_db")
			expectUseDatabase(mock, "some_db")

			mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
				}).AddRow("some_db", "dbo", "some_table", "BASE TABLE"))

			mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"table_name", "column_name", "column_type", "is_nullable",
					"is_identity", "default_value", "is_primary_key",
				}).AddRow("some_table", "id", "int", false, true, nil, true))

			mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"table_name", "index_name", "seq_in_index", "column_name",
					"index_type", "is_unique", "is_nullable",
				}).AddRow("some_table", "PK_some_table", 1, "id", "CLUSTERED", true, false))

			mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"table_name", "constraint_name", "column_name",
					"referenced_table_name", "referenced_column_name",
				}))
		}

		require.NoError(t, collector.extractSchema(t.Context()))
		fakeNow = fakeNow.Add(database_observability.EmitInterval + time.Minute) // past the throttle window
		require.NoError(t, collector.extractSchema(t.Context()))

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 4
		}, 5*time.Second, 10*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[2].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[3].Labels)
	})

	t.Run("table dropped between scrapes is removed from throttle map", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: two tables in the same schema.
		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).
				AddRow("some_db", "dbo", "table_a", "BASE TABLE").
				AddRow("some_db", "dbo", "table_b", "BASE TABLE"))

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"table_a", "table_b"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "column_name", "column_type", "is_nullable",
				"is_identity", "default_value", "is_primary_key",
			}).
				AddRow("table_a", "id", "int", false, true, nil, true).
				AddRow("table_b", "id", "int", false, true, nil, true))

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"table_a", "table_b"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}))

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"table_a", "table_b"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		require.NoError(t, collector.extractSchema(t.Context()))
		require.Contains(t, collector.lastEmittedAt, "some_db")
		require.Contains(t, collector.lastEmittedAt["some_db"], schemaTableKey("dbo", "table_a"))
		require.Contains(t, collector.lastEmittedAt["some_db"], schemaTableKey("dbo", "table_b"))

		// Second scrape: only table_a remains. table_b should be evicted from
		// the throttle map. Since table_a is still within EmitInterval, no
		// metadata queries are expected.
		fakeNow = fakeNow.Add(time.Minute)
		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")
		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).AddRow("some_db", "dbo", "table_a", "BASE TABLE"))

		require.NoError(t, collector.extractSchema(t.Context()))

		require.NoError(t, mock.ExpectationsWereMet())
		require.Contains(t, collector.lastEmittedAt, "some_db")
		require.Contains(t, collector.lastEmittedAt["some_db"], schemaTableKey("dbo", "table_a"))
		require.NotContains(t, collector.lastEmittedAt["some_db"], schemaTableKey("dbo", "table_b"))
	})

	t.Run("bulk metadata returns no rows for a table", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).AddRow("some_db", "dbo", "some_table", "BASE TABLE"))

		// All three per-schema queries return empty result sets, simulating a
		// table that was dropped between the tables query and the metadata
		// queries. The table is skipped: only OP_TABLE_DETECTION is emitted
		// and no OP_CREATE_STATEMENT follows.
		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "column_name", "column_type", "is_nullable",
				"is_identity", "default_value", "is_primary_key",
			}))
		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}))
		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		// No OP_CREATE_STATEMENT means no loki-side sync point; drive
		// extractSchema synchronously to avoid racing the collector loop.
		require.NoError(t, collector.extractSchema(t.Context()))
		require.NoError(t, mock.ExpectationsWereMet())

		lokiClient.Stop()

		entries := lokiClient.Received()
		require.Len(t, entries, 1)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="dbo" table="some_table"`, entries[0].Line)
	})

	t.Run("empty tables list clears throttle map", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		// Pre-populate the throttle map to simulate a table that was emitted
		// in a previous scrape but no longer exists in INFORMATION_SCHEMA.TABLES.
		collector.lastEmittedAt["some_db"] = map[string]time.Time{schemaTableKey("dbo", "stale_table"): time.Now()}

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}))

		require.NoError(t, collector.extractSchema(t.Context()))
		require.NoError(t, mock.ExpectationsWereMet())
		require.Empty(t, collector.lastEmittedAt)
	})

	t.Run("no tables detected", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		// No loki-side sync point here, so sync on the collector's log via a
		// thread-safe buffer and inspect the mock only after Stop().
		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          logger.Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().WillReturnRows(
			sqlmock.NewRows([]string{
				"TABLE_CATALOG",
				"TABLE_SCHEMA",
				"TABLE_NAME",
				"TABLE_TYPE",
			}),
		)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return strings.Contains(logBuffer.String(), `msg="no tables detected from INFORMATION_SCHEMA.TABLES"`)
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		lokiClient.Stop()
		require.Empty(t, lokiClient.Received())
	})

	t.Run("tables result set iteration error", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")

		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().WillReturnRows(
			sqlmock.NewRows([]string{
				"TABLE_CATALOG",
				"TABLE_SCHEMA",
				"TABLE_NAME",
				"TABLE_TYPE",
			}).AddRow(
				"some_db",
				"dbo",
				"some_table",
				"BASE TABLE",
			).AddRow(
				"some_db",
				"dbo",
				"another_table",
				"BASE TABLE",
			).RowError(1, fmt.Errorf("rs error")),
		)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 1
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="dbo" table="some_table"`, entries[0].Line)
	})

	t.Run("connection error recovery", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		// First scrape: discovery + USE + tables query fails. The collector
		// logs the failure and continues; the second scrape succeeds.
		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")
		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().WillReturnError(fmt.Errorf("connection error"))

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")
		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().WillReturnRows(
			sqlmock.NewRows([]string{
				"TABLE_CATALOG",
				"TABLE_SCHEMA",
				"TABLE_NAME",
				"TABLE_TYPE",
			}).AddRow(
				"some_db",
				"dbo",
				"some_table",
				"BASE TABLE",
			),
		)

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "column_name", "column_type", "is_nullable",
				"is_identity", "default_value", "is_primary_key",
			}).AddRow("some_table", "id", "int", false, true, nil, true))

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}).AddRow("some_table", "PK_some_table", 1, "id", "CLUSTERED", true, false))

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"some_table"}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 5*time.Second, 100*time.Millisecond)

		collector.Stop()
		lokiClient.Stop()

		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)

		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"int","not_null":true,"auto_increment":true,"primary_key":true}],"indexes":[{"name":"PK_some_table","type":"CLUSTERED","columns":["id"],"unique":true,"nullable":false}]}`))

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" database="some_db" schema="dbo" table="some_table"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, fmt.Sprintf(`level="info" database="some_db" schema="dbo" table="some_table" table_spec="%s"`, expectedTableSpec), entries[1].Line)
	})
}

func TestSchemaDetailsExcludeSchemas(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Millisecond,
		ExcludeSchemas:  []string{"excluded_schema"},
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	expectListDatabases(mock, "some_db")
	expectUseDatabase(mock, "some_db")

	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, buildExcludedSchemasClause([]string{"excluded_schema"}))).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{
		"TABLE_CATALOG",
		"TABLE_SCHEMA",
		"TABLE_NAME",
		"TABLE_TYPE",
	}))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchemaDetailsExcludeDatabases(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:               db,
		CollectInterval:  time.Millisecond,
		ExcludeDatabases: []string{"excluded_db"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	// The user-supplied exclude_db is merged with the hardcoded system DBs.
	// Discovery returns no databases; extractSchema returns cleanly and no
	// USE / tables queries follow.
	mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, buildExcludedDatabasesClause([]string{"excluded_db"}))).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{"name", "quoted_name"}))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchemaDetailsIncludeDatabasesAndSchemas(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:               db,
		CollectInterval:  time.Millisecond,
		IncludeDatabases: []string{"included_db"},
		IncludeSchemas:   []string{"included_schema"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, buildDatabaseFilterClause(nil, []string{"included_db"}, "name"))).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{"name", "quoted_name"}).AddRow("included_db", "[included_db]"))
	expectUseDatabase(mock, "included_db")
	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, buildSchemaFilterClause(nil, []string{"included_schema"}, "TABLE_SCHEMA"))).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{
		"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
	}))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
}

// TestSchemaDetailsMultiDatabase exercises the full multi-database iteration
// path: one discovery, N USE statements, and per-database bulk metadata.
func TestSchemaDetailsMultiDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	fakeNow := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)
	c.now = func() time.Time { return fakeNow }

	// Discovery returns two databases; loop USEs each in turn and runs the
	// tables + per-schema bulk queries. USE is interleaved with each
	// database's queries because the collector switches context and
	// immediately queries before moving to the next database.
	expectListDatabases(mock, "db_a", "db_b")

	for _, dbName := range []string{"db_a", "db_b"} {
		expectUseDatabase(mock, dbName)
		tableName := "t_" + dbName
		mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
			}).AddRow(dbName, "dbo", tableName, "BASE TABLE"))

		mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{tableName}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "column_name", "column_type", "is_nullable",
				"is_identity", "default_value", "is_primary_key",
			}).AddRow(tableName, "id", "int", false, true, nil, true))

		mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{tableName}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "index_name", "seq_in_index", "column_name",
				"index_type", "is_unique", "is_nullable",
			}))

		mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{tableName}))).WithArgs("dbo").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"table_name", "constraint_name", "column_name",
				"referenced_table_name", "referenced_column_name",
			}))
	}

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	// Each database contributes an OP_TABLE_DETECTION + OP_CREATE_STATEMENT.
	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 4
	}, 5*time.Second, 10*time.Millisecond)

	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
	require.Contains(t, entries[0].Line, `database="db_a"`)
	require.Contains(t, entries[0].Line, `table="t_db_a"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
	require.Contains(t, entries[1].Line, `database="db_a"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[2].Labels)
	require.Contains(t, entries[2].Line, `database="db_b"`)
	require.Contains(t, entries[2].Line, `table="t_db_b"`)
	require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[3].Labels)
	require.Contains(t, entries[3].Line, `database="db_b"`)

	// Throttle keys are qualified with the database, so same-named tables in
	// different databases would coexist.
	require.Contains(t, c.lastEmittedAt, "db_a")
	require.Contains(t, c.lastEmittedAt["db_a"], schemaTableKey("dbo", "t_db_a"))
	require.Contains(t, c.lastEmittedAt, "db_b")
	require.Contains(t, c.lastEmittedAt["db_b"], schemaTableKey("dbo", "t_db_b"))
}

// TestSchemaDetailsMultiDatabase_UseFailureContinues verifies that a USE
// failure for one database does not abort the whole cycle.
func TestSchemaDetailsMultiDatabase_UseFailureContinues(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, databasesExclusionClause)).
		WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"name", "quoted_name"}).
			AddRow("bad_db", "[bad_db]").
			AddRow("good_db", "[good_db]"))

	// First USE fails; the second one succeeds and the loop continues.
	mock.ExpectExec("USE " + QueryMarker + " [bad_db]").WillReturnError(fmt.Errorf("cannot open database"))
	mock.ExpectExec("USE " + QueryMarker + " [good_db]").WillReturnResult(sqlmock.NewResult(0, 0))

	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
		}).AddRow("good_db", "dbo", "ok_table", "BASE TABLE"))

	mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"ok_table"}))).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "column_name", "column_type", "is_nullable",
			"is_identity", "default_value", "is_primary_key",
		}).AddRow("ok_table", "id", "int", false, true, nil, true))

	mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, database_observability.BuildExclusionClause([]string{"ok_table"}))).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "index_name", "seq_in_index", "column_name",
			"index_type", "is_unique", "is_nullable",
		}))

	mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, database_observability.BuildExclusionClause([]string{"ok_table"}))).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "constraint_name", "column_name",
			"referenced_table_name", "referenced_column_name",
		}))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool {
		return len(lokiClient.Received()) == 2
	}, 5*time.Second, 10*time.Millisecond)

	entries := lokiClient.Received()
	require.Contains(t, entries[0].Line, `database="good_db"`)
	require.Contains(t, entries[1].Line, `database="good_db"`)
}

// TestSchemaDetailsUseFailurePreservesThrottle verifies that a USE failure
// for one database does not evict its throttle entries. Without this
// guarantee a flapping database would re-emit OP_CREATE_STATEMENT on every
// recovery, defeating EmitInterval.
func TestSchemaDetailsUseFailurePreservesThrottle(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	// Seed db_b with a recent throttle entry as if a previous cycle had
	// already emitted for it. The USE failure this cycle must not evict it.
	seededAt := time.Now()
	c.lastEmittedAt["db_b"] = map[string]time.Time{
		schemaTableKey("dbo", "existing_table"): seededAt,
	}
	c.tableRegistry.SetTablesForDatabase("db_b", []*tableInfo{
		{database: "db_b", schema: "dbo", tableName: "existing_table"},
	})

	expectListDatabases(mock, "db_a", "db_b")

	// db_a: USE succeeds; tables query returns no rows (nothing to do).
	expectUseDatabase(mock, "db_a")
	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
		}))

	// db_b: USE fails. No tables query should follow.
	mock.ExpectExec("USE " + QueryMarker + " [db_b]").WillReturnError(fmt.Errorf("cannot open database"))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Contains(t, c.lastEmittedAt, "db_b")
	require.Equal(t, seededAt, c.lastEmittedAt["db_b"][schemaTableKey("dbo", "existing_table")])
	resolved, valid := c.tableRegistry.IsValid("db_b", "existing_table")
	require.True(t, valid)
	require.Equal(t, "existing_table", resolved)
}

// TestSchemaDetailsMidScanBreakPreservesThrottle verifies that a scan error
// on a tables-result row (partial view) does not prune the database's
// throttle map.
func TestSchemaDetailsMidScanBreakPreservesThrottle(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	seededAt := time.Now()
	c.lastEmittedAt["some_db"] = map[string]time.Time{
		schemaTableKey("dbo", "existing_table"): seededAt,
	}
	c.tableRegistry.SetTablesForDatabase("some_db", []*tableInfo{
		{database: "some_db", schema: "dbo", tableName: "existing_table"},
	})

	expectListDatabases(mock, "some_db")
	expectUseDatabase(mock, "some_db")

	// A NULL TABLE_NAME triggers a scan error when scanning into a plain
	// string, which the collector treats as an incomplete scan and skips
	// pruning for this cycle.
	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
		}).AddRow("some_db", "dbo", nil, "BASE TABLE"))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Contains(t, c.lastEmittedAt, "some_db")
	require.Equal(t, seededAt, c.lastEmittedAt["some_db"][schemaTableKey("dbo", "existing_table")])
	resolved, valid := c.tableRegistry.IsValid("some_db", "existing_table")
	require.True(t, valid)
	require.Equal(t, "existing_table", resolved)
}

// TestSchemaDetailsUndiscoveredDatabaseEvicted verifies that a database no
// longer returned by discovery has its throttle entries dropped, so we do
// not leak state for dropped or newly-excluded databases.
func TestSchemaDetailsUndiscoveredDatabaseEvicted(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    lokiClient,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	c.lastEmittedAt["gone_db"] = map[string]time.Time{
		schemaTableKey("dbo", "old_table"): time.Now(),
	}
	c.tableRegistry.SetTablesForDatabase("gone_db", []*tableInfo{
		{database: "gone_db", schema: "dbo", tableName: "old_table"},
	})

	expectListDatabases(mock, "some_db")
	expectUseDatabase(mock, "some_db")
	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE",
		}))

	require.NoError(t, c.extractSchema(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.NotContains(t, c.lastEmittedAt, "gone_db")
	require.False(t, c.tableRegistry.HasSchema("gone_db", "dbo"))
	_, valid := c.tableRegistry.IsValid("gone_db", "old_table")
	require.False(t, valid)
	require.True(t, c.tableRegistry.HasSchema("some_db", ""))
}

func TestSchemaDetailsConnectionLoss(t *testing.T) {
	const firstDB, nextDB, droppedDB = "db_a", "db_b", "dropped_db"
	tablesQuery := fmt.Sprintf(selectTablesTemplate, exclusionClause)
	tableColumns := []string{"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE"}
	killedSession := mssql.Error{
		Number:  596,
		Class:   21,
		Message: "Cannot continue the execution because the session is in the kill state.",
	}

	type fixture struct {
		c         *SchemaDetails
		mock      sqlmock.Sqlmock
		connector *schemaDetailsTestConnector
		logs      *bytes.Buffer
		now       time.Time
	}
	setup := func(t *testing.T) fixture {
		dsn := t.Name()
		mockDB, mock, err := sqlmock.NewWithDSN(dsn, sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		t.Cleanup(func() { mockDB.Close() })
		// Keep the mock registered while database/sql discards an invalid
		// connection and opens a new one.
		connector := &schemaDetailsTestConnector{mockDriver: mockDB.Driver(), dsn: dsn}
		db := sql.OpenDB(connector)
		t.Cleanup(func() { db.Close() })

		entries := loki.NewCollectingHandler()
		t.Cleanup(entries.Stop)

		logs := &bytes.Buffer{}
		c, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			CollectInterval: time.Hour,
			EntryHandler:    entries,
			Logger:          slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError})),
		})
		require.NoError(t, err)
		now := time.Now()
		c.now = func() time.Time { return now }
		for _, dbName := range []string{firstDB, nextDB, droppedDB} {
			c.lastEmittedAt[dbName] = map[string]time.Time{schemaTableKey("dbo", "existing"): now}
			c.tableRegistry.SetTablesForDatabase(dbName, []*tableInfo{
				{database: dbName, schema: "dbo", tableName: "existing"},
			})
		}
		return fixture{c: c, mock: mock, connector: connector, logs: logs, now: now}
	}
	expectNextDBCollected := func(mock sqlmock.Sqlmock) {
		expectUseDatabase(mock, nextDB)
		mock.ExpectQuery(tablesQuery).RowsWillBeClosed().WillReturnRows(sqlmock.NewRows(tableColumns).
			AddRow(nextDB, "dbo", "existing", "BASE TABLE"))
	}
	requireDroppedDBEvicted := func(t *testing.T, c *SchemaDetails) {
		require.False(t, c.tableRegistry.HasSchema(droppedDB, "dbo"))
		require.NotContains(t, c.lastEmittedAt, droppedDB)
	}
	requireSeededState := func(t *testing.T, f fixture, dbName string) {
		_, valid := f.c.tableRegistry.IsValid(dbName, "dbo.existing")
		require.True(t, valid)
		require.Equal(t, f.now, f.c.lastEmittedAt[dbName][schemaTableKey("dbo", "existing")])
	}

	t.Run("connection lost listing tables skips only that database", func(t *testing.T) {
		f := setup(t)
		expectListDatabases(f.mock, firstDB, nextDB)
		expectUseDatabase(f.mock, firstDB)
		f.mock.ExpectQuery(tablesQuery).WillReturnError(sql.ErrConnDone)
		expectNextDBCollected(f.mock)

		require.NoError(t, f.c.extractSchema(t.Context()))
		require.NoError(t, f.mock.ExpectationsWereMet())

		require.Equal(t, 1, strings.Count(f.logs.String(), "level=ERROR"))
		require.Contains(t, f.logs.String(), `msg="failed to extract schema for database" collector=schema_details database=db_a`)
		requireSeededState(t, f, firstDB)
		requireSeededState(t, f, nextDB)
		requireDroppedDBEvicted(t, f.c)
	})

	t.Run("connection lost reading metadata collects the next database on a new connection", func(t *testing.T) {
		f := setup(t)
		expectListDatabases(f.mock, firstDB, nextDB)
		expectUseDatabase(f.mock, firstDB)
		f.mock.ExpectQuery(tablesQuery).RowsWillBeClosed().WillReturnRows(sqlmock.NewRows(tableColumns).
			AddRow(firstDB, "dbo", "first", "BASE TABLE").
			AddRow(firstDB, "other", "second", "BASE TABLE"))
		f.mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"first"}))).WithArgs("dbo").
			RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "column_name", "column_type", "is_nullable", "is_identity", "default_value", "is_primary_key",
		}).AddRow("first", "id", "int", false, false, nil, true).RowError(0, killedSession))
		expectNextDBCollected(f.mock)

		require.NoError(t, f.c.extractSchema(t.Context()))
		require.NoError(t, f.mock.ExpectationsWereMet(), "the remaining schema of db_a is not queried on the lost connection")
		require.Equal(t, int32(2), f.connector.connections.Load())

		require.Equal(t, 1, strings.Count(f.logs.String(), "level=ERROR"))
		require.Contains(t, f.logs.String(), `msg="failed to extract schema for database" collector=schema_details database=db_a`)
		// The tables list completed before the connection was lost, so the
		// registry reflects it, while the unemitted tables stay due.
		_, valid := f.c.tableRegistry.IsValid(firstDB, "other.second")
		require.True(t, valid)
		require.NotContains(t, f.c.lastEmittedAt, firstDB)
		requireSeededState(t, f, nextDB)
		requireDroppedDBEvicted(t, f.c)
	})

	t.Run("connection lost switching database is retried on a new connection", func(t *testing.T) {
		f := setup(t)
		expectListDatabases(f.mock, firstDB, nextDB)
		f.mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(io.EOF)
		expectUseDatabase(f.mock, firstDB)
		f.mock.ExpectQuery(tablesQuery).RowsWillBeClosed().WillReturnRows(sqlmock.NewRows(tableColumns).
			AddRow(firstDB, "dbo", "existing", "BASE TABLE"))
		expectNextDBCollected(f.mock)

		require.NoError(t, f.c.extractSchema(t.Context()))
		require.NoError(t, f.mock.ExpectationsWereMet())
		require.Equal(t, int32(2), f.connector.connections.Load())

		require.Empty(t, f.logs.String())
		requireSeededState(t, f, firstDB)
		requireSeededState(t, f, nextDB)
		requireDroppedDBEvicted(t, f.c)
	})

	t.Run("connection lost again on retry stops the cycle", func(t *testing.T) {
		f := setup(t)
		expectListDatabases(f.mock, firstDB, nextDB)
		f.mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(io.EOF)
		f.mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(io.EOF)

		cycleErr := f.c.extractSchema(t.Context())
		require.ErrorIs(t, cycleErr, errDatabaseUnreachable)
		require.ErrorIs(t, cycleErr, io.EOF)
		require.NoError(t, f.mock.ExpectationsWereMet(), "db_b is not attempted")
		require.Equal(t, int32(2), f.connector.connections.Load())

		require.Empty(t, f.logs.String(), "the caller logs the cycle error once")
		requireSeededState(t, f, firstDB)
		requireSeededState(t, f, nextDB)
		requireDroppedDBEvicted(t, f.c)

		expectListDatabases(f.mock, firstDB, nextDB)
		expectUseDatabase(f.mock, firstDB)
		f.mock.ExpectQuery(tablesQuery).RowsWillBeClosed().WillReturnRows(sqlmock.NewRows(tableColumns))
		expectNextDBCollected(f.mock)
		require.NoError(t, f.c.extractSchema(t.Context()))
		require.NoError(t, f.mock.ExpectationsWereMet())
		require.Empty(t, f.logs.String())
		require.Equal(t, int32(3), f.connector.connections.Load())
	})
}

func TestSchemaDetailsSendsEntriesAfterQueriesComplete(t *testing.T) {
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	// Unbuffered and read by the test only, so each send blocks until the
	// test receives it.
	entries := make(chan loki.Entry)
	c, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:              db,
		CollectInterval: time.Hour,
		EntryHandler:    loki.NewEntryHandler(entries, func() {}),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	tableNames := database_observability.BuildExclusionClause([]string{"some_table"})
	expectListDatabases(mock, "some_db")
	expectUseDatabase(mock, "some_db")
	mock.ExpectQuery(fmt.Sprintf(selectTablesTemplate, exclusionClause)).WithoutArgs().RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE"}).
			AddRow("some_db", "dbo", "some_table", "BASE TABLE"))
	mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, tableNames)).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "column_name", "column_type", "is_nullable", "is_identity", "default_value", "is_primary_key",
		}).AddRow("some_table", "id", "int", false, true, nil, true))
	mock.ExpectQuery(fmt.Sprintf(selectIndexesTemplate, tableNames)).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "index_name", "seq_in_index", "column_name", "index_type", "is_unique", "is_nullable",
		}))
	mock.ExpectQuery(fmt.Sprintf(selectForeignKeysTemplate, tableNames)).WithArgs("dbo").RowsWillBeClosed().
		WillReturnRows(sqlmock.NewRows([]string{
			"table_name", "constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
		}))

	done := make(chan error, 1)
	go func() { done <- c.extractSchema(t.Context()) }()

	receive := func() loki.Entry {
		select {
		case entry := <-entries:
			return entry
		case <-time.After(5 * time.Second):
			require.FailNow(t, "timed out waiting for an entry")
			return loki.Entry{}
		}
	}

	first := receive()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, first.Labels)
	require.NoError(t, mock.ExpectationsWereMet(), "every query ran and its rows were closed before the first entry was sent")
	second := receive()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, second.Labels)
	require.NoError(t, <-done)
}

func TestSchemaDetailsStopsCleanlyMidCycle(t *testing.T) {
	tablesQuery := fmt.Sprintf(selectTablesTemplate, exclusionClause)
	tableColumns := []string{"TABLE_CATALOG", "TABLE_SCHEMA", "TABLE_NAME", "TABLE_TYPE"}
	expectListSomeDB := func(mock sqlmock.Sqlmock) {
		mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, databasesExclusionClause)).WithoutArgs().
			WillReturnRows(sqlmock.NewRows([]string{"name", "quoted_name"}).AddRow("some_db", "[some_db]"))
	}

	tests := []struct {
		name string
		// expect sets up one cycle whose last step stays in flight until the
		// collector stops. The expectations are polled while the collector
		// runs, so they must not use RowsWillBeClosed: sqlmock records closed
		// rows without locking.
		expect func(mock sqlmock.Sqlmock, c *SchemaDetails)
		check  func(t *testing.T, c *SchemaDetails)
	}{
		{
			name: "while switching database",
			expect: func(mock sqlmock.Sqlmock, _ *SchemaDetails) {
				expectListSomeDB(mock)
				mock.ExpectExec("USE " + QueryMarker + " [some_db]").WillDelayFor(time.Minute).
					WillReturnResult(sqlmock.NewResult(0, 0))
			},
		},
		{
			name: "while reading metadata",
			expect: func(mock sqlmock.Sqlmock, _ *SchemaDetails) {
				expectListSomeDB(mock)
				expectUseDatabase(mock, "some_db")
				mock.ExpectQuery(tablesQuery).WithoutArgs().
					WillReturnRows(sqlmock.NewRows(tableColumns).
						AddRow("some_db", "dbo", "first", "BASE TABLE").
						AddRow("some_db", "other", "second", "BASE TABLE"))
				// Nothing is expected for the "other" schema, so querying it
				// would fail and log an error.
				mock.ExpectQuery(fmt.Sprintf(selectColumnsTemplate, database_observability.BuildExclusionClause([]string{"first"}))).
					WithArgs("dbo").WillDelayFor(time.Minute).
					WillReturnRows(sqlmock.NewRows([]string{
						"table_name", "column_name", "column_type", "is_nullable", "is_identity", "default_value", "is_primary_key",
					}))
			},
			check: func(t *testing.T, c *SchemaDetails) {
				// The tables list completed before the metadata was read.
				_, valid := c.tableRegistry.IsValid("some_db", "dbo.first")
				require.True(t, valid)
				_, valid = c.tableRegistry.IsValid("some_db", "other.second")
				require.True(t, valid)
				require.NotContains(t, c.lastEmittedAt, "some_db")
			},
		},
		{
			name: "while waiting on a stalled pipeline",
			expect: func(mock sqlmock.Sqlmock, c *SchemaDetails) {
				// Within EmitInterval, so no metadata is due and the first send stalls.
				c.lastEmittedAt["some_db"] = map[string]time.Time{schemaTableKey("dbo", "first"): time.Now()}
				expectListSomeDB(mock)
				expectUseDatabase(mock, "some_db")
				mock.ExpectQuery(tablesQuery).WithoutArgs().
					WillReturnRows(sqlmock.NewRows(tableColumns).AddRow("some_db", "dbo", "first", "BASE TABLE"))
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			logs := &bytes.Buffer{}
			c, err := NewSchemaDetails(SchemaDetailsArguments{
				DB:              db,
				CollectInterval: time.Hour,
				// Never read, so any send blocks until the collector stops.
				EntryHandler: loki.NewEntryHandler(make(chan loki.Entry), func() {}),
				Logger:       slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelError})),
			})
			require.NoError(t, err)
			tt.expect(mock, c)

			require.NoError(t, c.Start(t.Context()))
			// sqlmock marks a query as met when it starts, before its delay.
			require.Eventually(t, func() bool { return mock.ExpectationsWereMet() == nil }, 5*time.Second, 10*time.Millisecond)

			stopped := make(chan struct{})
			go func() {
				c.Stop()
				close(stopped)
			}()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				require.FailNow(t, "the collector did not stop mid-cycle")
			}
			require.True(t, c.Stopped())
			require.Empty(t, logs.String())
			if tt.check != nil {
				tt.check(t, c)
			}
		})
	}
}

func TestSchemaDetailsSendEntryAfterCancellation(t *testing.T) {
	// Buffered so the pipeline is always ready to receive.
	entries := make(chan loki.Entry, 1)
	c, err := NewSchemaDetails(SchemaDetailsArguments{
		CollectInterval: time.Hour,
		EntryHandler:    loki.NewEntryHandler(entries, func() {}),
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	// select picks randomly between ready cases, so repeat to catch an entry
	// slipping through.
	for range 20 {
		require.ErrorIs(t, c.sendEntry(ctx, loki.Entry{}), context.Canceled)
	}
	require.Empty(t, entries)
}

type schemaDetailsTestConnector struct {
	mockDriver  driver.Driver
	dsn         string
	connections atomic.Int32
}

func (c *schemaDetailsTestConnector) Driver() driver.Driver {
	return c.mockDriver
}

func (c *schemaDetailsTestConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.mockDriver.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	c.connections.Add(1)
	return &schemaDetailsTestConn{schemaDetailsMockConn: conn.(schemaDetailsMockConn)}, nil
}

type schemaDetailsMockConn interface {
	driver.Conn
	driver.ExecerContext
	driver.QueryerContext
}

type schemaDetailsTestConn struct {
	schemaDetailsMockConn
	invalid bool
}

func (c *schemaDetailsTestConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if c.invalid {
		return nil, driver.ErrBadConn
	}
	result, err := c.schemaDetailsMockConn.ExecContext(ctx, query, args)
	if err == io.EOF {
		c.invalid = true
	}
	return result, err
}

func (c *schemaDetailsTestConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if c.invalid {
		return nil, driver.ErrBadConn
	}
	rows, err := c.schemaDetailsMockConn.QueryContext(ctx, query, args)
	if err != nil {
		return nil, err
	}
	return &schemaDetailsTestRows{Rows: rows, conn: c}, nil
}

func (c *schemaDetailsTestConn) IsValid() bool {
	return !c.invalid
}

type schemaDetailsTestRows struct {
	driver.Rows
	conn *schemaDetailsTestConn
}

func (r *schemaDetailsTestRows) Next(dest []driver.Value) error {
	err := r.Rows.Next(dest)
	// The driver invalidates the session on a killed-session error and
	// returns the original SQL Server error from Rows.Next.
	if serverErr, ok := err.(mssql.Error); ok && serverErr.Number == 596 {
		r.conn.invalid = true
	}
	return err
}

func expectListDatabases(mock sqlmock.Sqlmock, databases ...string) {
	rows := sqlmock.NewRows([]string{"name", "quoted_name"})
	for _, db := range databases {
		rows.AddRow(db, "["+db+"]")
	}
	mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, databasesExclusionClause)).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
}

func expectUseDatabase(mock sqlmock.Sqlmock, dbName string) {
	mock.ExpectExec(fmt.Sprintf("USE "+QueryMarker+" [%s]", dbName)).WillReturnResult(sqlmock.NewResult(0, 0))
}
