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

const testPayloadFields = `schema="s" table="t"`

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func gunzipField(t *testing.T, value string) string {
	t.Helper()
	compressed, err := base64.StdEncoding.DecodeString(value)
	require.NoError(t, err)
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	out, err := io.ReadAll(r)
	require.NoError(t, err)
	return string(out)
}

func fieldValue(line, field string) (string, bool) {
	_, rest, ok := strings.Cut(line, " "+field+`="`)
	if !ok {
		return "", false
	}
	value, _, _ := strings.Cut(rest, `"`)
	return value, true
}

// bigPayload is a payload whose base64 alone exceeds the line budget but which
// compresses to almost nothing.
func bigPayload() string { return strings.Repeat("a", MaxPayloadLogLineBytes) }

func TestBuildPayloadLogLine(t *testing.T) {
	t.Run("a line within the budget is written with every payload under its own name, unchanged", func(t *testing.T) {
		line, err := BuildPayloadLogLine(testPayloadFields,
			Base64Payload{Field: "create_statement", Encoded: b64("CREATE TABLE t (id int)")},
			Base64Payload{Field: "table_spec", Encoded: b64(`{"columns":[]}`)},
		)
		require.NoError(t, err)

		require.Equal(t, `schema="s" table="t" create_statement="`+b64("CREATE TABLE t (id int)")+`" table_spec="`+b64(`{"columns":[]}`)+`"`, line)
	})

	t.Run("a line over the budget gzips every payload into a _gz field and drops the plain ones", func(t *testing.T) {
		ddl := "CREATE TABLE t (id int)"
		line, err := BuildPayloadLogLine(testPayloadFields,
			Base64Payload{Field: "create_statement", Encoded: b64(ddl)},
			Base64Payload{Field: "table_spec", Encoded: b64(bigPayload())},
		)
		require.NoError(t, err)

		require.True(t, strings.HasPrefix(line, testPayloadFields+` create_statement_gz="`), line)
		require.LessOrEqual(t, len(line), MaxPayloadLogLineBytes)
		require.NotContains(t, line, ` create_statement="`)
		require.NotContains(t, line, ` table_spec="`)
		ddlValue, ok := fieldValue(line, "create_statement_gz")
		require.True(t, ok)
		require.Equal(t, ddl, gunzipField(t, ddlValue))
		specValue, ok := fieldValue(line, "table_spec_gz")
		require.True(t, ok)
		require.Equal(t, bigPayload(), gunzipField(t, specValue))
	})

	t.Run("a line of exactly the budget stays plain and one byte more is gzipped", func(t *testing.T) {
		encoded := b64(strings.Repeat("a", 3*1000)) // 4000 base64 bytes
		atBudget := strings.Repeat("x", MaxPayloadLogLineBytes-payloadFieldSize("p", len(encoded)))

		line, err := BuildPayloadLogLine(atBudget, Base64Payload{Field: "p", Encoded: encoded})
		require.NoError(t, err)
		require.Len(t, line, MaxPayloadLogLineBytes)
		require.Contains(t, line, ` p="`)

		line, err = BuildPayloadLogLine(atBudget+"x", Base64Payload{Field: "p", Encoded: encoded})
		require.NoError(t, err)
		require.Contains(t, line, ` p_gz="`)
		require.NotContains(t, line, ` p="`)
	})

	t.Run("an empty payload stays under its own name when another is gzipped", func(t *testing.T) {
		line, err := BuildPayloadLogLine(testPayloadFields,
			Base64Payload{Field: "create_statement", Encoded: ""},
			Base64Payload{Field: "table_spec", Encoded: b64(bigPayload())},
		)
		require.NoError(t, err)

		require.Contains(t, line, ` create_statement=""`)
		require.Contains(t, line, ` table_spec_gz="`)
	})

	t.Run("a payload that is not base64 cannot be gzipped and is an error", func(t *testing.T) {
		_, err := BuildPayloadLogLine(strings.Repeat("x", MaxPayloadLogLineBytes), Base64Payload{Field: "p", Encoded: "!!!"})

		require.ErrorContains(t, err, "failed to decode p payload")
	})
}

func TestBuildExplainPlanLogLine(t *testing.T) {
	plan := func(children int) *ExplainPlanOutput {
		root := ExplainPlanNode{Operation: ExplainPlanOutputOperationNestedLoopJoin}
		for i := 0; i < children; i++ {
			table := fmt.Sprintf("table_%d", i)
			condition := fmt.Sprintf("(t%d.id = t%d.parent_id) and (t%d.status in ('a','b','c'))", i, i+1, i)
			root.Children = append(root.Children, ExplainPlanNode{
				Operation: ExplainPlanOutputOperationTableScan,
				Details:   ExplainPlanNodeDetails{EstimatedRows: int64(i), TableName: &table, Condition: &condition},
			})
		}
		return &ExplainPlanOutput{
			Metadata: ExplainPlanMetadataInfo{QueryIdentifier: "d", ProcessingResult: ExplainProcessingResultSuccess},
			Plan:     root,
		}
	}

	t.Run("a small plan is written as explain_plan_output, the JSON base64-encoded", func(t *testing.T) {
		output := plan(2)
		planJSON, err := json.Marshal(output)
		require.NoError(t, err)

		line, err := BuildExplainPlanLogLine(testPayloadFields, output)
		require.NoError(t, err)

		require.Equal(t, testPayloadFields+` explain_plan_output="`+b64(string(planJSON))+`"`, line)
	})

	t.Run("a plan too big for one entry is written as explain_plan_output_gz and gunzips to the plan JSON", func(t *testing.T) {
		output := plan(3000)
		planJSON, err := json.Marshal(output)
		require.NoError(t, err)
		require.Greater(t, base64.StdEncoding.EncodedLen(len(planJSON)), MaxPayloadLogLineBytes, "fixture must not fit uncompressed")

		line, err := BuildExplainPlanLogLine(testPayloadFields, output)
		require.NoError(t, err)

		require.True(t, strings.HasPrefix(line, testPayloadFields+` explain_plan_output_gz="`), line)
		require.LessOrEqual(t, len(line), MaxPayloadLogLineBytes)
		require.NotContains(t, line, ` explain_plan_output="`)
		value, ok := fieldValue(line, "explain_plan_output_gz")
		require.True(t, ok)
		require.JSONEq(t, string(planJSON), gunzipField(t, value))
	})
}
