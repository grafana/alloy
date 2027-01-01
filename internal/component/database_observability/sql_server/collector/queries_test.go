package collector

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestQueryMarkers(t *testing.T) {
	// Keep this explicit list in sync with queries.go. Query builders are covered
	// below with representative inputs; this suite does not discover SQL automatically.
	for name, query := range map[string]string{
		"ping":                               PingQuery,
		"server info":                        SelectServerInfo,
		"original login":                     SelectOriginalLogin,
		"metrics":                            selectQueryMetrics,
		"metrics excluding clouddb internal": selectQueryMetricsExcludingCloudDBInternal,
		"role metrics":                       selectRoleQueryMetrics,
		"role metrics excluding clouddb internal": selectRoleQueryMetricsExcludingCloudDBInternal,
		"plan cache metrics":                      selectPlanCacheQueryMetrics,
		"query store state":                       selectQueryStoreState,
		"replica properties":                      selectDatabaseReplicaProperties,
		"geo secondary links":                     selectGeoSecondaryLinks,
		"hyperscale role":                         selectHyperscaleReplicaRole,
		"permissions":                             selectMyPermissionsQuery,
		"server permissions":                      selectMyServerPermissionsQuery,
		"query store rows":                        selectQueryStoreHasRowsQuery,
		"databases":                               fmt.Sprintf(selectDatabasesTemplate, "('master', 'model')"),
		"tables":                                  fmt.Sprintf(selectTablesTemplate, "('sys', 'INFORMATION_SCHEMA')"),
		"columns":                                 fmt.Sprintf(selectColumnsTemplate, "('table', 'quote''s table')"),
		"indexes":                                 fmt.Sprintf(selectIndexesTemplate, "('table', 'quote''s table')"),
		"foreign keys":                            fmt.Sprintf(selectForeignKeysTemplate, "('table', 'quote''s table')"),
		"use database":                            fmt.Sprintf(useDatabaseTemplate, "[SELECT odd]]name]"),
		"server configuration":                    selectServerConfiguration,
		"azure sql database server configuration": selectAzureSQLDatabaseServerConfiguration,
		"database max degree of parallelism":      selectDatabaseMaxDegreeOfParallelism,
		"server metrics":                          selectServerMetrics,
		"user sessions":                           selectUserSessions,
		"managed instance metrics":                selectManagedInstanceMetrics,
		"azure sql database resource metrics":     selectAzureSQLDatabaseResourceMetrics,
		"azure sql database user sessions":        selectAzureSQLDatabaseUserSessions,
		"azure sql database limits":               selectAzureSQLDatabaseLimits,
		"managed instance resource metrics":       selectManagedInstanceResourceMetrics,
		"database storage":                        selectDatabaseStorage,
		"volume storage":                          selectVolumeStorage,
		"performance counters":                    selectPerformanceCounters,
		"file io stats":                           selectFileIOStats,
		"tempdb space usage":                      selectTempdbSpaceUsage,
	} {
		t.Run(name, func(t *testing.T) { requireQueryMarker(t, query) })
	}
}

// OBJECT_NAME(...) in the filter or the ordering is evaluated against every row
// of the schema for each listed table name, which exceeded the query timeout on
// schemas with thousands of tables. The statements must filter on o.name.
func TestSchemaQueriesFilterOnObjectName(t *testing.T) {
	for name, template := range map[string]string{
		"columns":      selectColumnsTemplate,
		"indexes":      selectIndexesTemplate,
		"foreign keys": selectForeignKeysTemplate,
	} {
		t.Run(name, func(t *testing.T) {
			_, afterWhere, found := strings.Cut(template, "WHERE s.name = @p1 AND o.name IN %s")
			require.True(t, found)
			require.NotContains(t, afterWhere, "OBJECT_NAME(")
		})
	}
}

func TestQueryBuilderMarkers(t *testing.T) {
	for _, exclude := range []bool{false, true} {
		for _, hashes := range [][]string{{testHash}, {testHash, "aabbccddeeff0011"}} {
			for name, build := range map[string]func() (string, []any, error){
				"details":                         func() (string, []any, error) { return buildQueryTextStatement(hashes, exclude) },
				"plan cache details":              func() (string, []any, error) { return buildPlanCacheQueryTextStatement(hashes, exclude) },
				"plans":                           func() (string, []any, error) { return buildExplainPlansStatement(hashes, exclude) },
				"plan cache plans":                func() (string, []any, error) { return buildPlanCacheExplainPlansStatement(hashes, exclude) },
				"samples without user exclusions": func() (string, []any, error) { return buildQuerySamplesStatement(hashes, nil, nil, exclude) },
				"samples with user exclusions": func() (string, []any, error) {
					return buildQuerySamplesStatement(hashes, []string{"db-o11y", "quote's login"}, nil, exclude)
				},
				"samples with user inclusions and exclusions": func() (string, []any, error) {
					return buildQuerySamplesStatement(hashes, []string{"db-o11y"}, []string{"app_user"}, exclude)
				},
				"samples of several databases": func() (string, []any, error) {
					return buildDatabasesQuerySamplesStatement([]string{"db_a", "quote's db"}, hashes, []string{"db-o11y"}, nil, exclude)
				},
			} {
				t.Run(fmt.Sprintf("%s/exclude=%t/hashes=%d", name, exclude, len(hashes)), func(t *testing.T) {
					query, _, err := build()
					require.NoError(t, err)
					requireQueryMarker(t, query)
				})
			}
		}
	}
}

// requireQueryMarker checks that each query contains exactly one QueryMarker
// immediately after a SELECT or USE.
func requireQueryMarker(t *testing.T, query string) {
	t.Helper()

	require.Equal(t, 1, strings.Count(query, QueryMarker), "collector query marker must appear exactly once")

	beforeMarker, _, found := strings.Cut(query, QueryMarker)
	require.True(t, found, "missing collector query marker")

	fields := strings.Fields(beforeMarker)
	require.NotEmpty(t, fields, "collector query marker must follow SELECT or USE")

	command := fields[len(fields)-1]
	require.True(t, strings.EqualFold(command, "SELECT") || strings.EqualFold(command, "USE"), "collector query marker must follow SELECT or USE")
}
