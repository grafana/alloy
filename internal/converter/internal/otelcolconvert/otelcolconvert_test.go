//go:build !freebsd && !openbsd

package otelcolconvert_test

import (
	"flag"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/otelcolconvert"
	"github.com/grafana/alloy/internal/converter/internal/test_common"
)

// Set this flag to update snapshots e.g. `go test -v ./interal/converter/internal/otelcolconverter/...` -fix-tests
var fixTestsFlag = flag.Bool("fix-tests", false, "update the test files with the current generated content")

var diagsToIgnore map[string]struct{}

func init() {
	// These diagnostics are expected and we only want to check them in TestConvertTelemetry.
	// If we check them in every test we'd have to create too many ".diag" files.
	diagsToIgnore = map[string]struct{}{
		"(Warning) the service/telemetry/logs/sampling configuration is not supported":                                                                                                             {},
		"(Warning) the service/telemetry/metrics/readers configuration is not supported - to gather Alloy's own telemetry refer to: https://grafana.com/docs/alloy/latest/collect/metamonitoring/": {},
	}
}

func TestConvert(t *testing.T) {
	test_common.TestDirectory(t, "testdata", ".yaml", true, []string{}, diagsToIgnore, otelcolconvert.Convert, *fixTestsFlag)
	test_common.TestDirectory(t, "testdata/otelcol_dedup", ".yaml", true, []string{}, diagsToIgnore, otelcolconvert.Convert, *fixTestsFlag)
	test_common.TestDirectory(t, "testdata/otelcol_without_validation", ".yaml", true, []string{}, diagsToIgnore, otelcolconvert.ConvertWithoutValidation, *fixTestsFlag)
}

// TestConvertErrors tests errors specifically regarding the reading of
// OpenTelemetry configurations.
func TestConvertErrors(t *testing.T) {
	test_common.TestDirectory(t, "testdata/otelcol_errors", ".yaml", true, []string{},
		diagsToIgnore, otelcolconvert.Convert, *fixTestsFlag)
}

func TestConvertTelemetry(t *testing.T) {
	test_common.TestDirectory(t, "testdata/otelcol_telemetry", ".yaml", true, []string{},
		map[string]struct{}{}, otelcolconvert.Convert, *fixTestsFlag)
}

func TestConvertEnvvars(t *testing.T) {
	test_common.TestDirectory(t, "testdata/envvars", ".yaml", true, []string{}, diagsToIgnore, otelcolconvert.Convert, *fixTestsFlag)
}

func TestUnsupportedConnectorSignals(t *testing.T) {
	const config = `
receivers:
  otlp: {protocols: {grpc: {}}}
connectors:
  spanmetrics: {}
processors:
  batch: {}
exporters:
  debug: {}
service:
  pipelines:`
	for _, tc := range []struct {
		name      string
		pipelines string
		want      []string
	}{
		{
			name: "logs to metrics",
			pipelines: `
    logs/a: {receivers: [otlp], exporters: [spanmetrics]}
    metrics/b: {receivers: [spanmetrics], exporters: [debug]}`,
			want: []string{"logs/a", "metrics/b"},
		},
		{
			name: "shared batch",
			pipelines: `
    logs/a: {receivers: [otlp], processors: [batch], exporters: [spanmetrics]}
    traces/a: {receivers: [otlp], processors: [batch], exporters: [debug]}
    metrics/b: {receivers: [spanmetrics], exporters: [debug]}`,
			want: []string{"logs/a", "metrics/b"},
		},
		{
			name: "unsupported sender alongside traces",
			pipelines: `
    logs/a: {receivers: [otlp], exporters: [spanmetrics]}
    traces/b: {receivers: [otlp], exporters: [spanmetrics]}
    metrics/c: {receivers: [spanmetrics], exporters: [debug]}`,
			want: []string{"logs/a"},
		},
		{
			name: "unsupported receiver alongside metrics",
			pipelines: `
    traces/a: {receivers: [otlp], exporters: [spanmetrics]}
    metrics/b: {receivers: [spanmetrics], exporters: [debug]}
    logs/c: {receivers: [spanmetrics], exporters: [debug]}`,
			want: []string{"logs/c"},
		},
		{
			name: "receiver only",
			pipelines: `
    traces/a: {receivers: [otlp], exporters: [debug]}
    metrics/b: {receivers: [spanmetrics], exporters: [debug]}`,
			want: []string{"metrics/b"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, diags := otelcolconvert.Convert([]byte(config+tc.pipelines), nil)
			require.Empty(t, out)
			require.Len(t, diags, len(tc.want))
			for i, pid := range tc.want {
				require.Equal(t, diag.SeverityLevelCritical, diags[i].Severity)
				require.Contains(t, diags[i].Summary, `pipeline "`+pid+`"`)
				require.Contains(t, diags[i].Summary, `connector "spanmetrics"`)
			}
		})
	}
}
