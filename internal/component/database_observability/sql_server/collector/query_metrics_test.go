package collector

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/util"
)

var queryHashBytes = []byte{0x00, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77}

const (
	testDatabase   = "books_store"
	testDatabaseID = 5
	testHash       = "0011223344556677"
)

func mockSelectQueryStoreState(mock sqlmock.Sqlmock, state string) {
	mockSelectQueryStoreStateWithReason(mock, state, 0)
}

func mockSelectQueryStoreStateWithReason(mock sqlmock.Sqlmock, state string, readonlyReason int64) {
	mockSelectQueryStoreStateRow(mock, state, readonlyReason, false, false)
}

func mockSelectQueryStoreStateWithReplicaRoles(mock sqlmock.Sqlmock, state string, replicaRolesSupported bool) {
	mockSelectQueryStoreStateWithSupport(mock, state, replicaRolesSupported, false)
}

func mockSelectQueryStoreStateWithSupport(mock sqlmock.Sqlmock, state string, replicaRolesSupported, cloudDBInternalQueriesColumnSupported bool) {
	mockSelectQueryStoreStateRow(mock, state, 0, replicaRolesSupported, cloudDBInternalQueriesColumnSupported)
}

func mockSelectQueryStoreStateRow(mock sqlmock.Sqlmock, state string, readonlyReason int64, replicaRolesSupported, cloudDBInternalQueriesColumnSupported bool) {
	mock.ExpectQuery(selectQueryStoreState).WillReturnRows(
		sqlmock.NewRows(queryStoreStateColumns).
			AddRow(testDatabase, testDatabaseID, state, "ALL", readonlyReason, replicaRolesSupported, cloudDBInternalQueriesColumnSupported),
	)
}

var queryStoreStateColumns = []string{"database_name", "database_id", "actual_state_desc", "query_capture_mode_desc", "readonly_reason", "replica_roles_supported", "clouddb_internal_queries_supported"}

func mockReplicaProperties(mock sqlmock.Sqlmock, engineEdition int, updateability string) {
	mockReplicaPropertiesWithEdition(mock, engineEdition, "GeneralPurpose", updateability)
}

func mockReplicaPropertiesWithEdition(mock sqlmock.Sqlmock, engineEdition int, edition, updateability string) {
	mock.ExpectQuery(selectDatabaseReplicaProperties).WillReturnRows(
		sqlmock.NewRows([]string{"", "", ""}).AddRow(engineEdition, updateability, edition),
	)
}

// mockHyperscaleReplicaRole mocks the connected Hyperscale replica's role. A
// nil parentRole means the replica has no parent.
func mockHyperscaleReplicaRole(mock sqlmock.Sqlmock, role int, parentRole any) {
	mock.ExpectQuery(selectHyperscaleReplicaRole).WillReturnRows(
		sqlmock.NewRows([]string{"", ""}).AddRow(role, parentRole),
	)
}

func mockGeoSecondaryLinks(mock sqlmock.Sqlmock, links int) {
	mock.ExpectQuery(selectGeoSecondaryLinks).WillReturnRows(
		sqlmock.NewRows([]string{""}).AddRow(links),
	)
}

var queryMetricsColumns = []string{"query_hash", "executions", "errors", "total_duration_us", "window_duration_us"}

func mockQueryMetricsRows(executions, errorExecutions int64, durationMicroseconds float64) *sqlmock.Rows {
	return sqlmock.NewRows(queryMetricsColumns).
		AddRow(queryHashBytes, executions, errorExecutions, durationMicroseconds, durationMicroseconds)
}

var planCacheMetricsColumns = []string{"database_id", "query_hash", "executions", "errors", "total_duration_us", "window_duration_us"}

// mockPlanCacheMetricsRows returns plan cache totals of testDatabaseID.
func mockPlanCacheMetricsRows(executions, errorExecutions int64, durationMicroseconds float64) *sqlmock.Rows {
	return sqlmock.NewRows(planCacheMetricsColumns).
		AddRow(testDatabaseID, queryHashBytes, executions, errorExecutions, durationMicroseconds, durationMicroseconds)
}

func TestQueryMetrics_CollectAcrossIntervalRollover(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        prometheus.NewRegistry(),
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	poll := func(executions, errorExecutions int64, durationMicroseconds float64) {
		t.Helper()
		mockSelectQueryStoreState(mock, "READ_WRITE")
		mock.ExpectQuery(selectQueryMetrics).
			WithArgs(sql.Named("limit", 50), sql.Named("lookback_window", 3600), sql.Named("exclude_current_user", false), sql.Named("collector_marker", QueryMarker)).
			WillReturnRows(mockQueryMetricsRows(executions, errorExecutions, durationMicroseconds))
		require.NoError(t, c.collect(context.Background()))
	}

	// First sighting: series created at zero, historical totals not emitted.
	poll(10, 2, 5_000_000)
	require.Equal(t, 0.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 0.0, counterValue(t, c.errorsMetric))
	require.Equal(t, 0.0, counterValue(t, c.durationMetric))

	// Interval A closes and B opens; the full-history sum keeps growing, so only
	// the increase is emitted.
	poll(14, 3, 8_500_000)
	require.Equal(t, 4.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 1.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 3.5, counterValue(t, c.durationMetric), 1e-9)

	// A new Query Store interval opens (rollover). Because the query sums full
	// history, the total keeps growing, so deltas continue to accumulate.
	poll(20, 4, 12_000_000)
	require.Equal(t, 10.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 2.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 7.0, counterValue(t, c.durationMetric), 1e-9)

	// Retention drops the oldest interval: the full-history sum decreases. The
	// counters must not regress, so nothing is emitted and the series
	// re-baselines to the new, lower totals.
	poll(6, 1, 3_000_000)
	require.Equal(t, 10.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 2.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 7.0, counterValue(t, c.durationMetric), 1e-9)

	// Growth after the retention drop is measured from the new baseline.
	poll(9, 2, 4_500_000)
	require.Equal(t, 13.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 3.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 8.5, counterValue(t, c.durationMetric), 1e-9)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQueryMetrics_QueryStoreStateChecks(t *testing.T) {
	defer goleak.VerifyNone(t)

	testCases := []struct {
		name     string
		state    string
		noRows   bool
		queryErr bool
	}{
		{name: "query store off", state: "OFF"},
		{name: "query store read only", state: "READ_ONLY"},
		{name: "no rows (missing permission)", noRows: true},
		{name: "preflight error", queryErr: true},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			c, err := NewQueryMetrics(QueryMetricsArguments{
				DB:              db,
				Registry:        prometheus.NewRegistry(),
				CollectInterval: time.Minute,
				Limit:           50,
				Lookback:        time.Hour,
				Logger:          util.TestAlloyLogger(t).Slog(),
			})
			require.NoError(t, err)

			switch {
			case tc.queryErr:
				mock.ExpectQuery(selectQueryStoreState).WillReturnError(errors.New("permission denied"))
			case tc.noRows:
				mock.ExpectQuery(selectQueryStoreState).WillReturnRows(sqlmock.NewRows(queryStoreStateColumns))
			default:
				mockSelectQueryStoreState(mock, tc.state)
			}

			// Skipped collections must not surface as errors, so the collector stays healthy.
			require.NoError(t, c.collect(context.Background()))
			require.Equal(t, 0, testutil.CollectAndCount(c.executionsMetric))
			require.Equal(t, 0, testutil.CollectAndCount(c.errorsMetric))
			require.Equal(t, 0, testutil.CollectAndCount(c.durationMetric))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func queryMetricsArgs(extra ...any) []driver.Value {
	args := []driver.Value{sql.Named("limit", 50), sql.Named("lookback_window", 3600), sql.Named("exclude_current_user", false), sql.Named("collector_marker", QueryMarker)}
	for _, a := range extra {
		args = append(args, a)
	}
	return args
}

func TestQueryMetrics_ReadsConnectedReplicaRole(t *testing.T) {
	defer goleak.VerifyNone(t)

	testCases := []struct {
		name string
		// expectPreflight mocks the queries that run before the metrics query
		// on every collection.
		expectPreflight func(mock sqlmock.Sqlmock)
		query           string
		args            []driver.Value
		planCache       bool
	}{
		{
			name: "primary with replica roles reads primary rows only",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_WRITE", true)
			},
			query: selectRoleQueryMetrics,
			args:  queryMetricsArgs(sql.Named("role_type", 1)),
		},
		{
			name: "primary without replica roles reads every row",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_WRITE", false)
			},
			query: selectQueryMetrics,
			args:  queryMetricsArgs(),
		},
		{
			name: "general purpose geo-secondary reads geo-secondary rows only",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_CAPTURE_SECONDARY", true)
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "GeneralPurpose", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			query: selectRoleQueryMetrics,
			args:  queryMetricsArgs(sql.Named("role_type", 3)),
		},
		{
			name: "business critical high-availability read replica reads secondary rows only",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_CAPTURE_SECONDARY", true)
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "BusinessCritical", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 0)
			},
			query: selectRoleQueryMetrics,
			args:  queryMetricsArgs(sql.Named("role_type", 2)),
		},
		{
			name: "primary without replica roles skips azure internal queries where marked",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithSupport(mock, "READ_WRITE", false, true)
			},
			query: selectQueryMetricsExcludingCloudDBInternal,
			args:  queryMetricsArgs(),
		},
		{
			name: "primary with replica roles skips azure internal queries where marked",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithSupport(mock, "READ_WRITE", true, true)
			},
			query: selectRoleQueryMetricsExcludingCloudDBInternal,
			args:  queryMetricsArgs(sql.Named("role_type", 1)),
		},
		{
			name: "azure geo-secondary skips azure internal queries where marked",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithSupport(mock, "READ_CAPTURE_SECONDARY", true, true)
				mockReplicaProperties(mock, azureSQLDatabaseEngineEdition, "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			query: selectRoleQueryMetricsExcludingCloudDBInternal,
			args:  queryMetricsArgs(sql.Named("role_type", 3)),
		},
		{
			name: "read-only secondary replica reads its plan cache",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
			},
			query:     selectPlanCacheQueryMetrics,
			args:      queryMetricsArgs(sql.Named("database_ids", ",5,")),
			planCache: true,
		},
		{
			name: "secondary capturing to Query Store outside azure sql database reads its plan cache",
			expectPreflight: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_CAPTURE_SECONDARY", true)
				mockReplicaProperties(mock, 3, "READ_ONLY")
			},
			query:     selectPlanCacheQueryMetrics,
			args:      queryMetricsArgs(sql.Named("database_ids", ",5,")),
			planCache: true,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			c, err := NewQueryMetrics(QueryMetricsArguments{
				DB:              db,
				Registry:        prometheus.NewRegistry(),
				CollectInterval: time.Minute,
				Limit:           50,
				Lookback:        time.Hour,
				Logger:          util.TestAlloyLogger(t).Slog(),
			})
			require.NoError(t, err)

			rows := mockQueryMetricsRows
			if tc.planCache {
				rows = mockPlanCacheMetricsRows
			}
			tc.expectPreflight(mock)
			mock.ExpectQuery(tc.query).WithArgs(tc.args...).WillReturnRows(rows(10, 2, 5_000_000))
			tc.expectPreflight(mock)
			mock.ExpectQuery(tc.query).WithArgs(tc.args...).WillReturnRows(rows(14, 3, 8_500_000))

			require.NoError(t, c.collect(context.Background()))
			require.NoError(t, c.collect(context.Background()))
			require.Equal(t, 4.0, counterValue(t, c.executionsMetric))
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestQueryMetrics_ReplicaRoleSupportSelectsStatementOnEveryCollection(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        prometheus.NewRegistry(),
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	poll := func(supported bool, query string, args []driver.Value, executions int64) {
		t.Helper()
		mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_WRITE", supported)
		mock.ExpectQuery(query).WithArgs(args...).WillReturnRows(mockQueryMetricsRows(executions, 0, 0))
		require.NoError(t, c.collect(context.Background()))
	}

	// Without replica role support, every runtime_stats row is read.
	poll(false, selectQueryMetrics, queryMetricsArgs(), 10)
	poll(false, selectQueryMetrics, queryMetricsArgs(), 14)
	require.Equal(t, 4.0, counterValue(t, c.executionsMetric))

	// The connection moves to a server that records replica roles, e.g. after a
	// failover during a rolling upgrade: the next collection reads only the
	// primary's rows. Their lower total re-baselines the series rather than
	// decreasing the counter.
	primaryArgs := queryMetricsArgs(sql.Named("role_type", replicaRolePrimary))
	poll(true, selectRoleQueryMetrics, primaryArgs, 8)
	require.Equal(t, 4.0, counterValue(t, c.executionsMetric))

	poll(true, selectRoleQueryMetrics, primaryArgs, 11)
	require.Equal(t, 7.0, counterValue(t, c.executionsMetric))

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQueryMetrics_FailoverToPrimaryRebaselines(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        prometheus.NewRegistry(),
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	pollGeoSecondary := func(executions, errorExecutions int64, durationMicroseconds float64) {
		t.Helper()
		mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_CAPTURE_SECONDARY", true)
		mockReplicaProperties(mock, azureSQLDatabaseEngineEdition, "READ_ONLY")
		mockGeoSecondaryLinks(mock, 1)
		mock.ExpectQuery(selectRoleQueryMetrics).
			WithArgs(queryMetricsArgs(sql.Named("role_type", replicaRoleGeoSecondary))...).
			WillReturnRows(mockQueryMetricsRows(executions, errorExecutions, durationMicroseconds))
		require.NoError(t, c.collect(context.Background()))
	}
	pollPrimary := func(executions, errorExecutions int64, durationMicroseconds float64) {
		t.Helper()
		mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_WRITE", true)
		mock.ExpectQuery(selectRoleQueryMetrics).
			WithArgs(queryMetricsArgs(sql.Named("role_type", replicaRolePrimary))...).
			WillReturnRows(mockQueryMetricsRows(executions, errorExecutions, durationMicroseconds))
		require.NoError(t, c.collect(context.Background()))
	}

	pollGeoSecondary(100, 1, 50_000_000)
	pollGeoSecondary(105, 2, 52_000_000)
	require.Equal(t, 5.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 1.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 2.0, counterValue(t, c.durationMetric), 1e-9)

	// A geo-failover makes the connected database the primary. The primary
	// role's totals are higher, but they include executions the previous
	// primary ran, so the series re-baselines instead of adding the difference.
	pollPrimary(10_000, 40, 9_000_000_000)
	require.Equal(t, 5.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 1.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 2.0, counterValue(t, c.durationMetric), 1e-9)

	// Growth after the failover is measured from the new baseline.
	pollPrimary(10_012, 41, 9_006_000_000)
	require.Equal(t, 17.0, counterValue(t, c.executionsMetric))
	require.Equal(t, 2.0, counterValue(t, c.errorsMetric))
	require.InDelta(t, 8.0, counterValue(t, c.durationMetric), 1e-9)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestQueryMetrics_LogsSourceWhenItChanges(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	var logs bytes.Buffer
	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        prometheus.NewRegistry(),
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          slog.New(slog.NewTextHandler(&logs, nil)),
	})
	require.NoError(t, err)

	for range 2 {
		mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_CAPTURE_SECONDARY", true)
		mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "GeneralPurpose", "READ_ONLY")
		mockGeoSecondaryLinks(mock, 1)
		mock.ExpectQuery(selectRoleQueryMetrics).
			WithArgs(queryMetricsArgs(sql.Named("role_type", replicaRoleGeoSecondary))...).
			WillReturnRows(mockQueryMetricsRows(10, 0, 0))
		require.NoError(t, c.collect(context.Background()))
	}
	mockSelectQueryStoreStateWithReplicaRoles(mock, "READ_WRITE", true)
	mock.ExpectQuery(selectRoleQueryMetrics).
		WithArgs(queryMetricsArgs(sql.Named("role_type", replicaRolePrimary))...).
		WillReturnRows(mockQueryMetricsRows(10, 0, 0))
	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	var sourceLogs []string
	for line := range strings.Lines(logs.String()) {
		if strings.Contains(line, `msg="query metrics source changed"`) {
			sourceLogs = append(sourceLogs, line)
		}
	}
	require.Len(t, sourceLogs, 2)
	require.Contains(t, sourceLogs[0], "source=query_store_secondary role_type=3")
	require.Contains(t, sourceLogs[1], "source=query_store_primary role_type=1")
}

func TestQueryMetrics_DiscoveryLogsSourceAgainForARelistedDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	var logs bytes.Buffer
	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:                db,
		Registry:          prometheus.NewRegistry(),
		CollectInterval:   time.Minute,
		Limit:             50,
		Lookback:          time.Hour,
		DiscoverDatabases: true,
		Logger:            slog.New(slog.NewTextHandler(&logs, nil)),
	})
	require.NoError(t, err)

	collectDatabaseA := func() {
		t.Helper()
		expectListDatabases(mock, "db_a")
		expectUseDatabase(mock, "db_a")
		expectDatabaseQueryStoreState(mock, "db_a", "READ_WRITE")
		mock.ExpectQuery(selectQueryMetrics).WithArgs(queryMetricsArgs()...).
			WillReturnRows(mockQueryMetricsRows(10, 0, 0))
		require.NoError(t, c.collect(t.Context()))
	}

	collectDatabaseA()
	collectDatabaseA()
	// db_a drops out of the listing, for example while the login has no
	// access to it, then comes back.
	expectListDatabases(mock)
	require.NoError(t, c.collect(t.Context()))
	require.Empty(t, c.lastOrigins)
	collectDatabaseA()
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, 2, strings.Count(logs.String(), `msg="query metrics source changed" collector=query_metrics source=query_store_primary role_type=1 database=db_a`))
}

func TestQueryMetrics_StartRegistersAndStopUnregisters(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	reg := prometheus.NewRegistry()
	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        reg,
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(selectQueryMetrics).
		WithArgs(sql.Named("limit", 50), sql.Named("lookback_window", 3600), sql.Named("exclude_current_user", false), sql.Named("collector_marker", QueryMarker)).
		WillReturnRows(mockQueryMetricsRows(10, 2, 5_000_000))

	require.NoError(t, c.Start(context.Background()))

	require.Eventually(t, func() bool {
		n, err := testutil.GatherAndCount(reg, "database_observability_query_executions_total")
		return err == nil && n == 1
	}, 5*time.Second, 20*time.Millisecond)
	require.False(t, c.Stopped())

	c.Stop()
	require.True(t, c.Stopped())

	for _, metricName := range []string{
		"database_observability_query_executions_total",
		"database_observability_query_errors_total",
		"database_observability_query_duration_seconds_total",
	} {
		n, err := testutil.GatherAndCount(reg, metricName)
		require.NoError(t, err)
		require.Equal(t, 0, n, "expected %s to be unregistered after Stop", metricName)
	}

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSelectTopQueryMetrics(t *testing.T) {
	source := func(database, queryHash string, rankDuration float64) queryMetricSource {
		return queryMetricSource{database: database, queryHash: queryHash, rankDuration: rankDuration}
	}

	tests := []struct {
		name     string
		sources  []queryMetricSource
		limit    int
		expected []queryMetricSource
	}{
		{
			name:     "keeps the highest ranked queries across databases",
			sources:  []queryMetricSource{source("db_a", "1", 10), source("db_b", "2", 30), source("db_a", "3", 20)},
			limit:    2,
			expected: []queryMetricSource{source("db_b", "2", 30), source("db_a", "3", 20)},
		},
		{
			name:     "breaks ties by database, then query_hash",
			sources:  []queryMetricSource{source("db_b", "1", 5), source("db_a", "2", 5), source("db_a", "1", 5)},
			limit:    2,
			expected: []queryMetricSource{source("db_a", "1", 5), source("db_a", "2", 5)},
		},
		{
			name:     "keeps every query under the limit",
			sources:  []queryMetricSource{source("db_a", "1", 1)},
			limit:    50,
			expected: []queryMetricSource{source("db_a", "1", 1)},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.expected, selectTopQueryMetrics(tt.sources, tt.limit))
		})
	}
}

func TestQueryMetrics_DiscoveryAppliesTheLimitToTheServer(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:                db,
		Registry:          prometheus.NewRegistry(),
		CollectInterval:   time.Minute,
		Limit:             1,
		Lookback:          time.Hour,
		DiscoverDatabases: true,
		Logger:            util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	args := []driver.Value{sql.Named("limit", 1), sql.Named("lookback_window", 3600), sql.Named("exclude_current_user", false), sql.Named("collector_marker", QueryMarker)}
	expectListDatabases(mock, "db_a", "db_b")
	expectUseDatabase(mock, "db_a")
	expectDatabaseQueryStoreState(mock, "db_a", "READ_WRITE")
	mock.ExpectQuery(selectQueryMetrics).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows(queryMetricsColumns).AddRow(queryHashBytes, 10, 0, 90_000_000, 10_000_000))
	expectUseDatabase(mock, "db_b")
	expectDatabaseQueryStoreState(mock, "db_b", "READ_WRITE")
	mock.ExpectQuery(selectQueryMetrics).WithArgs(args...).
		WillReturnRows(sqlmock.NewRows(queryMetricsColumns).AddRow(queryHashBytes, 5, 0, 30_000_000, 20_000_000))

	require.NoError(t, c.collect(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())

	// db_b's query ran longer within the lookback window, so it takes the only
	// slot even though db_a's query has the larger total duration.
	require.Equal(t, map[string][]string{"db_b": {testHash}}, c.Tracker().GetTrackedQueries())
	require.Equal(t, 1, testutil.CollectAndCount(c.executionsMetric))
}

func TestQueryMetrics_DiscoveryReadsThePlanCacheOnceForEveryDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	otherHashBytes := []byte{0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff}

	testCases := []struct {
		name string
		// expectPlanCache mocks the plan cache statement that runs once every
		// database has been visited.
		expectPlanCache func(mock sqlmock.Sqlmock, args []driver.Value)
		expectTracked   map[string][]string
	}{
		{
			name: "the limit applies across the plan cache and Query Store databases",
			expectPlanCache: func(mock sqlmock.Sqlmock, args []driver.Value) {
				mock.ExpectQuery(selectPlanCacheQueryMetrics).WithArgs(args...).
					WillReturnRows(sqlmock.NewRows(planCacheMetricsColumns).
						AddRow(5, queryHashBytes, 10, 0, 20_000_000, 20_000_000).
						AddRow(7, otherHashBytes, 10, 0, 10_000_000, 10_000_000))
			},
			// db_c's query ranks below db_a's plan cache query and db_b's
			// Query Store query, so it doesn't fit within the limit.
			expectTracked: map[string][]string{"db_a": {testHash}, "db_b": {testHash}},
		},
		{
			name: "a plan cache failure doesn't prevent tracking the Query Store databases",
			expectPlanCache: func(mock sqlmock.Sqlmock, args []driver.Value) {
				mock.ExpectQuery(selectPlanCacheQueryMetrics).WithArgs(args...).
					WillReturnError(errors.New("plan cache unavailable"))
			},
			expectTracked: map[string][]string{"db_b": {testHash}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			c, err := NewQueryMetrics(QueryMetricsArguments{
				DB:                db,
				Registry:          prometheus.NewRegistry(),
				CollectInterval:   time.Minute,
				Limit:             2,
				Lookback:          time.Hour,
				DiscoverDatabases: true,
				Logger:            util.TestAlloyLogger(t).Slog(),
			})
			require.NoError(t, err)

			args := []driver.Value{sql.Named("limit", 2), sql.Named("lookback_window", 3600), sql.Named("exclude_current_user", false), sql.Named("collector_marker", QueryMarker)}
			expectListDatabases(mock, "db_a", "db_b", "db_c")
			expectUseDatabase(mock, "db_a")
			expectDatabaseQueryStoreStateRow(mock, "db_a", 5, "READ_ONLY", queryStoreReadonlyReasonSecondary)
			expectUseDatabase(mock, "db_b")
			expectDatabaseQueryStoreStateWithID(mock, "db_b", 6, "READ_WRITE")
			mock.ExpectQuery(selectQueryMetrics).WithArgs(args...).
				WillReturnRows(sqlmock.NewRows(queryMetricsColumns).AddRow(queryHashBytes, 5, 0, 15_000_000, 15_000_000))
			expectUseDatabase(mock, "db_c")
			expectDatabaseQueryStoreStateRow(mock, "db_c", 7, "READ_ONLY", queryStoreReadonlyReasonSecondary)
			tc.expectPlanCache(mock, append(args, sql.Named("database_ids", ",5,7,")))

			require.NoError(t, c.collect(t.Context()))
			require.NoError(t, mock.ExpectationsWereMet())
			require.Equal(t, tc.expectTracked, c.Tracker().GetTrackedQueries())
		})
	}
}

func TestQueryMetrics_PlanCacheFailureWithoutDiscoveryLeavesStateUntouched(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	c, err := NewQueryMetrics(QueryMetricsArguments{
		DB:              db,
		Registry:        prometheus.NewRegistry(),
		CollectInterval: time.Minute,
		Limit:           50,
		Lookback:        time.Hour,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)

	now := time.Now()
	c.state.now = func() time.Time { return now }
	args := queryMetricsArgs(sql.Named("database_ids", ",5,"))

	mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
	mock.ExpectQuery(selectPlanCacheQueryMetrics).WithArgs(args...).WillReturnRows(mockPlanCacheMetricsRows(10, 0, 5_000_000))
	require.NoError(t, c.collect(t.Context()))

	// Past the TTL, an update would prune the query.
	now = now.Add(2 * time.Hour)
	mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
	mock.ExpectQuery(selectPlanCacheQueryMetrics).WithArgs(args...).WillReturnError(errors.New("plan cache unavailable"))
	require.ErrorContains(t, c.collect(t.Context()), "failed to query plan cache metrics")
	require.NoError(t, mock.ExpectationsWereMet())

	require.Equal(t, map[string][]string{testDatabase: {testHash}}, c.Tracker().GetTrackedQueries())
}

func TestQueryMetrics_DiscoveryPrunesWhenNoDatabaseIsReadable(t *testing.T) {
	defer goleak.VerifyNone(t)

	testCases := []struct {
		name string
		// expectCollect mocks the collection that runs after the TTL has
		// elapsed.
		expectCollect    func(mock sqlmock.Sqlmock)
		expectErr        bool
		expectTracked    map[string][]string
		expectAccessible map[string]struct{}
	}{
		{
			name: "every listed database is unreadable",
			expectCollect: func(mock sqlmock.Sqlmock) {
				expectListDatabases(mock, "db_a")
				expectUseDatabase(mock, "db_a")
				expectDatabaseQueryStoreState(mock, "db_a", "OFF")
			},
			expectTracked:    map[string][]string{},
			expectAccessible: map[string]struct{}{"db_a": {}},
		},
		{
			name: "no database is listed",
			expectCollect: func(mock sqlmock.Sqlmock) {
				expectListDatabases(mock)
			},
			expectTracked:    map[string][]string{},
			expectAccessible: map[string]struct{}{},
		},
		{
			name: "listing databases fails",
			expectCollect: func(mock sqlmock.Sqlmock) {
				mock.ExpectQuery(fmt.Sprintf(selectDatabasesTemplate, databasesExclusionClause)).
					WillReturnError(errors.New("connection reset"))
			},
			expectErr:     true,
			expectTracked: map[string][]string{"db_a": {testHash}},
			// The last known set is kept.
			expectAccessible: map[string]struct{}{"db_a": {}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			c, err := NewQueryMetrics(QueryMetricsArguments{
				DB:                db,
				Registry:          prometheus.NewRegistry(),
				CollectInterval:   time.Minute,
				Limit:             50,
				Lookback:          time.Hour,
				DiscoverDatabases: true,
				Logger:            util.TestAlloyLogger(t).Slog(),
			})
			require.NoError(t, err)

			now := time.Now()
			c.state.now = func() time.Time { return now }

			expectListDatabases(mock, "db_a")
			expectUseDatabase(mock, "db_a")
			expectDatabaseQueryStoreState(mock, "db_a", "READ_WRITE")
			mock.ExpectQuery(selectQueryMetrics).WithArgs(queryMetricsArgs()...).
				WillReturnRows(mockQueryMetricsRows(10, 0, 5_000_000))
			require.Empty(t, c.Tracker().AccessibleDatabases())
			require.NoError(t, c.collect(t.Context()))
			require.Equal(t, map[string][]string{"db_a": {testHash}}, c.Tracker().GetTrackedQueries())
			require.Equal(t, map[string]struct{}{"db_a": {}}, c.Tracker().AccessibleDatabases())

			now = now.Add(2 * time.Hour)
			tc.expectCollect(mock)
			if tc.expectErr {
				require.Error(t, c.collect(t.Context()))
			} else {
				require.NoError(t, c.collect(t.Context()))
			}
			require.NoError(t, mock.ExpectationsWereMet())

			require.Equal(t, tc.expectTracked, c.Tracker().GetTrackedQueries())
			require.Equal(t, tc.expectAccessible, c.Tracker().AccessibleDatabases())
			require.Equal(t, len(tc.expectTracked), testutil.CollectAndCount(c.executionsMetric))
			require.Equal(t, len(tc.expectTracked), testutil.CollectAndCount(c.errorsMetric))
			require.Equal(t, len(tc.expectTracked), testutil.CollectAndCount(c.durationMetric))
		})
	}
}

func TestFormatQueryHash(t *testing.T) {
	t.Parallel()

	hash, err := formatQueryHash(queryHashBytes)
	require.NoError(t, err)
	require.Equal(t, testHash, hash)

	_, err = formatQueryHash([]byte{0x00, 0x11})
	require.Error(t, err)
}
