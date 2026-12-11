package convert_test

import (
	"testing"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric"

	"github.com/grafana/alloy/internal/component/otelcol/exporter/prometheus/internal/convert"
	"github.com/grafana/alloy/internal/static/metrics/wal"
	"github.com/grafana/alloy/internal/util"
)

// TestMetadataStoredInWAL checks that metadata reaches the real WAL used by
// prometheus.remote_write. The WAL only accepts metadata for a series that
// exists with exactly the same labels.
func TestMetadataStoredInWAL(t *testing.T) {
	input := `{
		"resource_metrics": [{
			"resource": {"attributes": [
				{"key": "service.name", "value": {"stringValue": "checkout"}},
				{"key": "service.instance.id", "value": {"stringValue": "pod-7f9c"}}
			]},
			"scope_metrics": [{
				"metrics": [{
					"name": "http_request_duration_seconds",
					"description": "Duration of HTTP requests",
					"unit": "s",
					"histogram": {
						"aggregation_temporality": 2,
						"data_points": [{
							"time_unix_nano": 1000000000,
							"count": 10,
							"sum": 5.5,
							"bucket_counts": [2, 5, 3],
							"explicit_bounds": [0.1, 0.5]
						}]
					}
				}, {
					"name": "http_requests_inflight",
					"description": "Requests being handled",
					"gauge": {"data_points": [{"time_unix_nano": 1000000000, "as_double": 3}]}
				}]
			}]
		}]
	}`
	payload, err := (&pmetric.JSONUnmarshaler{}).UnmarshalMetrics([]byte(input))
	require.NoError(t, err)

	reg := prometheus.NewRegistry()
	l := util.TestAlloyLogger(t)
	storage, err := wal.NewStorage(l.Slog(), reg, t.TempDir())
	require.NoError(t, err)
	defer storage.Close()

	conv := convert.New(l.Slog(), walAppendable(storage), convert.Options{HonorMetadata: true})
	require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

	families, err := reg.Gather()
	require.NoError(t, err)
	var updates float64 = -1
	for _, f := range families {
		if f.GetName() == "prometheus_remote_write_wal_metadata_updates_total" {
			updates = f.GetMetric()[0].GetCounter().GetValue()
		}
	}
	// 1 gauge series + 2 histogram series (_sum, _count) + 3 buckets (0.1, 0.5, +Inf).
	t.Logf("metadata updates stored in the WAL: %v", updates)
	require.Equal(t, float64(6), updates)
}
