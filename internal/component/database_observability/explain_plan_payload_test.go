package database_observability

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const testPayloadFields = `schema="s" digest="d"`

func explainPlanOutputWithChildren(n int) *ExplainPlanOutput {
	root := ExplainPlanNode{Operation: ExplainPlanOutputOperationNestedLoopJoin}
	for i := 0; i < n; i++ {
		table := fmt.Sprintf("table_%d", i)
		condition := fmt.Sprintf("(t%d.id = t%d.parent_id) and (t%d.status in ('a','b','c'))", i, i+1, i)
		root.Children = append(root.Children, ExplainPlanNode{
			Operation: ExplainPlanOutputOperationTableScan,
			Details:   ExplainPlanNodeDetails{EstimatedRows: int64(i), TableName: &table, Condition: &condition},
		})
	}
	return &ExplainPlanOutput{
		Metadata: ExplainPlanMetadataInfo{
			QueryIdentifier:  "d",
			GeneratedAt:      "2026-01-01T00:00:00Z",
			ProcessingResult: ExplainProcessingResultSuccess,
		},
		Plan: root,
	}
}

func fieldValue(t *testing.T, line, field string) (string, bool) {
	t.Helper()
	_, rest, ok := strings.Cut(line, " "+field+`="`)
	if !ok {
		return "", false
	}
	return strings.TrimSuffix(rest, `"`), true
}

func decodePlain(t *testing.T, value string) ExplainPlanOutput {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(value)
	require.NoError(t, err)
	var out ExplainPlanOutput
	require.NoError(t, json.Unmarshal(raw, &out))
	return out
}

func TestBuildExplainPlanLogLine(t *testing.T) {
	t.Run("small plan is emitted uncompressed in the plain field only", func(t *testing.T) {
		output := explainPlanOutputWithChildren(2)

		line, err := BuildExplainPlanLogLine(testPayloadFields, output)
		require.NoError(t, err)

		require.True(t, strings.HasPrefix(line, testPayloadFields+` explain_plan_output="`), line)
		value, ok := fieldValue(t, line, ExplainPlanOutputField)
		require.True(t, ok)
		require.Equal(t, *output, decodePlain(t, value))
		require.NotContains(t, line, ExplainPlanOutputGzipField)
	})

	t.Run("plan too big uncompressed is gzipped into the gz field only and round-trips", func(t *testing.T) {
		output := explainPlanOutputWithChildren(3000)
		plainJSON, err := json.Marshal(output)
		require.NoError(t, err)
		require.Greater(t, len(plainJSON)*4/3, MaxExplainPlanLogLineBytes, "fixture must not fit uncompressed")

		line, err := BuildExplainPlanLogLine(testPayloadFields, output)
		require.NoError(t, err)

		require.LessOrEqual(t, len(line), MaxExplainPlanLogLineBytes)
		require.NotContains(t, line, " "+ExplainPlanOutputField+`="`)
		value, ok := fieldValue(t, line, ExplainPlanOutputGzipField)
		require.True(t, ok)
		compressed, err := base64.StdEncoding.DecodeString(value)
		require.NoError(t, err)
		r, err := gzip.NewReader(bytes.NewReader(compressed))
		require.NoError(t, err)
		decompressed, err := io.ReadAll(r)
		require.NoError(t, err)
		require.JSONEq(t, string(plainJSON), string(decompressed))
	})

	t.Run("plan too big even compressed is replaced by a skipped result that keeps the metadata", func(t *testing.T) {
		// Distinct random-looking conditions do not compress well.
		output := explainPlanOutputWithChildren(1)
		for i := 0; i < 20000; i++ {
			c := fmt.Sprintf("%x%x%x", i*2654435761, i*40503, i*i*97)
			output.Plan.Children = append(output.Plan.Children, ExplainPlanNode{
				Operation: ExplainPlanOutputOperationTableScan,
				Details:   ExplainPlanNodeDetails{Condition: &c},
			})
		}

		line, err := BuildExplainPlanLogLine(testPayloadFields, output)
		require.NoError(t, err)

		require.LessOrEqual(t, len(line), MaxExplainPlanLogLineBytes)
		require.NotContains(t, line, ExplainPlanOutputGzipField)
		value, ok := fieldValue(t, line, ExplainPlanOutputField)
		require.True(t, ok)
		got := decodePlain(t, value)
		require.Equal(t, ExplainProcessingResultSkipped, got.Metadata.ProcessingResult)
		require.Equal(t, ExplainPlanReasonTooLarge, got.Metadata.ProcessingResultReason)
		require.Equal(t, "d", got.Metadata.QueryIdentifier)
		require.Empty(t, got.Plan.Children)
	})
}
