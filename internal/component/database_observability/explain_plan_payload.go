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

	// ExplainPlanReasonTooLarge is the processing result reason used when a
	// plan is too large to emit even after compression.
	ExplainPlanReasonTooLarge = "plan exceeds maximum log line size"

	// MaxExplainPlanLogLineBytes is the size budget for one explain plan log
	// line. Grafana Cloud Loki rejects entries over 262144 bytes, and the
	// rejection drops the whole batch entry, so this leaves headroom for the
	// level prefix and for tenants with a lower limit.
	MaxExplainPlanLogLineBytes = 200 * 1024
)

// BuildExplainPlanLogLine renders the logfmt line for an explain plan output.
// fields is the already-formatted leading logfmt fields that identify the
// query (for example `schema="x" digest="y"`); the plan field is appended to
// it.
//
// The plan is written as a base64 explain_plan_output field when the line
// fits in MaxExplainPlanLogLineBytes. Otherwise it is gzipped and written as
// an explain_plan_output_gz field instead, never both. If the compressed line
// still does not fit, the plan itself is dropped and a skipped result with
// ExplainPlanReasonTooLarge is written, so the entry is accepted by Loki
// rather than rejected and lost.
func BuildExplainPlanLogLine(fields string, output *ExplainPlanOutput) (string, error) {
	planJSON, err := json.Marshal(output)
	if err != nil {
		return "", fmt.Errorf("failed to marshal explain plan output: %w", err)
	}

	line := explainPlanLogLine(fields, ExplainPlanOutputField, planJSON)
	if len(line) <= MaxExplainPlanLogLineBytes {
		return line, nil
	}

	compressed, err := gzipBytes(planJSON)
	if err != nil {
		return "", fmt.Errorf("failed to compress explain plan output: %w", err)
	}
	line = explainPlanLogLine(fields, ExplainPlanOutputGzipField, compressed)
	if len(line) <= MaxExplainPlanLogLineBytes {
		return line, nil
	}

	stub := &ExplainPlanOutput{
		Metadata: output.Metadata,
	}
	stub.Metadata.ProcessingResult = ExplainProcessingResultSkipped
	stub.Metadata.ProcessingResultReason = ExplainPlanReasonTooLarge
	stubJSON, err := json.Marshal(stub)
	if err != nil {
		return "", fmt.Errorf("failed to marshal explain plan output: %w", err)
	}
	return explainPlanLogLine(fields, ExplainPlanOutputField, stubJSON), nil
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
