package collector

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/util"
)

func TestCheckQueryStoreState(t *testing.T) {
	testCases := []struct {
		name   string
		expect func(mock sqlmock.Sqlmock)
		want   queryStoreTarget
		wantOK bool
	}{
		{
			name:   "read-write Query Store is read as the primary",
			expect: func(mock sqlmock.Sqlmock) { mockSelectQueryStoreState(mock, "READ_WRITE") },
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePrimary, roleType: replicaRolePrimary},
			wantOK: true,
		},
		{
			name: "primary carries the supported Query Store columns",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithSupport(mock, "READ_WRITE", true, true)
			},
			want: queryStoreTarget{
				database:                              testDatabase,
				databaseID:                            testDatabaseID,
				mode:                                  queryStoreModePrimary,
				roleType:                              replicaRolePrimary,
				replicaRolesSupported:                 true,
				cloudDBInternalQueriesColumnSupported: true,
			},
			wantOK: true,
		},
		{
			name: "secondary carries the supported Query Store columns",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithSupport(mock, "READ_CAPTURE_SECONDARY", true, true)
				mockReplicaProperties(mock, azureSQLDatabaseEngineEdition, "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			want: queryStoreTarget{
				database:                              testDatabase,
				databaseID:                            testDatabaseID,
				mode:                                  queryStoreModeSecondary,
				roleType:                              replicaRoleGeoSecondary,
				replicaRolesSupported:                 true,
				cloudDBInternalQueriesColumnSupported: true,
			},
			wantOK: true,
		},
		{
			name: "general purpose geo-secondary is read as the geo-secondary role",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "GeneralPurpose", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModeSecondary, roleType: replicaRoleGeoSecondary},
			wantOK: true,
		},
		{
			name: "service tier reported with a space is matched to its tier",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "General Purpose", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModeSecondary, roleType: replicaRoleGeoSecondary},
			wantOK: true,
		},
		{
			name: "general purpose read-only database without a geo link is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "GeneralPurpose", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 0)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "business critical read replica without a geo link is read as the secondary role",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "BusinessCritical", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 0)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModeSecondary, roleType: replicaRoleSecondary},
			wantOK: true,
		},
		{
			name: "premium geo-secondary is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Premium", "READ_ONLY")
				mockGeoSecondaryLinks(mock, 1)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "read-only database on an unknown tier is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "DataWarehouse", "READ_ONLY")
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "hyperscale high-availability replica of the primary is read as the secondary role",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Hyperscale", "READ_ONLY")
				mockHyperscaleReplicaRole(mock, 1, 0)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModeSecondary, roleType: replicaRoleSecondary},
			wantOK: true,
		},
		{
			name: "hyperscale geo-secondary is read as the geo-secondary role",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Hyperscale", "READ_ONLY")
				mockHyperscaleReplicaRole(mock, 2, nil)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModeSecondary, roleType: replicaRoleGeoSecondary},
			wantOK: true,
		},
		{
			name: "hyperscale high-availability replica of a geo-secondary is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Hyperscale", "READ_ONLY")
				mockHyperscaleReplicaRole(mock, 1, 2)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "hyperscale named replica is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Hyperscale", "READ_ONLY")
				mockHyperscaleReplicaRole(mock, 3, nil)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "hyperscale replica without a local replica row is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaPropertiesWithEdition(mock, azureSQLDatabaseEngineEdition, "Hyperscale", "READ_ONLY")
				mock.ExpectQuery(selectHyperscaleReplicaRole).WillReturnRows(sqlmock.NewRows([]string{"", ""}))
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "secondary outside azure sql database is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaProperties(mock, 3, "READ_ONLY")
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "secondary state on a writable database is skipped",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mockReplicaProperties(mock, azureSQLDatabaseEngineEdition, "READ_WRITE")
			},
		},
		{
			name: "replica role lookup error is skipped",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreState(mock, "READ_CAPTURE_SECONDARY")
				mock.ExpectQuery(selectDatabaseReplicaProperties).WillReturnError(errors.New("timeout"))
			},
		},
		{
			name: "read-only Query Store on a secondary replica is read from the plan cache",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
			},
			want:   queryStoreTarget{database: testDatabase, databaseID: testDatabaseID, mode: queryStoreModePlanCache},
			wantOK: true,
		},
		{
			name: "read-only Query Store for another reason is skipped",
			expect: func(mock sqlmock.Sqlmock) {
				mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", 65536)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
			require.NoError(t, err)
			defer db.Close()

			tc.expect(mock)
			got, ok := checkQueryStoreState(context.Background(), db, time.Second, util.TestAlloyLogger(t).Slog())
			require.Equal(t, tc.wantOK, ok)
			require.Equal(t, tc.want, got)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
