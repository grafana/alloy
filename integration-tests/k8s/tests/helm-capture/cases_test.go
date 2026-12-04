package helmcapture

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

// runCases runs every folder in cases/. Each has a query.sql, and an
// expected.yaml with the rows the result must start with. Every case runs both
// over MCP and through Grafana's data source, and is retried until it matches, because
// the session needs a few seconds to store the first data.
func runCases(t *testing.T, pod string) {
	t.Helper()
	dirs, err := os.ReadDir("cases")
	require.NoError(t, err)
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		name := dir.Name()
		query, err := os.ReadFile(filepath.Join("cases", name, "query.sql"))
		require.NoError(t, err)
		raw, err := os.ReadFile(filepath.Join("cases", name, "expected.yaml"))
		require.NoError(t, err)
		var expected []map[string]any
		require.NoError(t, yaml.Unmarshal(raw, &expected), "cases/%s/expected.yaml", name)
		require.NotEmpty(t, expected, "cases/%s/expected.yaml lists no rows", name)

		for _, mode := range []string{"mcp", "grafana"} {
			t.Run(mode+"/"+name, func(t *testing.T) {
				assert.EventuallyWithT(t, func(c *assert.CollectT) {
					rows, err := queryRows(pod, mode, string(query))
					if !assert.NoError(c, err) {
						return
					}
					assertRowsStartWith(c, expected, rows)
				}, 3*time.Minute, 3*time.Second)
			})
		}
	}
}

// assertRowsStartWith checks the first rows of got against expected, in order.
// Only the columns an expected row lists are compared, and as text, so the
// two ways of querying agree.
func assertRowsStartWith(c *assert.CollectT, expected, got []map[string]any) {
	if !assert.GreaterOrEqual(c, len(got), len(expected), "the query returned fewer rows than expected: %v", got) {
		return
	}
	for i, want := range expected {
		for column, wantValue := range want {
			gotValue, ok := got[i][column]
			if !assert.True(c, ok, "row %d has no column %q: %v", i, column, got[i]) {
				continue
			}
			assert.Equal(c, fmt.Sprint(wantValue), fmt.Sprint(gotValue), "row %d, column %q", i, column)
		}
	}
}

// queryRows runs a SQL query in the session pod, over "mcp" or through "grafana", and
// returns its rows keyed by column name.
func queryRows(pod, mode, sql string) ([]map[string]any, error) {
	out, err := harness.RunCommandOutput("kubectl", "--namespace", namespace,
		"exec", pod, "-c", "duckdb", "--", "python3", "-c", duckDBClient, mode, sql)
	if err != nil {
		return nil, err
	}
	out = strings.TrimSpace(out)

	if mode == "grafana" {
		var resp struct {
			Results map[string]struct {
				Error  string `json:"error"`
				Frames []struct {
					Schema struct {
						Fields []struct {
							Name string `json:"name"`
						} `json:"fields"`
					} `json:"schema"`
					Data struct {
						Values [][]any `json:"values"`
					} `json:"data"`
				} `json:"frames"`
			} `json:"results"`
		}
		if err := json.Unmarshal([]byte(out), &resp); err != nil {
			return nil, fmt.Errorf("parse Grafana response %q: %w", out, err)
		}
		result := resp.Results["A"]
		if result.Error != "" {
			return nil, fmt.Errorf("Grafana query failed: %s", result.Error)
		}
		if len(result.Frames) == 0 {
			return nil, fmt.Errorf("Grafana returned no data frame: %s", out)
		}
		frame := result.Frames[0]
		var rows []map[string]any
		for i := 0; len(frame.Data.Values) > 0 && i < len(frame.Data.Values[0]); i++ {
			row := make(map[string]any, len(frame.Schema.Fields))
			for c, field := range frame.Schema.Fields {
				row[field.Name] = frame.Data.Values[c][i]
			}
			rows = append(rows, row)
		}
		return rows, nil
	}

	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &rpc); err != nil || len(rpc.Result.Content) == 0 {
		return nil, fmt.Errorf("parse MCP response %q: %v", out, err)
	}
	if rpc.Result.IsError {
		return nil, fmt.Errorf("MCP query failed: %s", rpc.Result.Content[0].Text)
	}
	var result struct {
		Columns []string `json:"columns"`
		Rows    [][]any  `json:"rows"`
	}
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &result); err != nil {
		return nil, fmt.Errorf("parse MCP result %q: %w", rpc.Result.Content[0].Text, err)
	}
	rows := make([]map[string]any, 0, len(result.Rows))
	for _, values := range result.Rows {
		row := make(map[string]any, len(result.Columns))
		for i, column := range result.Columns {
			row[column] = values[i]
		}
		rows = append(rows, row)
	}
	return rows, nil
}
