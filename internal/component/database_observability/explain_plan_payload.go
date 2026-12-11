package database_observability

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	// ExplainPlanOutputField carries the base64-encoded plan JSON.
	ExplainPlanOutputField = "explain_plan_output"
	// ExplainPlanOutputGzipField carries the base64-encoded gzip of the plan
	// JSON. It is only emitted, in place of ExplainPlanOutputField, when the
	// uncompressed line would not fit in MaxExplainPlanLogLineBytes.
	ExplainPlanOutputGzipField = "explain_plan_output_gz"

	// MaxExplainPlanLogLineBytes is the size above which a plan is gzipped.
	// Grafana Cloud Loki rejects entries over 262144 bytes, so this leaves
	// headroom for the level prefix and for tenants with a lower limit.
	MaxExplainPlanLogLineBytes = 200 * 1024
)

// BuildExplainPlanLogLine renders the logfmt line for an explain plan output.
// fields is the already-formatted leading logfmt fields that identify the
// query (for example `schema="x" digest="y"`); the plan field is appended to
// it.
//
// The plan is written as a base64 explain_plan_output field when the line
// fits in MaxExplainPlanLogLineBytes. Otherwise it is gzipped and written as
// an explain_plan_output_gz field instead, never both. A plan that is still
// too large once compressed is emitted anyway and left for Loki to reject.
func BuildExplainPlanLogLine(fields string, output *ExplainPlanOutput) (string, error) {
	planJSON, err := json.Marshal(output)
	if err != nil {
		return "", fmt.Errorf("failed to marshal explain plan output: %w", err)
	}

	if line := explainPlanLogLine(fields, ExplainPlanOutputField, planJSON); len(line) <= MaxExplainPlanLogLineBytes {
		return line, nil
	}

	compressed, err := gzipBytes(planJSON)
	if err != nil {
		return "", fmt.Errorf("failed to compress explain plan output: %w", err)
	}
	return explainPlanLogLine(fields, ExplainPlanOutputGzipField, compressed), nil
}

func explainPlanLogLine(fields, field string, payload []byte) string {
	return fmt.Sprintf(`%s %s=%q`, fields, field, base64.StdEncoding.EncodeToString(payload))
}

func gzipBytes(b []byte) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
