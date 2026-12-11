package collector

import (
	"context"
	"database/sql"
	"encoding/base64"
	"fmt"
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
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/syncbuffer"
)

func Test_Postgres_SchemaDetails(t *testing.T) {
	// query_samples_test.go (in the same package) still uses the LRU goroutine,
	// so we need to ignore it here when tests run in parallel.
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t.Run("collector selects and logs schema details", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/books_store",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"books_store",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("authors"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, "", "", true).
					AddRow("name", "character varying(255)", false, "", "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}).AddRow("authors_pkey", "btree", true, pq.StringArray{"id"}, pq.StringArray{}, true),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()

		assert.Len(t, lokiEntries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="books_store" schema="public" table="authors"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true},{"name":"name","type":"character varying(255)"}],"indexes":[{"name":"authors_pkey","type":"btree","columns":["id"],"unique":true,"nullable":true}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="books_store" schema="public" table="authors" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})

	t.Run("collector selects and logs multiple schemas and multiple tables", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/books_store",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"books_store",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public").
					AddRow("postgis"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("authors").
					AddRow("categories"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("postgis").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("spatial_ref_sys"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}).AddRow("authors_pkey", "btree", true, pq.StringArray{"id"}, pq.StringArray{}, false),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "authors").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "categories").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "categories").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}).AddRow("categories_pkey", "btree", true, pq.StringArray{"id"}, pq.StringArray{}, false),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "categories").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("postgis", "spatial_ref_sys").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("srid", "integer", true, nil, "", true),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("postgis", "spatial_ref_sys").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("postgis", "spatial_ref_sys").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 6
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()

		assert.Len(t, lokiEntries, 6)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="books_store" schema="public" table="authors"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[1].Labels)
		require.Equal(t, `level="info" datname="books_store" schema="public" table="categories"`, lokiEntries[1].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[2].Labels)
		require.Equal(t, `level="info" datname="books_store" schema="postgis" table="spatial_ref_sys"`, lokiEntries[2].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[3].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[4].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[5].Labels)
		expectedAuthorsTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true}],"indexes":[{"name":"authors_pkey","type":"btree","columns":["id"],"unique":true,"nullable":false}]}`))
		expectedCategoriesTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true}],"indexes":[{"name":"categories_pkey","type":"btree","columns":["id"],"unique":true,"nullable":false}]}`))
		expectedSpatialTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"srid","type":"integer","not_null":true,"primary_key":true}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="books_store" schema="public" table="authors" table_spec="%s"`, expectedAuthorsTableSpec), lokiEntries[3].Line)
		require.Equal(t, fmt.Sprintf(`level="info" datname="books_store" schema="public" table="categories" table_spec="%s"`, expectedCategoriesTableSpec), lokiEntries[4].Line)
		require.Equal(t, fmt.Sprintf(`level="info" datname="books_store" schema="postgis" table="spatial_ref_sys" table_spec="%s"`, expectedSpatialTableSpec), lokiEntries[5].Line)
	})

	t.Run("collector discovers and collects from multiple databases", func(t *testing.T) {
		t.Parallel()

		/*
			This is the only test that sets up 3 mock connections representing a Postgres instance with 3 separate databases,
			better representing the individual connections of database discovery.
			ExpectationsWereMet() is called on each connection at end of the test, asserting that the connections are
			correctly used.
			This is the only test that will fail if distinct connections are not made.
		*/
		initialConnectionDb, initialConnectionMock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer initialConnectionDb.Close()
		db1, db1Mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db1.Close()
		db2, db2Mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db2.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              initialConnectionDb,
			DSN:             "postgres://user:pass@localhost:5432/postgres",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				switch dsn {
				case "postgres://user:pass@localhost:5432/db1":
					return db1, nil
				case "postgres://user:pass@localhost:5432/db2":
					return db2, nil
				default:
					return nil, fmt.Errorf("unexpected DSN: %s", dsn)
				}
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		initialConnectionMock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{"datname"}).
					AddRow("db1").
					AddRow("db2"),
			)

		db1Mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		db1Mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("users"))
		db1Mock.ExpectQuery(selectColumnNames).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
					AddRow("id", "integer", true, nil, "", true),
			)
		db1Mock.ExpectQuery(selectIndexes).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}))
		db1Mock.ExpectQuery(selectForeignKeys).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"constraint_name", "column_name", "referenced_table_name", "referenced_column_name"}))

		db2Mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		db2Mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("metrics"))
		db2Mock.ExpectQuery(selectColumnNames).WithArgs("public", "metrics").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
					AddRow("id", "bigint", true, nil, "", true),
			)
		db2Mock.ExpectQuery(selectIndexes).WithArgs("public", "metrics").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}))
		db2Mock.ExpectQuery(selectForeignKeys).WithArgs("public", "metrics").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"constraint_name", "column_name", "referenced_table_name", "referenced_column_name"}))

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 4
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		require.NoError(t, initialConnectionMock.ExpectationsWereMet())
		require.NoError(t, db1Mock.ExpectationsWereMet())
		require.NoError(t, db2Mock.ExpectationsWereMet())

		lokiEntries := lokiClient.Received()
		assert.Len(t, lokiEntries, 4)

		assert.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		assert.Equal(t, `level="info" datname="db1" schema="public" table="users"`, lokiEntries[0].Line)
		assert.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		assert.Equal(t, fmt.Sprintf(`level="info" datname="db1" schema="public" table="users" table_spec="%s"`, base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true}]}`))), lokiEntries[1].Line)

		assert.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[2].Labels)
		assert.Equal(t, `level="info" datname="db2" schema="public" table="metrics"`, lokiEntries[2].Line)
		assert.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[3].Labels)
		assert.Equal(t, fmt.Sprintf(`level="info" datname="db2" schema="public" table="metrics" table_spec="%s"`, base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"bigint","not_null":true,"primary_key":true}]}`))), lokiEntries[3].Line)
	})

	t.Run("collector handles multiple indexes on single table", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"multi_index_db",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("users"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true).
					AddRow("name", "character varying(255)", true, nil, "", false).
					AddRow("email", "character varying(255)", false, nil, "", false).
					AddRow("created_at", "timestamp with time zone", true, "now()", "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}).AddRow("users_pkey", "btree", true, pq.StringArray{"id"}, nil, false).
					AddRow("idx_users_email_unique", "btree", true, pq.StringArray{"email"}, nil, false).
					AddRow("idx_users_name", "btree", false, pq.StringArray{"name"}, nil, false).
					AddRow("idx_users_name_lower", "btree", false, nil, pq.StringArray{"lower(name::text)"}, true).
					AddRow("idx_users_created_at", "btree", false, pq.StringArray{"created_at"}, nil, false),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		assert.Len(t, lokiEntries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="multi_index_db" schema="public" table="users"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true},{"name":"name","type":"character varying(255)","not_null":true},{"name":"email","type":"character varying(255)"},{"name":"created_at","type":"timestamp with time zone","not_null":true,"default_value":"now()"}],"indexes":[{"name":"users_pkey","type":"btree","columns":["id"],"unique":true,"nullable":false},{"name":"idx_users_email_unique","type":"btree","columns":["email"],"unique":true,"nullable":false},{"name":"idx_users_name","type":"btree","columns":["name"],"unique":false,"nullable":false},{"name":"idx_users_name_lower","type":"btree","columns":null,"expressions":["lower(name::text)"],"unique":false,"nullable":true},{"name":"idx_users_created_at","type":"btree","columns":["created_at"],"unique":false,"nullable":false}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="multi_index_db" schema="public" table="users" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})

	t.Run("no schemas found", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		logBuffer := syncbuffer.Buffer{}
		logger, err := logging.New(&logBuffer, logging.Options{
			Level:  logging.LevelDebug,
			Format: logging.FormatLogfmt,
		})
		require.NoError(t, err)

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          logger.Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"books_store",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return strings.Contains(logBuffer.String(), `msg="no schema detected from pg_namespace"`)
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		assert.Len(t, lokiClient.Received(), 0)
	})

	t.Run("collector logs column with null and empty string default values", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"test_db",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("test_table"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).
					AddRow("id", "integer", true, nil, "", true).
					AddRow("name", "character varying(255)", false, "", "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		assert.Len(t, lokiEntries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="test_db" schema="public" table="test_table"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true},{"name":"name","type":"character varying(255)"}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="test_db" schema="public" table="test_table" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})
}

func Test_Postgres_SchemaDetails_collector_detects_auto_increment_column(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t.Run("collector detects auto increment column", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"serial_test_db",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("users"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, "nextval('users_id_seq'::regclass)", "", true).
					AddRow("username", "character varying(255)", true, nil, "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		assert.Len(t, lokiEntries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="serial_test_db" schema="public" table="users"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"auto_increment":true,"primary_key":true,"default_value":"nextval('users_id_seq'::regclass)"},{"name":"username","type":"character varying(255)","not_null":true}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="serial_test_db" schema="public" table="users" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})

	t.Run("collector detects identity column", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"identity_test_db",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("products"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "products").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, "", "a", true).
					AddRow("code", "integer", true, "", "d", false).
					AddRow("name", "character varying(255)", true, "", "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "products").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "products").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		assert.Len(t, lokiEntries, 2)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, lokiEntries[0].Labels)
		require.Equal(t, `level="info" datname="identity_test_db" schema="public" table="products"`, lokiEntries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, lokiEntries[1].Labels)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"auto_increment":true,"primary_key":true},{"name":"code","type":"integer","not_null":true,"auto_increment":true},{"name":"name","type":"character varying(255)","not_null":true}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="identity_test_db" schema="public" table="products" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})

	t.Run("collector detects foreign keys", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow(
					"books_store",
				),
			)

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)

		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("books"),
			)

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "books").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, "", "", true).
					AddRow("title", "character varying(255)", true, "", "", false).
					AddRow("author_id", "integer", true, "", "", false).
					AddRow("category_id", "integer", false, "", "", false),
			)

		mock.ExpectQuery(selectIndexes).WithArgs("public", "books").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}).AddRow("books_pkey", "btree", true, pq.StringArray{"id"}, pq.StringArray{}, false),
			)

		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "books").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}).AddRow("fk_books_author", "author_id", "authors", "id").
					AddRow("fk_books_category", "category_id", "categories", "id"),
			)

		err = collector.Start(t.Context())
		require.NoError(t, err)

		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 2
		}, 2*time.Second, 100*time.Millisecond)

		collector.Stop()
		require.Eventually(t, func() bool {
			return collector.Stopped()
		}, 5*time.Second, 100*time.Millisecond)
		lokiClient.Stop()

		err = mock.ExpectationsWereMet()
		require.NoError(t, err)

		lokiEntries := lokiClient.Received()
		require.Len(t, lokiEntries, 2)
		expectedTableSpec := base64.StdEncoding.EncodeToString([]byte(`{"columns":[{"name":"id","type":"integer","not_null":true,"primary_key":true},{"name":"title","type":"character varying(255)","not_null":true},{"name":"author_id","type":"integer","not_null":true},{"name":"category_id","type":"integer"}],"indexes":[{"name":"books_pkey","type":"btree","columns":["id"],"unique":true,"nullable":false}],"foreign_keys":[{"name":"fk_books_author","column_name":"author_id","referenced_table_name":"authors","referenced_column_name":"id"},{"name":"fk_books_category","column_name":"category_id","referenced_table_name":"categories","referenced_column_name":"id"}]}`))
		require.Equal(t, fmt.Sprintf(`level="info" datname="books_store" schema="public" table="books" table_spec="%s"`, expectedTableSpec), lokiEntries[1].Line)
	})
}

func Test_Postgres_SchemaDetails_throttling(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t.Run("second scrape within emit_interval emits OP_TABLE_DETECTION but not OP_CREATE_STATEMENT", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:           db,
			DSN:          "postgres://user:pass@localhost:5432/throttle_test_db",
			EntryHandler: lokiClient,
			Logger:       util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: tables list + per-table metadata queries.
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("throttle_test_db"))
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"column_name", "column_type", "not_nullable", "column_default",
				"identity_generation", "is_primary_key",
			}).AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"index_name", "index_type", "unique", "column_names",
				"expressions", "has_nullable_column",
			}))
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{
				"constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
			}))

		// Second scrape: only tables-list queries. Within EmitInterval so
		// no metadata queries are expected.
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("throttle_test_db"))
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))

		require.NoError(t, collector.extractNames(context.Background()))
		fakeNow = fakeNow.Add(time.Minute) // well within EmitInterval
		require.NoError(t, collector.extractNames(context.Background()))

		// First scrape emits OP_TABLE_DETECTION + OP_CREATE_STATEMENT; second
		// scrape emits only OP_TABLE_DETECTION (still emitted on every scrape).
		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 3
		}, 5*time.Second, 10*time.Millisecond)

		require.NoError(t, mock.ExpectationsWereMet())

		entries := lokiClient.Received()
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
		require.Equal(t, `level="info" datname="throttle_test_db" schema="public" table="test_table"`, entries[0].Line)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_CREATE_STATEMENT}, entries[1].Labels)
		require.Equal(t, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[2].Labels)
		require.Equal(t, `level="info" datname="throttle_test_db" schema="public" table="test_table"`, entries[2].Line)
	})

	t.Run("second scrape after emit_interval re-emits OP_CREATE_STATEMENT", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/throttle_test_db",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// Two scrapes' worth of expectations: tables list + per-table metadata.
		for i := 0; i < 2; i++ {
			mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("throttle_test_db"))
			mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
			mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))
			mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"column_name", "column_type", "not_nullable", "column_default",
					"identity_generation", "is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true))
			mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"index_name", "index_type", "unique", "column_names",
					"expressions", "has_nullable_column",
				}))
			mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
				}))
		}

		require.NoError(t, collector.extractNames(context.Background()))
		fakeNow = fakeNow.Add(database_observability.EmitInterval + time.Minute) // past the throttle window
		require.NoError(t, collector.extractNames(context.Background()))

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

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/throttle_test_db",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: two tables.
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("throttle_test_db"))
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("table_a").AddRow("table_b"))
		for _, tableName := range []string{"table_a", "table_b"} {
			mock.ExpectQuery(selectColumnNames).WithArgs("public", tableName).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"column_name", "column_type", "not_nullable", "column_default",
					"identity_generation", "is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true))
			mock.ExpectQuery(selectIndexes).WithArgs("public", tableName).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"index_name", "index_type", "unique", "column_names",
					"expressions", "has_nullable_column",
				}))
			mock.ExpectQuery(selectForeignKeys).WithArgs("public", tableName).RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
				}))
		}

		require.NoError(t, collector.extractNames(context.Background()))
		require.Contains(t, collector.lastEmittedAt[database("throttle_test_db")], schemaTableKey("public", "table_a"))
		require.Contains(t, collector.lastEmittedAt[database("throttle_test_db")], schemaTableKey("public", "table_b"))

		// Second scrape: only table_a remains. table_b should be evicted from
		// the throttle map by housekeeping. Since table_a was already emitted
		// less than EmitInterval ago, no further metadata queries are expected.
		fakeNow = fakeNow.Add(time.Minute)
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("throttle_test_db"))
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("table_a"))

		require.NoError(t, collector.extractNames(context.Background()))

		require.NoError(t, mock.ExpectationsWereMet())
		require.Contains(t, collector.lastEmittedAt[database("throttle_test_db")], schemaTableKey("public", "table_a"))
		require.NotContains(t, collector.lastEmittedAt[database("throttle_test_db")], schemaTableKey("public", "table_b"))
	})

	t.Run("same schema.table in different databases is throttled independently", func(t *testing.T) {
		t.Parallel()

		dbA, mockA, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer dbA.Close()

		dbB, mockB, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer dbB.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              dbA, // initial connection
			DSN:             "postgres://user:pass@localhost:5432/db_a",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				if strings.Contains(dsn, "db_a") {
					return dbA, nil
				}
				return dbB, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: getAllDatabases (on dbA) returns two databases.
		mockA.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("db_a").AddRow("db_b"))

		// Per-database expectations: each db has a single "public.test_table".
		for _, m := range []sqlmock.Sqlmock{mockA, mockB} {
			m.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
			m.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))
			m.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"column_name", "column_type", "not_nullable", "column_default",
					"identity_generation", "is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true))
			m.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"index_name", "index_type", "unique", "column_names",
					"expressions", "has_nullable_column",
				}))
			m.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
				}))
		}

		require.NoError(t, collector.extractNames(context.Background()))

		// Each database produces an OP_TABLE_DETECTION + OP_CREATE_STATEMENT.
		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) == 4
		}, 5*time.Second, 10*time.Millisecond)

		require.NoError(t, mockA.ExpectationsWereMet())
		require.NoError(t, mockB.ExpectationsWereMet())

		require.Contains(t, collector.lastEmittedAt[database("db_a")], schemaTableKey("public", "test_table"))
		require.Contains(t, collector.lastEmittedAt[database("db_b")], schemaTableKey("public", "test_table"))
		require.Len(t, collector.lastEmittedAt, 2)
	})

	t.Run("transient extractSchemas error does not purge throttle entries", func(t *testing.T) {
		t.Parallel()

		// Single mock used for both databases. The factory returns this
		// connection (which is also the initial connection), so extractNames
		// never calls conn.Close() on it.
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/db_a",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)
		collector.now = func() time.Time { return fakeNow }

		// First scrape: both databases succeed. Each populates a throttle entry.
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("db_a").AddRow("db_b"))
		for i := 0; i < 2; i++ {
			mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
			mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))
			mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"column_name", "column_type", "not_nullable", "column_default",
					"identity_generation", "is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true))
			mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"index_name", "index_type", "unique", "column_names",
					"expressions", "has_nullable_column",
				}))
			mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
				WillReturnRows(sqlmock.NewRows([]string{
					"constraint_name", "column_name", "referenced_table_name", "referenced_column_name",
				}))
		}

		require.NoError(t, collector.extractNames(context.Background()))
		require.Contains(t, collector.lastEmittedAt[database("db_a")], schemaTableKey("public", "test_table"))
		require.Contains(t, collector.lastEmittedAt[database("db_b")], schemaTableKey("public", "test_table"))

		// Second scrape (within EmitInterval): db_a scrapes successfully but
		// is throttled (no metadata queries). db_b's selectSchemaNames fails
		// transiently. The throttle entry for db_b must survive — otherwise
		// the throttle guarantee is broken.
		fakeNow = fakeNow.Add(time.Minute)
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("db_a").AddRow("db_b"))
		// db_a: schemas + tables (throttled, so no metadata queries)
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("test_table"))
		// db_b: schemas query fails
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().
			WillReturnError(fmt.Errorf("transient db_b error"))

		require.NoError(t, collector.extractNames(context.Background()))

		require.NoError(t, mock.ExpectationsWereMet())

		require.Contains(t, collector.lastEmittedAt[database("db_a")], schemaTableKey("public", "test_table"))
		require.Contains(t, collector.lastEmittedAt[database("db_b")], schemaTableKey("public", "test_table"),
			"transient error for db_b must not purge its throttle entries")
	})
}

func Test_Postgres_SchemaDetails_ErrorCases(t *testing.T) {
	t.Run("getAllDatabases returns error when there is an error iterating database rows", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).
			WillReturnRows(
				sqlmock.NewRows([]string{"datname"}).
					AddRow("testdb").
					RowError(0, fmt.Errorf("row iteration error")))

		collector := &SchemaDetails{
			logger:            logging.NewSlogNop(),
			initialConnection: db,
		}
		_, err = collector.getAllDatabases(context.Background())

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("extractSchemas preserves registry and throttle when a schema's table query fails", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector := &SchemaDetails{
			logger:        logging.NewSlogNop(),
			now:           func() time.Time { return fakeNow },
			lastEmittedAt: map[database]map[string]time.Time{},
			tableRegistry: NewTableRegistry(),
			entryHandler:  lokiClient,
		}
		// Pre-seed state from a previous successful scrape so the metadata
		// fetch is throttled (no per-table queries needed) and we can verify
		// the registry/throttle survive a partial read of the current sweep.
		collector.lastEmittedAt[database("testdb")] = map[string]time.Time{
			schemaTableKey("schema_a", "table_a"): fakeNow,
		}
		collector.tableRegistry.SetTablesForDatabase("testdb", []*tableInfo{
			{database: "testdb", schema: "schema_a", tableName: "previous_table"},
		})

		mock.ExpectQuery(selectSchemaNames).
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).
				AddRow("schema_a").
				AddRow("schema_b").
				AddRow("schema_c"))
		mock.ExpectQuery(selectTableNames).WithArgs("schema_a").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("table_a"))
		mock.ExpectQuery(selectTableNames).WithArgs("schema_b").
			WillReturnError(fmt.Errorf("transient tables query failure"))

		err = collector.extractSchemas(context.Background(), "testdb", db)
		require.NoError(t, err, "per-schema query failure should not propagate")
		require.NoError(t, mock.ExpectationsWereMet())

		require.Contains(t, collector.lastEmittedAt[database("testdb")], schemaTableKey("schema_a", "table_a"),
			"throttle entries must survive a partial schemas sweep")

		resolved, ok := collector.tableRegistry.IsValid("testdb", "previous_table")
		require.True(t, ok, "tableRegistry must not be overwritten by a partial schemas sweep")
		require.Equal(t, "previous_table", resolved)
		_, ok = collector.tableRegistry.IsValid("testdb", "table_a")
		require.False(t, ok, "tableRegistry must not be partially overwritten with the in-progress sweep")

		// schema_a.table_a is still detected and emitted before schema_b fails.
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			entries := lokiClient.Received()
			require.Len(c, entries, 1)
			require.Equal(c, model.LabelSet{"op": database_observability.OP_TABLE_DETECTION}, entries[0].Labels)
			require.Equal(c, `level="info" datname="testdb" schema="schema_a" table="table_a"`, entries[0].Line)
		}, 2*time.Second, 100*time.Millisecond)
	})

	t.Run("fetchTableDefinitions returns error when selectColumnNames query fails", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").
			WillReturnError(fmt.Errorf("column query error"))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchTableDefinitions(context.Background(), &tableInfo{
			database:  "testdb",
			schema:    "public",
			tableName: "test_table",
		}, db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectColumnNames query fails", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		collector := &SchemaDetails{
			logger: logging.NewSlogNop(),
		}

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").
			WillReturnError(fmt.Errorf("column query error"))

		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectColumnNames rows fail to scan", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		collector := &SchemaDetails{
			logger: logging.NewSlogNop(),
		}

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation"}).
				AddRow("id", "integer", true, nil, ""))

		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when there is an error iterating selectColumnNames result set", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").
			WillReturnRows(
				sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
					AddRow("id", "integer", true, nil, "", true).
					RowError(0, fmt.Errorf("result set error")))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectIndexes returns an error", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").
			WillReturnError(fmt.Errorf("index query error"))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectIndexes rows fail to scan", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions"}).
				AddRow("idx_test", "btree", true, pq.StringArray{"id"}, pq.StringArray{}))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when there is an error iterating selectIndexes result set", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").
			WillReturnRows(
				sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}).
					AddRow("idx_test", "btree", true, pq.StringArray{"id"}, pq.StringArray{}, false).
					RowError(0, fmt.Errorf("result set error")))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectForeignKeys query fails", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}))
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").
			WillReturnError(fmt.Errorf("foreign key query error"))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when selectForeignKeys rows fail to scan", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}))
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"constraint_name", "column_name", "referenced_table_name"}).
				AddRow("fk_test", "author_id", "authors"))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fetchColumnsDefinitions returns error when there is an error iterating selectForeignKeys result set", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"column_name", "column_type", "not_nullable", "column_default", "identity_generation", "is_primary_key"}).
				AddRow("id", "integer", true, nil, "", true))
		mock.ExpectQuery(selectIndexes).WithArgs("public", "test_table").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"index_name", "index_type", "unique", "column_names", "expressions", "has_nullable_column"}))
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "test_table").
			WillReturnRows(
				sqlmock.NewRows([]string{"constraint_name", "column_name", "referenced_table_name", "referenced_column_name"}).
					AddRow("fk_test", "author_id", "authors", "id").
					RowError(0, fmt.Errorf("result set error")))

		collector := &SchemaDetails{logger: logging.NewSlogNop()}
		_, err = collector.fetchColumnsDefinitions(context.Background(), "testdb", "public", "test_table", db)

		require.Error(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func Test_TableRegistry_IsValid(t *testing.T) {
	t.Run("returns true when table exists in registry", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
			{database: "mydb", schema: "public", tableName: "orders"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "users")
		assert.True(t, valid)
		assert.Equal(t, "users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "orders")
		assert.True(t, valid)
		assert.Equal(t, "orders", resolvedTable)
	})

	t.Run("returns false when table does not exist in registry", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "nonexistent")
		assert.False(t, valid)
		assert.Equal(t, "nonexistent", resolvedTable)
	})

	t.Run("returns false given nonexistent database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("otherdb", "users")
		assert.False(t, valid)
		assert.Equal(t, "users", resolvedTable)
	})

	t.Run("returns false for empty registry", func(t *testing.T) {
		tr := NewTableRegistry()

		resolvedTable, valid := tr.IsValid("mydb", "users")
		assert.False(t, valid)
		assert.Equal(t, "users", resolvedTable)
	})

	t.Run("returns true when table exists in multiple schemas", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
			{database: "mydb", schema: "private", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "users")
		assert.True(t, valid)
		assert.Equal(t, "users", resolvedTable)
	})

	t.Run("returns true when schema-qualified table exists", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "private", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "private.users")
		assert.True(t, valid)
		assert.Equal(t, "private.users", resolvedTable)
	})

	t.Run("unquoted table name matches lowercase registry entry", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		// Unquoted identifier is folded to lowercase by postgres
		resolvedTable, valid := tr.IsValid("mydb", "USERS")
		assert.True(t, valid)
		assert.Equal(t, "users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "Users")
		assert.True(t, valid)
		assert.Equal(t, "users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "users")
		assert.True(t, valid)
		assert.Equal(t, "users", resolvedTable)
	})

	t.Run("unquoted table name matches mixed case registry entry", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "MyTable"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "MyTable")
		assert.True(t, valid)
		assert.Equal(t, "MyTable", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "mytable")
		assert.False(t, valid)
		assert.Equal(t, "mytable", resolvedTable)
	})

	t.Run("schema-qualified unquoted table name matches lowercase registry entry", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("mydb", "PUBLIC.USERS")
		assert.True(t, valid)
		assert.Equal(t, "public.users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "Public.Users")
		assert.True(t, valid)
		assert.Equal(t, "public.users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "public.users")
		assert.True(t, valid)
		assert.Equal(t, "public.users", resolvedTable)
	})

	t.Run("schema-qualified quoted table match exact case", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "MyTable"},
		})

		resolvedTable, valid := tr.IsValid("mydb", `public."MyTable"`)
		assert.True(t, valid)
		assert.Equal(t, "public.MyTable", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "public.mytable")
		assert.False(t, valid)
		assert.Equal(t, "public.mytable", resolvedTable)
	})

	t.Run("schema-qualified with quoted schema match exact case", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "MySchema", tableName: "users"},
		})

		resolvedTable, valid := tr.IsValid("mydb", `"MySchema".users`)
		assert.True(t, valid)
		assert.Equal(t, "MySchema.users", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "myschema.users")
		assert.False(t, valid)
		assert.Equal(t, "myschema.users", resolvedTable)
	})

	t.Run("both schema and table quoted match exact case", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "MySchema", tableName: "MyTable"},
		})

		resolvedTable, valid := tr.IsValid("mydb", `"MySchema"."MyTable"`)
		assert.True(t, valid)
		assert.Equal(t, "MySchema.MyTable", resolvedTable)

		resolvedTable, valid = tr.IsValid("mydb", "myschema.mytable")
		assert.False(t, valid)
		assert.Equal(t, "myschema.mytable", resolvedTable)
	})

	t.Run("unqualified lookup prefers exact case match over lowercase match in another schema", func(t *testing.T) {
		for i := 0; i < 50; i++ {
			tr := NewTableRegistry()
			tr.SetTablesForDatabase("mydb", []*tableInfo{
				{database: "mydb", schema: "schema_a", tableName: "users"},
				{database: "mydb", schema: "schema_b", tableName: "Users"},
				{database: "mydb", schema: "schema_c", tableName: "users"},
			})

			resolvedTable, valid := tr.IsValid("mydb", "Users")
			assert.True(t, valid)
			assert.Equal(t, "Users", resolvedTable)

			resolvedTable, valid = tr.IsValid("mydb", "USERS")
			assert.True(t, valid)
			assert.Equal(t, "users", resolvedTable)
		}
	})
}

func Test_formatPostgresIdentifier(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name:     "unquoted lowercase stays lowercase",
			input:    "users",
			expected: "users",
		},
		{
			name:     "unquoted uppercase becomes lowercase",
			input:    "USERS",
			expected: "users",
		},
		{
			name:     "unquoted mixed case becomes lowercase",
			input:    "MyTable",
			expected: "mytable",
		},
		{
			name:     "quoted lowercase preserves case",
			input:    `"users"`,
			expected: "users",
		},
		{
			name:     "quoted uppercase preserves case",
			input:    `"USERS"`,
			expected: "USERS",
		},
		{
			name:     "quoted mixed case preserves case",
			input:    `"MyTable"`,
			expected: "MyTable",
		},
		{
			name:     "single quote is not identifier quote",
			input:    "'users'",
			expected: "'users'",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := formatPostgresIdentifier(tc.input)
			assert.Equal(t, tc.expected, result)
		})
	}
}

func Test_parseSchemaQualifiedIfAny(t *testing.T) {
	tests := []struct {
		name           string
		input          string
		expectedSchema schema
		expectedTable  table
	}{
		{
			name:           "simple table name",
			input:          "users",
			expectedSchema: "",
			expectedTable:  "users",
		},
		{
			name:           "uppercase table name",
			input:          "USERS",
			expectedSchema: "",
			expectedTable:  "USERS",
		},
		{
			name:           "schema-qualified lowercase",
			input:          "public.users",
			expectedSchema: "public",
			expectedTable:  "users",
		},
		{
			name:           "schema-qualified uppercase",
			input:          "PUBLIC.USERS",
			expectedSchema: "public",
			expectedTable:  "users",
		},
		{
			name:           "schema-qualified mixed case",
			input:          "Public.Users",
			expectedSchema: "public",
			expectedTable:  "users",
		},
		{
			name:           "quoted table in schema-qualified name",
			input:          `public."MyTable"`,
			expectedSchema: "public",
			expectedTable:  "MyTable",
		},
		{
			name:           "quoted schema in schema-qualified name",
			input:          `"MySchema".users`,
			expectedSchema: "MySchema",
			expectedTable:  "users",
		},
		{
			name:           "both quoted in schema-qualified name",
			input:          `"MySchema"."MyTable"`,
			expectedSchema: "MySchema",
			expectedTable:  "MyTable",
		},
		{
			name:           "quoted schema uppercase table",
			input:          `"MySchema".USERS`,
			expectedSchema: "MySchema",
			expectedTable:  "users",
		},
		{
			name:           "uppercase schema quoted table",
			input:          `PUBLIC."MyTable"`,
			expectedSchema: "public",
			expectedTable:  "MyTable",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotSchema, gotTable := parseSchemaQualifiedIfAny(tc.input)
			assert.Equal(t, tc.expectedSchema, gotSchema)
			assert.Equal(t, tc.expectedTable, gotTable)
		})
	}
}

func Test_TableRegistry_SchemasForDatabase(t *testing.T) {
	t.Run("returns all schemas for a known database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
			{database: "mydb", schema: "catalog", tableName: "products"},
			{database: "mydb", schema: "catalog", tableName: "categories"},
		})

		schemas := tr.SchemasForDatabase("mydb")
		assert.ElementsMatch(t, []string{"public", "catalog"}, schemas)
	})

	t.Run("returns nil for an unknown database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		assert.Nil(t, tr.SchemasForDatabase("otherdb"))
	})

	t.Run("returns nil for an empty registry", func(t *testing.T) {
		tr := NewTableRegistry()
		assert.Nil(t, tr.SchemasForDatabase("mydb"))
	})
}

func Test_TableRegistry_HasSchema(t *testing.T) {
	t.Run("returns true for a schema present in the database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		assert.True(t, tr.HasSchema("mydb", "public"))
	})

	t.Run("returns false for a schema absent from the database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		assert.False(t, tr.HasSchema("mydb", "catalog"))
	})

	t.Run("returns false for an unknown database", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "public", tableName: "users"},
		})

		assert.False(t, tr.HasSchema("otherdb", "public"))
	})

	t.Run("matches schema names exactly", func(t *testing.T) {
		tr := NewTableRegistry()
		tr.SetTablesForDatabase("mydb", []*tableInfo{
			{database: "mydb", schema: "CaseSensitive", tableName: "users"},
		})

		assert.True(t, tr.HasSchema("mydb", "CaseSensitive"))
		assert.False(t, tr.HasSchema("mydb", "casesensitive"))
	})
}

func Test_SchemaDetails_populates_TableRegistry(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	t.Run("extractSchemas populates TableRegistry", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)
		require.NotNil(t, collector)

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"datname",
				}).AddRow("testdb"),
			)
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"schema_name",
				}).AddRow("public"),
			)
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"table_name",
				}).AddRow("users").AddRow("orders"),
			)
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true),
			)
		mock.ExpectQuery(selectIndexes).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "users").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)
		mock.ExpectQuery(selectColumnNames).WithArgs("public", "orders").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"column_name",
					"column_type",
					"not_nullable",
					"column_default",
					"identity_generation",
					"is_primary_key",
				}).AddRow("id", "integer", true, nil, "", true),
			)
		mock.ExpectQuery(selectIndexes).WithArgs("public", "orders").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"index_name",
					"index_type",
					"unique",
					"column_names",
					"expressions",
					"has_nullable_column",
				}),
			)
		mock.ExpectQuery(selectForeignKeys).WithArgs("public", "orders").RowsWillBeClosed().
			WillReturnRows(
				sqlmock.NewRows([]string{
					"constraint_name",
					"column_name",
					"referenced_table_name",
					"referenced_column_name",
				}),
			)

		require.NoError(t, collector.extractNames(context.Background()))

		require.NoError(t, mock.ExpectationsWereMet())
		collector.tableRegistry.mu.RLock()
		actual := collector.tableRegistry.tables
		collector.tableRegistry.mu.RUnlock()
		assert.Equal(t, map[database]map[schema]map[table]struct{}{
			"testdb": {
				"public": {
					"users":  struct{}{},
					"orders": struct{}{},
				},
			},
		}, actual)
	})

	t.Run("extractNames prunes undiscovered databases from TableRegistry", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector, err := NewSchemaDetails(SchemaDetailsArguments{
			DB:              db,
			DSN:             "postgres://user:pass@localhost:5432/testdb",
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
			dbConnectionFactory: func(dsn string) (*sql.DB, error) {
				return db, nil
			},
		})
		require.NoError(t, err)

		collector.tableRegistry.SetTablesForDatabase("gone_db", []*tableInfo{
			{database: "gone_db", schema: "public", tableName: "old_table"},
		})
		collector.tableRegistry.SetTablesForDatabase("testdb", []*tableInfo{
			{database: "testdb", schema: "public", tableName: "users"},
		})
		collector.lastEmittedAt[database("testdb")] = map[string]time.Time{
			schemaTableKey("public", "users"): collector.now(),
		}

		mock.ExpectQuery(fmt.Sprintf(selectAllDatabases, exclusionClause)).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"datname"}).AddRow("testdb"))
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}).AddRow("public"))
		mock.ExpectQuery(selectTableNames).WithArgs("public").RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"table_name"}).AddRow("users"))

		require.NoError(t, collector.extractNames(context.Background()))
		require.NoError(t, mock.ExpectationsWereMet())

		_, valid := collector.tableRegistry.IsValid("gone_db", "old_table")
		assert.False(t, valid)
		assert.Nil(t, collector.tableRegistry.SchemasForDatabase("gone_db"))

		resolved, valid := collector.tableRegistry.IsValid("testdb", "users")
		assert.True(t, valid)
		assert.Equal(t, "users", resolved)
	})

	t.Run("extractSchemas clears TableRegistry when database has no schemas", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		collector := &SchemaDetails{
			logger:        logging.NewSlogNop(),
			now:           time.Now,
			lastEmittedAt: map[database]map[string]time.Time{},
			tableRegistry: NewTableRegistry(),
			entryHandler:  lokiClient,
		}
		collector.tableRegistry.SetTablesForDatabase("testdb", []*tableInfo{
			{database: "testdb", schema: "public", tableName: "previous_table"},
		})

		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name"}))

		require.NoError(t, collector.extractSchemas(context.Background(), "testdb", db))
		require.NoError(t, mock.ExpectationsWereMet())

		_, valid := collector.tableRegistry.IsValid("testdb", "previous_table")
		assert.False(t, valid)
		assert.Nil(t, collector.tableRegistry.SchemasForDatabase("testdb"))
	})

	t.Run("extractSchemas preserves TableRegistry and throttle when pg_namespace row scan fails", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()

		fakeNow := time.Date(2024, 5, 1, 12, 0, 0, 0, time.UTC)
		collector := &SchemaDetails{
			logger:        logging.NewSlogNop(),
			now:           func() time.Time { return fakeNow },
			lastEmittedAt: map[database]map[string]time.Time{},
			tableRegistry: NewTableRegistry(),
			entryHandler:  lokiClient,
		}
		collector.lastEmittedAt[database("testdb")] = map[string]time.Time{
			schemaTableKey("public", "previous_table"): fakeNow,
		}
		collector.tableRegistry.SetTablesForDatabase("testdb", []*tableInfo{
			{database: "testdb", schema: "public", tableName: "previous_table"},
		})

		// Return 2 columns instead of 1 so schemaRs.Scan(&schema) fails without setting schemaRs.Err().
		mock.ExpectQuery(selectSchemaNames).WithoutArgs().RowsWillBeClosed().
			WillReturnRows(sqlmock.NewRows([]string{"schema_name", "extra"}).AddRow("public", "unexpected"))

		require.NoError(t, collector.extractSchemas(context.Background(), "testdb", db))
		require.NoError(t, mock.ExpectationsWereMet())

		require.Contains(t, collector.lastEmittedAt[database("testdb")], schemaTableKey("public", "previous_table"))
		resolved, valid := collector.tableRegistry.IsValid("testdb", "previous_table")
		assert.True(t, valid)
		assert.Equal(t, "previous_table", resolved)
	})
}

func Test_Postgres_SchemaDetails_ExcludeDatabases(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:               db,
		DSN:              "postgres://user:pass@localhost:5432/testdb",
		CollectInterval:  time.Millisecond,
		ExcludeDatabases: []string{"excluded_database"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
		dbConnectionFactory: func(dsn string) (*sql.DB, error) {
			return db, nil
		},
	})
	require.NoError(t, err)
	require.NotNil(t, collector)

	// Verify the query uses the custom exclusion clause that includes both default and user-provided exclusions
	expectedQuery := fmt.Sprintf(selectAllDatabases, buildExcludedDatabasesClause([]string{"excluded_database"}))
	mock.ExpectQuery(expectedQuery).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{"datname"}))

	_, err = collector.getAllDatabases(context.Background())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSchemaDetails_IncludeDatabases(t *testing.T) {
	defer goleak.VerifyNone(t, goleak.IgnoreTopFunction("github.com/hashicorp/golang-lru/v2/expirable.NewLRU[...].func1"))

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	collector, err := NewSchemaDetails(SchemaDetailsArguments{
		DB:               db,
		DSN:              "postgres://user:pass@localhost:5432/testdb",
		CollectInterval:  time.Millisecond,
		IncludeDatabases: []string{"included_database"},
		EntryHandler:     lokiClient,
		Logger:           util.TestAlloyLogger(t).Slog(),
		dbConnectionFactory: func(dsn string) (*sql.DB, error) {
			return db, nil
		},
	})
	require.NoError(t, err)

	expectedQuery := fmt.Sprintf(selectAllDatabases, buildDatabaseFilterClause(nil, []string{"included_database"}, "datname"))
	mock.ExpectQuery(expectedQuery).
		WithoutArgs().RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{"datname"}))

	_, err = collector.getAllDatabases(context.Background())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}
