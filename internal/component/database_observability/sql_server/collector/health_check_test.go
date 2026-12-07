package collector

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/util"
)

func expectServerPermissions(mock sqlmock.Sqlmock, permissions ...string) {
	rows := sqlmock.NewRows([]string{"permission_name"})
	for _, p := range permissions {
		rows.AddRow(p)
	}
	mock.ExpectQuery(selectMyServerPermissionsQuery).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
}

func expectPermissions(mock sqlmock.Sqlmock, permissions ...string) {
	rows := sqlmock.NewRows([]string{"permission_name"})
	for _, p := range permissions {
		rows.AddRow(p)
	}
	mock.ExpectQuery(selectMyPermissionsQuery).WithoutArgs().RowsWillBeClosed().WillReturnRows(rows)
}

func expectQueryStoreState(mock sqlmock.Sqlmock, dbName, actualState string) {
	expectQueryStoreStateWithReason(mock, dbName, actualState, nil)
}

func expectQueryStoreStateWithReason(mock sqlmock.Sqlmock, dbName, actualState string, readonlyReason driver.Value) {
	mock.ExpectQuery(selectQueryStoreState).WithoutArgs().RowsWillBeClosed().WillReturnRows(
		sqlmock.NewRows([]string{"", "actual_state_desc", "query_capture_mode_desc", "readonly_reason", "replica_roles_supported", "clouddb_internal_queries_supported"}).
			AddRow(dbName, actualState, "ALL", readonlyReason, false, false),
	)
}

func expectQueryStoreHasRows(mock sqlmock.Sqlmock, hasRows bool) {
	q := mock.ExpectQuery(selectQueryStoreHasRowsQuery).WithoutArgs()
	if hasRows {
		q.RowsWillBeClosed().WillReturnRows(sqlmock.NewRows([]string{""}).AddRow(1))
	} else {
		q.WillReturnError(sql.ErrNoRows)
	}
}

func TestHealthCheck(t *testing.T) {
	defer goleak.VerifyNone(t)

	newCollector := func(t *testing.T, db *sql.DB) *HealthCheck {
		lokiClient := loki.NewCollectingHandler()
		t.Cleanup(lokiClient.Stop)
		c, err := NewHealthCheck(HealthCheckArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)
		require.NotNil(t, c)
		return c
	}

	for _, tc := range []struct {
		name           string
		state          string
		readonlyReason driver.Value
		// updateability, when set, is the database's Updateability reported
		// when the replica role is looked up, on an edition other than Azure
		// SQL Database.
		updateability string
		wantEnabled   bool
	}{
		{name: "read-write Query Store is enabled", state: "READ_WRITE", wantEnabled: true},
		{name: "Query Store capturing on a read-only secondary is enabled", state: "READ_CAPTURE_SECONDARY", updateability: "READ_ONLY", wantEnabled: true},
		{name: "Query Store capturing on a writable database is disabled", state: "READ_CAPTURE_SECONDARY", updateability: "READ_WRITE"},
		{name: "read-only Query Store on a secondary replica is enabled", state: "READ_ONLY", readonlyReason: int64(queryStoreReadonlyReasonSecondary), wantEnabled: true},
		{name: "read-only Query Store for another reason is disabled", state: "READ_ONLY", readonlyReason: int64(65536)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			c := newCollector(t, db)

			expectListDatabases(mock, "some_db")
			expectServerPermissions(mock, "VIEW SERVER STATE")
			expectUseDatabase(mock, "some_db")
			expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
			expectQueryStoreStateWithReason(mock, "some_db", tc.state, tc.readonlyReason)
			if tc.updateability != "" {
				mockReplicaProperties(mock, 3, tc.updateability)
			}
			expectQueryStoreHasRows(mock, true)

			results, err := c.runPerDatabaseChecks(t.Context())
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())

			byName := resultsByName(results)
			require.NoError(t, byName["RequiredGrantsPresent"].err)
			require.True(t, byName["RequiredGrantsPresent"].result)
			require.NoError(t, byName["QueryStoreEnabled"].err)
			require.Equal(t, tc.wantEnabled, byName["QueryStoreEnabled"].result)
			require.NoError(t, byName["QueryStoreHasRows"].err)
			require.True(t, byName["QueryStoreHasRows"].result)
		})
	}

	t.Run("missing grant on one database", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION") // missing VIEW DATABASE STATE
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.False(t, byName["RequiredGrantsPresent"].result)
		require.Equal(t, "missing grants on: some_db", byName["RequiredGrantsPresent"].value)
		require.True(t, byName["QueryStoreEnabled"].result)
	})

	t.Run("missing server grant", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "CONNECT SQL") // missing VIEW SERVER [PERFORMANCE] STATE
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.False(t, byName["RequiredGrantsPresent"].result)
		require.Equal(t, missingServerGrantValue, byName["RequiredGrantsPresent"].value)
		require.True(t, byName["QueryStoreEnabled"].result)
	})

	t.Run("missing both server grant and database grant", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock)
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.False(t, byName["RequiredGrantsPresent"].result)
		require.Equal(t, missingServerGrantValue+"; missing grants on: some_db", byName["RequiredGrantsPresent"].value)
	})

	t.Run("VIEW SERVER PERFORMANCE STATE satisfies the server grant requirement", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "VIEW SERVER PERFORMANCE STATE")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE PERFORMANCE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.True(t, byName["RequiredGrantsPresent"].result)
	})

	t.Run("Azure SQL Database skips server-level grant check", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		lokiClient := loki.NewCollectingHandler()
		t.Cleanup(lokiClient.Stop)
		c, err := NewHealthCheck(HealthCheckArguments{
			DB:              db,
			CollectInterval: time.Millisecond,
			EngineEdition:   azureSQLDatabaseEngineEdition,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		expectListDatabases(mock, "some_db")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.True(t, byName["RequiredGrantsPresent"].result)
	})

	t.Run("query store disabled on one database", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "db_a", "db_b")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "db_a")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "db_a", "OFF")
		expectQueryStoreHasRows(mock, false)
		expectUseDatabase(mock, "db_b")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "db_b", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.True(t, byName["RequiredGrantsPresent"].result)
		require.False(t, byName["QueryStoreEnabled"].result)
		require.Contains(t, byName["QueryStoreEnabled"].value, "db_a")
		require.NotContains(t, byName["QueryStoreEnabled"].value, "db_b")
		// db_b has rows, so the aggregate has-rows check passes even though db_a doesn't.
		require.True(t, byName["QueryStoreHasRows"].result)
	})

	t.Run("VIEW DATABASE PERFORMANCE STATE (SQL Server 2022+) satisfies the Query Store grant requirement", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE PERFORMANCE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.True(t, byName["RequiredGrantsPresent"].result)
	})

	t.Run("permission or query-store-state check errors are noted separately, not reported as missing grants or disabled query store", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "db_a", "db_b")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "db_a")
		mock.ExpectQuery(selectMyPermissionsQuery).WithoutArgs().WillReturnError(fmt.Errorf("query timeout"))
		mock.ExpectQuery(selectQueryStoreState).WithoutArgs().WillReturnError(fmt.Errorf("query timeout"))
		expectQueryStoreHasRows(mock, false)
		expectUseDatabase(mock, "db_b")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "db_b", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		// db_a's checks errored out, but db_b is fully compliant, so the
		// aggregate checks pass rather than falsely reporting db_a as
		// non-compliant with grants or Query Store.
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.True(t, byName["RequiredGrantsPresent"].result)
		require.NotContains(t, byName["RequiredGrantsPresent"].value, "missing grants")
		require.Contains(t, byName["RequiredGrantsPresent"].value, "could not check: db_a")
		require.NoError(t, byName["QueryStoreEnabled"].err)
		require.True(t, byName["QueryStoreEnabled"].result)
		require.NotContains(t, byName["QueryStoreEnabled"].value, "not enabled")
		require.Contains(t, byName["QueryStoreEnabled"].value, "could not check: db_a")
	})

	t.Run("USE failure is noted separately, not reported as missing grants or disabled query store", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "db_a", "db_b")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(fmt.Errorf("database is currently restoring"))
		expectUseDatabase(mock, "db_b")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "db_b", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		// db_a couldn't be checked at all, but db_b is fully compliant, so the
		// aggregate checks pass rather than falsely reporting db_a as
		// non-compliant with grants or Query Store.
		require.NoError(t, byName["RequiredGrantsPresent"].err)
		require.True(t, byName["RequiredGrantsPresent"].result)
		require.NotContains(t, byName["RequiredGrantsPresent"].value, "missing grants")
		require.Contains(t, byName["RequiredGrantsPresent"].value, "could not check: db_a")
		require.NoError(t, byName["QueryStoreEnabled"].err)
		require.True(t, byName["QueryStoreEnabled"].result)
		require.NotContains(t, byName["QueryStoreEnabled"].value, "not enabled")
		require.Contains(t, byName["QueryStoreEnabled"].value, "could not check: db_a")
		require.NoError(t, byName["QueryStoreHasRows"].err)
		require.True(t, byName["QueryStoreHasRows"].result)
		require.Contains(t, byName["QueryStoreHasRows"].value, "could not check: db_a")
	})

	t.Run("all databases failing USE sets err so checks are not emitted as false positives", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "db_a")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(fmt.Errorf("database is currently restoring"))

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.ErrorContains(t, byName["RequiredGrantsPresent"].err, "could not check permissions on any database")
		require.ErrorContains(t, byName["QueryStoreEnabled"].err, "could not check Query Store state on any database")
		require.ErrorContains(t, byName["QueryStoreHasRows"].err, "could not check Query Store rows on any database")
	})

	t.Run("server permission query error omits RequiredGrantsPresent when database grants pass", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		mock.ExpectQuery(selectMyServerPermissionsQuery).WithoutArgs().WillReturnError(fmt.Errorf("query timeout"))
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.ErrorContains(t, byName["RequiredGrantsPresent"].err, "failed to check server permissions")
		require.NoError(t, byName["QueryStoreEnabled"].err)
		require.True(t, byName["QueryStoreEnabled"].result)
		require.NoError(t, byName["QueryStoreHasRows"].err)
		require.True(t, byName["QueryStoreHasRows"].result)
	})

	t.Run("no rows anywhere", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, false)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.NoError(t, byName["QueryStoreHasRows"].err)
		require.False(t, byName["QueryStoreHasRows"].result)
	})

	t.Run("no accessible databases fails all per-database checks", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		c := newCollector(t, db)

		expectListDatabases(mock)

		results, err := c.runPerDatabaseChecks(t.Context())
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())

		byName := resultsByName(results)
		require.False(t, byName["RequiredGrantsPresent"].result)
		require.Equal(t, "no accessible databases", byName["RequiredGrantsPresent"].value)
		require.False(t, byName["QueryStoreEnabled"].result)
		require.Equal(t, "no accessible databases", byName["QueryStoreEnabled"].value)
		require.False(t, byName["QueryStoreHasRows"].result)
		require.Equal(t, "no accessible databases", byName["QueryStoreHasRows"].value)
	})

	t.Run("Start/Stop lifecycle emits AlloyVersion and per-database checks", func(t *testing.T) {
		t.Parallel()

		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		expectListDatabases(mock, "some_db")
		expectServerPermissions(mock, "VIEW SERVER STATE")
		expectUseDatabase(mock, "some_db")
		expectPermissions(mock, "VIEW DEFINITION", "VIEW DATABASE STATE")
		expectQueryStoreState(mock, "some_db", "READ_WRITE")
		expectQueryStoreHasRows(mock, true)
		mock.MatchExpectationsInOrder(false)

		lokiClient := loki.NewCollectingHandler()
		defer lokiClient.Stop()
		c, err := NewHealthCheck(HealthCheckArguments{
			DB:              db,
			CollectInterval: time.Hour,
			EntryHandler:    lokiClient,
			Logger:          util.TestAlloyLogger(t).Slog(),
		})
		require.NoError(t, err)

		require.NoError(t, c.Start(t.Context()))
		require.Eventually(t, func() bool {
			return len(lokiClient.Received()) >= 4
		}, time.Second, time.Millisecond, "expected 4 health_status log lines (AlloyVersion + 3 per-database checks)")

		c.Stop()
		require.True(t, c.Stopped())

		var checks []string
		for _, entry := range lokiClient.Received() {
			checks = append(checks, entry.Line)
		}
		require.Contains(t, fmt.Sprint(checks), "AlloyVersion")
	})
}

func resultsByName(results []healthCheckResult) map[string]healthCheckResult {
	m := make(map[string]healthCheckResult, len(results))
	for _, r := range results {
		m[r.name] = r
	}
	return m
}
