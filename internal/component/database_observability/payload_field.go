package database_observability

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	// ExplainPlanOutputField is the logfmt field carrying an explain plan.
	ExplainPlanOutputField = "explain_plan_output"

	// GzipFieldSuffix is appended to a payload field's name when its value is
	// the base64 of the gzipped payload instead of the base64 of the payload.
	GzipFieldSuffix = "_gz"

	// MaxPayloadLogLineBytes is the size above which a line's payload fields
	// are gzipped. Grafana Cloud Loki rejects entries over 262144 bytes, so
	// this leaves headroom for the level prefix.
	MaxPayloadLogLineBytes = 200 * 1024
)

// Base64Payload is one logfmt field whose value is a base64-encoded payload.
type Base64Payload struct {
	// Field is the logfmt field name, such as explain_plan_output.
	Field string
	// Encoded is the base64 of the payload, as it would be written to the line.
	Encoded string
}

// BuildPayloadLogLine renders a logfmt line of fields followed by payloads.
// fields is the already-formatted leading logfmt fields that identify the
// entry (for example `schema="x" table="y"`).
//
// Each payload is written as `field="<base64>"` when the whole line fits in
// MaxPayloadLogLineBytes. Otherwise every non-empty payload on the line is
// gzipped and written as `field_gz="<base64 of gzip>"` instead, never both.
// A line that is still too large once compressed is returned anyway and left
// for Loki to reject.
//
// Readers must therefore accept either field name for each payload. LogQL has
// no gunzip function, so a reader of a possibly compressed payload has to
// decompress it itself.
func BuildPayloadLogLine(fields string, payloads ...Base64Payload) (string, error) {
	size := len(fields)
	for _, p := range payloads {
		size += payloadFieldSize(p.Field, len(p.Encoded))
	}
	if size <= MaxPayloadLogLineBytes {
		return payloadLogLine(fields, payloads), nil
	}

	compressed := make([]Base64Payload, len(payloads))
	for i, p := range payloads {
		if p.Encoded == "" {
			compressed[i] = p
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(p.Encoded)
		if err != nil {
			return "", fmt.Errorf("failed to decode %s payload: %w", p.Field, err)
		}
		gz, err := gzipBytes(raw)
		if err != nil {
			return "", fmt.Errorf("failed to compress %s payload: %w", p.Field, err)
		}
		compressed[i] = Base64Payload{Field: p.Field + GzipFieldSuffix, Encoded: base64.StdEncoding.EncodeToString(gz)}
	}
	return payloadLogLine(fields, compressed), nil
}

// BuildExplainPlanLogLine renders the logfmt line for an explain plan output,
// writing the plan as explain_plan_output or, when too large, as
// explain_plan_output_gz. See BuildPayloadLogLine.
func BuildExplainPlanLogLine(fields string, output *ExplainPlanOutput) (string, error) {
	planJSON, err := json.Marshal(output)
	if err != nil {
		return "", fmt.Errorf("failed to marshal explain plan output: %w", err)
	}
	return BuildPayloadLogLine(fields, Base64Payload{
		Field:   ExplainPlanOutputField,
		Encoded: base64.StdEncoding.EncodeToString(planJSON),
	})
}

// payloadFieldSize is the length of ` field="<encoded>"`. Base64 text needs no
// escaping, so the quoting adds exactly two bytes.
func payloadFieldSize(field string, encodedLen int) int {
	return 1 + len(field) + 1 + 1 + encodedLen + 1
}

func payloadLogLine(fields string, payloads []Base64Payload) string {
	var b strings.Builder
	b.WriteString(fields)
	for _, p := range payloads {
		fmt.Fprintf(&b, " %s=%q", p.Field, p.Encoded)
	}
	return b.String()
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
