package collector

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/util"
)

// expectDatabaseQueryStoreState mocks the Query Store state of database, the
// database selected on the connection the preflight runs on.
func expectDatabaseQueryStoreState(mock sqlmock.Sqlmock, database, state string) {
	expectDatabaseQueryStoreStateWithID(mock, database, testDatabaseID, state)
}

// expectDatabaseQueryStoreStateWithID mocks the Query Store state of database,
// whose DB_ID() is databaseID.
func expectDatabaseQueryStoreStateWithID(mock sqlmock.Sqlmock, database string, databaseID int, state string) {
	expectDatabaseQueryStoreStateRow(mock, database, databaseID, state, 0)
}

// expectDatabaseQueryStoreStateRow mocks the Query Store state of database,
// whose DB_ID() is databaseID, with the given readonly_reason.
func expectDatabaseQueryStoreStateRow(mock sqlmock.Sqlmock, database string, databaseID int, state string, readonlyReason int64) {
	mock.ExpectQuery(selectQueryStoreState).WillReturnRows(
		sqlmock.NewRows(queryStoreStateColumns).AddRow(database, databaseID, state, "ALL", readonlyReason, false, false),
	)
}

// visitedDatabase records one call of a forEach callback.
type visitedDatabase struct {
	database string
	mode     queryStoreMode
	pinned   bool
}

// recordVisits returns a forEach callback that records each call in visits.
func recordVisits(visits *[]visitedDatabase) func(context.Context, queryer, queryStoreTarget) error {
	return func(_ context.Context, q queryer, target queryStoreTarget) error {
		_, pinned := q.(*sql.Conn)
		*visits = append(*visits, visitedDatabase{database: target.database, mode: target.mode, pinned: pinned})
		return nil
	}
}

func TestQueryStoreDatabases_WithoutDiscovery(t *testing.T) {
	tests := []struct {
		name     string
		state    string
		expected []visitedDatabase
	}{
		{
			name:     "reads the connected database on the connection pool",
			state:    "READ_WRITE",
			expected: []visitedDatabase{{database: testDatabase, mode: queryStoreModePrimary}},
		},
		{
			name:  "skips the connected database when its Query Store isn't readable",
			state: "OFF",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
				DB:     db,
				Logger: util.TestAlloyLogger(t).Slog(),
			})
			mockSelectQueryStoreState(mock, tt.state)

			var visits []visitedDatabase
			listed, err := databases.forEach(t.Context(), func(string) bool {
				t.Error("include is consulted without discovery")
				return false
			}, recordVisits(&visits))
			require.NoError(t, err)
			require.Nil(t, listed)
			require.Equal(t, tt.expected, visits)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestQueryStoreDatabases_WithDiscovery(t *testing.T) {
	t.Run("reads each readable database on its own connection and logs a skipped database once", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		var logs bytes.Buffer
		databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:       db,
			Discover: true,
			Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
		})

		expectCycle := func(dbBState string) {
			expectListDatabases(mock, "db_a", "db_b", "db_c")
			expectUseDatabase(mock, "db_a")
			expectDatabaseQueryStoreState(mock, "db_a", "READ_WRITE")
			expectUseDatabase(mock, "db_b")
			expectDatabaseQueryStoreState(mock, "db_b", dbBState)
			mock.ExpectExec("USE " + QueryMarker + " [db_c]").WillReturnError(errors.New("the server principal is not able to access the database"))
		}

		allListed := map[string]struct{}{"db_a": {}, "db_b": {}, "db_c": {}}

		expectCycle("OFF")
		var visits []visitedDatabase
		listed, err := databases.forEach(t.Context(), nil, recordVisits(&visits))
		require.NoError(t, err)
		require.Equal(t, allListed, listed, "a skipped database is still listed")
		require.Equal(t, []visitedDatabase{{database: "db_a", mode: queryStoreModePrimary, pinned: true}}, visits)

		expectCycle("OFF")
		visits = nil
		_, err = databases.forEach(t.Context(), nil, recordVisits(&visits))
		require.NoError(t, err)
		require.Equal(t, []visitedDatabase{{database: "db_a", mode: queryStoreModePrimary, pinned: true}}, visits)

		expectCycle("READ_WRITE")
		visits = nil
		_, err = databases.forEach(t.Context(), nil, recordVisits(&visits))
		require.NoError(t, err)
		require.Equal(t, []visitedDatabase{
			{database: "db_a", mode: queryStoreModePrimary, pinned: true},
			{database: "db_b", mode: queryStoreModePrimary, pinned: true},
		}, visits)
		require.NoError(t, mock.ExpectationsWereMet())

		require.Equal(t, 1, strings.Count(logs.String(), `msg="Query Store is not readable; skipping database" database=db_b`))
		require.Equal(t, 1, strings.Count(logs.String(), `msg="failed to switch database context; skipping database" database=db_c`))
		require.Equal(t, 1, strings.Count(logs.String(), `msg="collecting from database again" database=db_b`))
	})

	t.Run("an error reading one database doesn't stop the others", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		var logs bytes.Buffer
		databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:       db,
			Discover: true,
			Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
		})
		expectListDatabases(mock, "db_a", "db_b")
		expectUseDatabase(mock, "db_a")
		expectDatabaseQueryStoreState(mock, "db_a", "READ_WRITE")
		expectUseDatabase(mock, "db_b")
		expectDatabaseQueryStoreState(mock, "db_b", "READ_WRITE")

		var visited []string
		_, err = databases.forEach(t.Context(), nil, func(_ context.Context, _ queryer, target queryStoreTarget) error {
			visited = append(visited, target.database)
			if target.database == "db_a" {
				return errors.New("query timed out")
			}
			return nil
		})
		require.NoError(t, err)
		require.Equal(t, []string{"db_a", "db_b"}, visited)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Contains(t, logs.String(), `msg="failed to collect from database" database=db_a err="query timed out"`)
	})

	t.Run("a connection lost again on retry stops the cycle", func(t *testing.T) {
		dsn := t.Name()
		mockDB, mock, err := sqlmock.NewWithDSN(dsn, sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer mockDB.Close()
		db := sql.OpenDB(&schemaDetailsTestConnector{mockDriver: mockDB.Driver(), dsn: dsn})
		defer db.Close()

		databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:       db,
			Discover: true,
			Logger:   util.TestAlloyLogger(t).Slog(),
		})
		expectListDatabases(mock, "db_a", "db_b")
		mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(io.EOF)
		mock.ExpectExec("USE " + QueryMarker + " [db_a]").WillReturnError(io.EOF)

		var visits []visitedDatabase
		_, err = databases.forEach(t.Context(), nil, recordVisits(&visits))
		require.ErrorIs(t, err, errDatabaseUnreachable)
		require.Empty(t, visits)
		require.NoError(t, mock.ExpectationsWereMet(), "db_b is not attempted")
	})

	t.Run("a database that include rejects is listed but not visited", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		var logs bytes.Buffer
		databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:       db,
			Discover: true,
			Logger:   slog.New(slog.NewTextHandler(&logs, nil)),
		})
		expectListDatabases(mock, "db_a", "db_b")
		expectUseDatabase(mock, "db_b")
		expectDatabaseQueryStoreState(mock, "db_b", "READ_WRITE")

		var visits []visitedDatabase
		listed, err := databases.forEach(t.Context(), func(database string) bool { return database == "db_b" }, recordVisits(&visits))
		require.NoError(t, err)
		require.Equal(t, map[string]struct{}{"db_a": {}, "db_b": {}}, listed)
		require.Equal(t, []visitedDatabase{{database: "db_b", mode: queryStoreModePrimary, pinned: true}}, visits)
		require.NoError(t, mock.ExpectationsWereMet(), "db_a gets no USE or preflight")
		require.NotContains(t, logs.String(), "db_a")
	})

	t.Run("a listing failure returns no listed databases", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
		require.NoError(t, err)
		defer db.Close()

		databases := newQueryStoreDatabases(queryStoreDatabasesArguments{
			DB:       db,
			Discover: true,
			Logger:   util.TestAlloyLogger(t).Slog(),
		})
		mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, databasesExclusionClause)).WillReturnError(errors.New("permission denied"))

		var visits []visitedDatabase
		listed, err := databases.forEach(t.Context(), nil, recordVisits(&visits))
		require.ErrorContains(t, err, "failed to list databases")
		require.Nil(t, listed)
		require.Empty(t, visits)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
