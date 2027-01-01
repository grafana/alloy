package collector

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"fmt"
	"log/slog"
	"strings"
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

// decodedExplainPlanPayload extracts and base64-decodes the explain_plan_output
// field's raw JSON from a log line.
func decodedExplainPlanPayload(t *testing.T, line string) string {
	t.Helper()
	_, rest, ok := strings.Cut(line, `explain_plan_output="`)
	require.True(t, ok, "line missing explain_plan_output field: %s", line)
	encoded := strings.TrimSuffix(rest, `"`)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	return string(decoded)
}

func mockExplainPlanRows(rows ...[]driver.Value) *sqlmock.Rows {
	r := sqlmock.NewRows([]string{"query_hash", "query_plan"})
	for _, row := range rows {
		r.AddRow(row...)
	}
	return r
}

// expectExplainPlans sets up the two queries one collect cycle runs: the
// Query Store state preflight and the hash-to-plan resolution query.
func expectExplainPlans(t *testing.T, mock sqlmock.Sqlmock, hashes []string, rows ...[]driver.Value) {
	t.Helper()

	query, args, err := buildExplainPlansStatement(hashes, false)
	require.NoError(t, err)

	mockSelectQueryStoreState(mock, "READ_WRITE")
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(mockExplainPlanRows(rows...))
}

const simplePlanXML = `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan">
  <BatchSequence><Batch><Statements><StmtSimple><QueryPlan>
    <RelOp PhysicalOp="Table Scan" LogicalOp="Table Scan" EstimateRows="10" EstimatedTotalSubtreeCost="0.1">
      <TableScan><Object Database="[MyDb]" Schema="[dbo]" Table="[Orders]" /></TableScan>
    </RelOp>
  </QueryPlan></StmtSimple></Statements></Batch></BatchSequence>
</ShowPlanXML>`

// planXMLWithCost returns simplePlanXML with a different EstimateRows/cost so
// tests can assert the emission gate ignores exactly those two fields.
func planXMLWithEstimate(rows string, cost string) string {
	return fmt.Sprintf(`<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan">
  <BatchSequence><Batch><Statements><StmtSimple><QueryPlan>
    <RelOp PhysicalOp="Table Scan" LogicalOp="Table Scan" EstimateRows="%s" EstimatedTotalSubtreeCost="%s">
      <TableScan><Object Database="[MyDb]" Schema="[dbo]" Table="[Orders]" /></TableScan>
    </RelOp>
  </QueryPlan></StmtSimple></Statements></Batch></BatchSequence>
</ShowPlanXML>`, rows, cost)
}

func newExplainPlansForTest(t *testing.T, db *sql.DB, entryHandler loki.EntryHandler, tracker QueryTracker) *ExplainPlans {
	t.Helper()

	c, err := NewExplainPlans(ExplainPlansArguments{
		DB:              db,
		CollectInterval: time.Minute,
		Tracker:         tracker,
		EntryHandler:    entryHandler,
		Logger:          util.TestAlloyLogger(t).Slog(),
	})
	require.NoError(t, err)
	return c
}

func TestExplainPlans_NoTrackerIsNoOp(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, nil)

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestExplainPlans_EmptyTrackerEmitsNothing(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, fakeTracker{hashes: map[string][]string{}})

	mockSelectQueryStoreState(mock, "READ_WRITE")

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestExplainPlans_SkipsWhenQueryStoreUnavailable(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, trackerFor(testHash))

	mockSelectQueryStoreState(mock, "OFF")

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.Empty(t, lokiClient.Received())
}

func TestExplainPlans_EmitsOnFirstSighting(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, trackerFor(testHash))

	expectExplainPlans(t, mock, []string{testHash}, []driver.Value{queryHashBytes, simplePlanXML})

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
	entries := lokiClient.Received()
	require.Equal(t, model.LabelSet{"op": database_observability.OP_EXPLAIN_PLAN_OUTPUT}, entries[0].Labels)
	require.Contains(t, entries[0].Line, `database="books_store"`)
	require.Contains(t, entries[0].Line, `query_hash="0011223344556677"`)

	payload := decodedExplainPlanPayload(t, entries[0].Line)
	require.Contains(t, payload, `"processingResult":"success"`)
	require.Contains(t, payload, `"operation":"Table Scan"`)
}

func TestExplainPlans_DiscoveryReadsEachDatabase(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	var logs bytes.Buffer
	c, err := NewExplainPlans(ExplainPlansArguments{
		DB:                db,
		CollectInterval:   time.Minute,
		Tracker:           fakeTracker{hashes: map[string][]string{"db_a": {testHash}, "db_b": {testHash}}},
		DiscoverDatabases: true,
		EntryHandler:      lokiClient,
		Logger:            slog.New(slog.NewTextHandler(&logs, nil)),
	})
	require.NoError(t, err)

	query, args, err := buildExplainPlansStatement([]string{testHash}, false)
	require.NoError(t, err)
	// db_c has no tracked queries, so it isn't switched to or inspected.
	expectListDatabases(mock, "db_a", "db_b", "db_c")
	for _, database := range []string{"db_a", "db_b"} {
		expectUseDatabase(mock, database)
		expectDatabaseQueryStoreState(mock, database, "READ_WRITE")
		mock.ExpectQuery(query).WithArgs(namedArgs(args)...).RowsWillBeClosed().
			WillReturnRows(mockExplainPlanRows([]driver.Value{queryHashBytes, simplePlanXML}))
	}

	require.NoError(t, c.collect(t.Context()))
	require.NoError(t, mock.ExpectationsWereMet())
	require.NotContains(t, logs.String(), "db_c")

	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	entries := lokiClient.Received()
	require.Contains(t, entries[0].Line, `database="db_a" query_hash="0011223344556677"`)
	require.Contains(t, entries[1].Line, `database="db_b" query_hash="0011223344556677"`)
}

func TestExplainPlans_ReadsPlanCacheOnReadOnlyReplica(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	const uncachedHash = "aabbccddeeff0011"
	hashes := []string{testHash, uncachedHash}
	c := newExplainPlansForTest(t, db, lokiClient, trackerFor(hashes...))

	query, args, err := buildPlanCacheExplainPlansStatement(hashes, false)
	require.NoError(t, err)
	mockSelectQueryStoreStateWithReason(mock, "READ_ONLY", queryStoreReadonlyReasonSecondary)
	mock.ExpectQuery(query).
		WithArgs(namedArgs(args)...).
		RowsWillBeClosed().
		WillReturnRows(mockExplainPlanRows([]driver.Value{queryHashBytes, simplePlanXML}))

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 2 }, 5*time.Second, 20*time.Millisecond)
	payloads := map[string]string{}
	for _, entry := range lokiClient.Received() {
		for _, hash := range []string{testHash, uncachedHash} {
			if strings.Contains(entry.Line, `query_hash="`+hash+`"`) {
				payloads[hash] = decodedExplainPlanPayload(t, entry.Line)
			}
		}
	}
	require.Contains(t, payloads[testHash], `"processingResult":"success"`)
	require.Contains(t, payloads[uncachedHash], `"processingResultReason":"no cached plan for this query in the plan cache"`)
}

func TestExplainPlans_SkipsTrackedHashWithNoPlanYet(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, trackerFor(testHash))

	// No rows returned: Query Store has no captured plan yet for this hash.
	expectExplainPlans(t, mock, []string{testHash})

	require.NoError(t, c.collect(context.Background()))
	require.NoError(t, mock.ExpectationsWereMet())

	require.Eventually(t, func() bool { return len(lokiClient.Received()) == 1 }, 5*time.Second, 20*time.Millisecond)
	payload := decodedExplainPlanPayload(t, lokiClient.Received()[0].Line)
	require.Contains(t, payload, `"processingResult":"skipped"`)
}

func TestExplainPlans_EmissionGate(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	c := newExplainPlansForTest(t, db, lokiClient, trackerFor(testHash))

	base := time.Now()
	c.now = func() time.Time { return base }
	key := queryMetricsKey{database: testDatabase, queryHash: testHash}

	poll := func(planXML string) {
		t.Helper()
		expectExplainPlans(t, mock, []string{testHash}, []driver.Value{queryHashBytes, planXML})
		require.NoError(t, c.collect(context.Background()))
	}

	// First cycle: always emits.
	poll(simplePlanXML)
	require.Equal(t, base, c.lastEmittedAt[key])
	firstHash := c.lastEmittedHash[key]

	// Second cycle, moments later, same structural shape but different
	// EstimateRows/cost (optimizer jitter): must NOT emit, and the recorded
	// hash must be unchanged since the structural hash excludes those fields.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll(planXMLWithEstimate("999", "9.9"))
	require.Equal(t, base, c.lastEmittedAt[key], "jittered estimate must not trigger emission")
	require.Equal(t, firstHash, c.lastEmittedHash[key])

	// Third cycle, still within EmitInterval, but the plan is now genuinely
	// different (a different physical operator): must emit immediately,
	// regardless of EmitInterval not having elapsed.
	changedAt := base.Add(2 * time.Minute)
	c.now = func() time.Time { return changedAt }
	differentPlanXML := `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan">
	  <BatchSequence><Batch><Statements><StmtSimple><QueryPlan>
	    <RelOp PhysicalOp="Clustered Index Scan" LogicalOp="Clustered Index Scan" EstimateRows="10" EstimatedTotalSubtreeCost="0.1">
	      <IndexScan><Object Database="[MyDb]" Schema="[dbo]" Table="[Orders]" Index="[PK_Orders]" /></IndexScan>
	    </RelOp>
	  </QueryPlan></StmtSimple></Statements></Batch></BatchSequence>
	</ShowPlanXML>`
	poll(differentPlanXML)
	require.Equal(t, changedAt, c.lastEmittedAt[key], "a structurally different plan must emit immediately")
	require.NotEqual(t, firstHash, c.lastEmittedHash[key])

	// Fourth cycle: unchanged plan again, but EmitInterval has now elapsed
	// since the last emission - must emit a fresh copy for the UI.
	afterInterval := changedAt.Add(database_observability.EmitInterval + time.Minute)
	c.now = func() time.Time { return afterInterval }
	poll(differentPlanXML)
	require.Equal(t, afterInterval, c.lastEmittedAt[key], "unchanged plan past EmitInterval must still refresh")

	require.NoError(t, mock.ExpectationsWereMet())
	lokiClient.Stop()
	require.Len(t, lokiClient.Received(), 3)
}

// TestRedactNativeShowPlanXML verifies that literal predicate values embedded in
// ScalarString attributes (e.g. "[dbo].[Orders].[Total]&gt;(100)") are redacted
// in place for the native-plan debug log line while preserving everything else
// in the raw XML.
func TestRedactNativeShowPlanXML(t *testing.T) {
	planXML := loadShowPlanFixture(t, "compute_scalar_with_filter")
	require.Contains(t, string(planXML), `ScalarString="[dbo].[Orders].[Total]&gt;(100)"`,
		"fixture must still carry the literal this test guards against leaking")

	redacted := redactNativeShowPlanXML(planXML)
	require.NotContains(t, string(redacted), "100")
	require.Contains(t, string(redacted), `ScalarString="[dbo].[Orders].[Total]&gt;(?)"`)

	// Structure and non-literal attributes outside the redacted attribute
	// values must survive untouched - this is a surgical edit, not a
	// remarshal.
	require.Contains(t, string(redacted), `PhysicalOp="Table Scan"`)
	require.Contains(t, string(redacted), `Table="[Orders]"`)
}

func TestExplainPlans_PrunesStaleKeys(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	tracker := fakeTracker{hashes: map[string][]string{testDatabase: {testHash}}}
	c := newExplainPlansForTest(t, db, lokiClient, tracker)

	expectExplainPlans(t, mock, []string{testHash}, []driver.Value{queryHashBytes, simplePlanXML})
	require.NoError(t, c.collect(context.Background()))

	key := queryMetricsKey{database: testDatabase, queryHash: testHash}
	require.Contains(t, c.lastEmittedAt, key)

	// The hash falls out of query_metrics's tracked set.
	tracker.hashes[testDatabase] = nil
	mockSelectQueryStoreState(mock, "READ_WRITE")
	require.NoError(t, c.collect(context.Background()))

	require.NotContains(t, c.lastEmittedAt, key)
	require.NotContains(t, c.lastEmittedHash, key)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestExplainPlans_ThrottlesParseErrorLogsToEmitInterval(t *testing.T) {
	defer goleak.VerifyNone(t)

	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(sqlmock.QueryMatcherEqual))
	require.NoError(t, err)
	defer db.Close()

	lokiClient := loki.NewCollectingHandler()
	defer lokiClient.Stop()

	var logBuf bytes.Buffer
	c, err := NewExplainPlans(ExplainPlansArguments{
		DB:              db,
		CollectInterval: time.Minute,
		Tracker:         trackerFor(testHash),
		EntryHandler:    lokiClient,
		Logger:          slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelError})),
	})
	require.NoError(t, err)

	base := time.Now()
	c.now = func() time.Time { return base }

	noStatementsXML := `<ShowPlanXML xmlns="http://schemas.microsoft.com/sqlserver/2004/07/showplan"><BatchSequence><Batch><Statements></Statements></Batch></BatchSequence></ShowPlanXML>`
	poll := func() {
		t.Helper()
		expectExplainPlans(t, mock, []string{testHash}, []driver.Value{queryHashBytes, noStatementsXML})
		require.NoError(t, c.collect(context.Background()))
	}

	// First cycle: emits skip entry and logs error once.
	poll()
	require.Equal(t, 1, strings.Count(logBuf.String(), `msg="failed to parse showplan xml"`))

	// Subsequent cycles within EmitInterval: neither re-logs nor re-emits.
	c.now = func() time.Time { return base.Add(time.Minute) }
	poll()
	c.now = func() time.Time { return base.Add(2 * time.Minute) }
	poll()
	require.Equal(t, 1, strings.Count(logBuf.String(), `msg="failed to parse showplan xml"`))

	// Once EmitInterval has elapsed: logs and emits again.
	c.now = func() time.Time { return base.Add(database_observability.EmitInterval + time.Minute) }
	poll()
	require.Equal(t, 2, strings.Count(logBuf.String(), `msg="failed to parse showplan xml"`))

	require.NoError(t, mock.ExpectationsWereMet())
	lokiClient.Stop()
	require.Len(t, lokiClient.Received(), 2)
}
