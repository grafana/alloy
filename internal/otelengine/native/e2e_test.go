package native

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/transformprocessor"
	"github.com/stretchr/testify/require"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/provider/yamlprovider"
	"go.opentelemetry.io/collector/featuregate"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/service/telemetry/otelconftelemetry"

	loki_util "github.com/grafana/alloy/internal/loki/util"
)

// TestEndToEnd runs loki.source.file and loki.write in a real OpenTelemetry
// Collector, configured with YAML, the way `alloy otel` runs them. Logs read
// from a file reach a fake Loki with the same labels and lines as in the
// Default Engine, and a transform processor in between changes exactly what
// it sets.
//
// The target label team__name shows which path the logs took. Translation to
// OTLP turns it into team_name, so it only keeps its name when the receiver
// sends Loki batches straight to loki.write (see unwrap). If a collector
// update renames its wrappers, the "no processor" case fails here.
func TestEndToEnd(t *testing.T) {
	const (
		native     = `{cluster="test", filename=%[1]q, job="app", team__name="payments"}`
		translated = `{cluster="test", filename=%[1]q, job="app", team_name="payments"}`
	)
	tests := []struct {
		name      string
		pipelines string
		expected  map[string]push.LabelsAdapter // Stream labels to the structured metadata of each entry.

		// Turns on the collector's pipeline telemetry, which adds more wrappers.
		pipelineTelemetry bool
	}{
		{
			name: "no processor",
			pipelines: `
    logs:
      receivers: [loki_source_file]
      exporters: [loki_write]`,
			expected: map[string]push.LabelsAdapter{native: nil},
		},
		{
			name: "transform processor",
			pipelines: `
    logs:
      receivers: [loki_source_file]
      processors: [transform]
      exporters: [loki_write]`,
			expected: map[string]push.LabelsAdapter{translated: {{Name: "team", Value: "payments"}}},
		},
		{
			name: "native and transform pipelines",
			pipelines: `
    logs/native:
      receivers: [loki_source_file]
      exporters: [loki_write]
    logs/transform:
      receivers: [loki_source_file]
      processors: [transform]
      exporters: [loki_write]`,
			expected: map[string]push.LabelsAdapter{
				native:     nil,
				translated: {{Name: "team", Value: "payments"}},
			},
		},
		{
			name: "native and transform pipelines, with pipeline telemetry",
			pipelines: `
    logs/native:
      receivers: [loki_source_file]
      exporters: [loki_write]
    logs/transform:
      receivers: [loki_source_file]
      processors: [transform]
      exporters: [loki_write]`,
			expected: map[string]push.LabelsAdapter{
				native:     nil,
				translated: {{Name: "team", Value: "payments"}},
			},
			pipelineTelemetry: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dataDir = t.TempDir()
			if tc.pipelineTelemetry {
				const gate = "telemetry.newPipelineTelemetry"
				require.NoError(t, featuregate.GlobalRegistry().Set(gate, true))
				t.Cleanup(func() { require.NoError(t, featuregate.GlobalRegistry().Set(gate, false)) })
			}

			logFile := filepath.Join(t.TempDir(), "app.log")
			require.NoError(t, os.WriteFile(logFile, []byte("first line\nsecond line\n"), 0o600))

			pushes := make(chan push.PushRequest, 10)
			loki := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req push.PushRequest
				if err := loki_util.ParseProtoReader(r.Context(), r.Body, int(r.ContentLength), math.MaxInt32, &req, loki_util.RawSnappy); err != nil {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				pushes <- req
			}))
			defer loki.Close()

			runCollector(t, fmt.Sprintf(`
receivers:
  loki_source_file:
    targets:
      - __path__: %q
        job: app
        team__name: payments
processors:
  transform:
    log_statements:
      - context: log
        statements:
          - set(log.attributes["team"], "payments")
exporters:
  loki_write:
    endpoint:
      - url: %s/loki/api/v1/push
        batch_wait: 10ms
    external_labels:
      cluster: test
service:
  telemetry:
    metrics:
      level: none
  pipelines:%s
`, logFile, loki.URL, tc.pipelines))

			streams := map[string][]push.Entry{}
			count := 0
			require.Eventually(t, func() bool {
				select {
				case req := <-pushes:
					for _, s := range req.Streams {
						streams[s.Labels] = append(streams[s.Labels], s.Entries...)
						count += len(s.Entries)
					}
				default:
				}
				return count >= 2*len(tc.expected)
			}, 10*time.Second, 10*time.Millisecond)

			require.Len(t, streams, len(tc.expected))
			for labels, sm := range tc.expected {
				entries := streams[fmt.Sprintf(labels, logFile)]
				require.Len(t, entries, 2, "stream %s", fmt.Sprintf(labels, logFile))
				for i, line := range []string{"first line", "second line"} {
					require.Equal(t, line, entries[i].Line)
					require.Equal(t, sm, entries[i].StructuredMetadata)
				}
			}
		})
	}
}

// runCollector runs a collector with the native components and the transform
// processor, until the test ends.
func runCollector(t *testing.T, config string) {
	t.Helper()

	col, err := otelcol.NewCollector(otelcol.CollectorSettings{
		BuildInfo: otelcomponent.NewDefaultBuildInfo(),
		Factories: WithFactories(func() (otelcol.Factories, error) {
			return otelcol.Factories{
				Processors: map[otelcomponent.Type]processor.Factory{
					transformprocessor.NewFactory().Type(): transformprocessor.NewFactory(),
				},
				Telemetry: otelconftelemetry.NewFactory(),
			}, nil
		}),
		ConfigProviderSettings: otelcol.ConfigProviderSettings{
			ResolverSettings: confmap.ResolverSettings{
				URIs:              []string{"yaml:" + config},
				ProviderFactories: []confmap.ProviderFactory{yamlprovider.NewFactory()},
			},
		},
	})
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- col.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})

	require.Eventually(t, func() bool {
		return col.GetState() == otelcol.StateRunning
	}, 10*time.Second, 10*time.Millisecond, "collector didn't start")
}
