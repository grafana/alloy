package gcp_exporter_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/api/monitoring/v3"
	"google.golang.org/api/option"

	"github.com/grafana/alloy/internal/static/integrations/gcp_exporter"
)

func TestConfig_Validate(t *testing.T) {
	baseConfig := gcp_exporter.Config{
		ProjectIDs:            []string{"project1"},
		MetricPrefixes:        []string{"prefix1"},
		ExtraFilters:          nil,
		ClientTimeout:         0,
		RequestInterval:       0,
		RequestOffset:         0,
		IngestDelay:           false,
		DropDelegatedProjects: false,
	}

	t.Run("Base Config is Valid", func(t *testing.T) {
		err := baseConfig.Validate()
		require.NoError(t, err, "Base config was not valid but needs to be for these tests")
	})

	tests := []struct {
		name           string
		configModifier func(config gcp_exporter.Config) gcp_exporter.Config
		shouldError    bool
	}{
		{
			name: "nil ProjectIDs",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.ProjectIDs = nil
				return config
			},
			shouldError: true,
		},
		{
			name: "empty ProjectIDs",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.ProjectIDs = []string{}
				return config
			},
			shouldError: true,
		},
		{
			name: "nil MetricPrefixes",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = nil
				return config
			},
			shouldError: true,
		},
		{
			name: "empty MetricPrefixes",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{}
				return config
			},
			shouldError: true,
		},
		{
			name: "extraFilter which does not match a MetricPrefix",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{"gcp.service/logging"}
				config.ExtraFilters = []string{`logging:resource.name==\"my_resource"`}
				return config
			},
			shouldError: true,
		},
		{
			name: "1 extraFilter which matches a MetricPrefix and 1 which does not",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{
					"gcp.service/logging",
					"gcp.service/compute",
				}
				config.ExtraFilters = []string{
					`gcp.service/logging:resource.name=="my_resource"`,
					`gcp.service/notcompute:compute_instance.name=="instance_a"`,
				}
				return config
			},
			shouldError: true,
		},
		{
			name: "extra filter with shorter prefix than metric prefix",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{
					"loadbalancing.googleapis.com/https/total_latencies",
					"loadbalancing.googleapis.com/https/request_bytes_count",
				}
				config.ExtraFilters = []string{
					`loadbalancing.googleapis.com:resource.labels.backend_target_name="something"`,
				}
				return config
			},
			shouldError: false,
		},
		{
			name: "2 extra filters which both match",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{
					"loadbalancing.googleapis.com/https/total_latencies",
					"loadbalancing.googleapis.com/https/request_bytes_count",
				}
				config.ExtraFilters = []string{
					`loadbalancing.googleapis.com/https/total_latencies:resource.labels.backend_target_name="something"`,
					`loadbalancing.googleapis.com/https/request_bytes_count:resource.labels.backend_target_name="something else"`,
				}
				return config
			},
			shouldError: false,
		},
		{
			name: "extra filter with colon in filter expression",
			configModifier: func(config gcp_exporter.Config) gcp_exporter.Config {
				config.MetricPrefixes = []string{
					"cloudsql.googleapis.com/database/cpu",
				}
				config.ExtraFilters = []string{
					`cloudsql.googleapis.com/database/cpu:resource.labels.database_id="project_id:database_name"`,
				}
				return config
			},
			shouldError: false,
		},
	}
	for _, tt := range tests {
		testName := tt.name
		if tt.shouldError {
			testName = testName + " should error"
		} else {
			testName = testName + " should succeed"
		}
		t.Run(testName, func(t *testing.T) {
			config := tt.configModifier(baseConfig)
			err := config.Validate()
			if tt.shouldError {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// TestIntegration_Metrics runs the integration against a fake Google Monitoring
// API and checks the metric names, labels, and values it produces.
func TestIntegration_Metrics(t *testing.T) {
	const metricType = "compute.googleapis.com/instance/cpu/utilization"

	var requests []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.URL.Path+"?"+r.URL.Query().Get("filter"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v3/projects/my-project/metricDescriptors":
			_, _ = io.WriteString(w, `{"metricDescriptors":[{"type":"`+metricType+`","metricKind":"GAUGE","valueType":"DOUBLE","unit":"1","description":"CPU use","labels":[{"key":"instance_name"}]}]}`)
		case "/v3/projects/my-project/timeSeries":
			_, _ = io.WriteString(w, `{"timeSeries":[{"metric":{"type":"`+metricType+`","labels":{"instance_name":"vm-1"}},"resource":{"type":"gce_instance","labels":{"project_id":"my-project","zone":"us-east1-b"}},"metricKind":"GAUGE","valueType":"DOUBLE","points":[{"interval":{"endTime":"2024-01-01T00:00:00Z"},"value":{"doubleValue":0.25}}]}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	svc, err := monitoring.NewService(t.Context(), option.WithEndpoint(srv.URL), option.WithoutAuthentication())
	require.NoError(t, err)

	cfg := gcp_exporter.DefaultConfig
	cfg.ProjectIDs = []string{"my-project"}
	cfg.MetricPrefixes = []string{"compute.googleapis.com/instance/cpu"}
	cfg.ExtraFilters = []string{`compute.googleapis.com/instance/cpu:resource.labels.zone="us-east1-b"`}

	integration, err := gcp_exporter.NewIntegrationWithService(&cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), svc)
	require.NoError(t, err)
	handler, err := integration.MetricsHandler()
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()

	require.Contains(t, body, `stackdriver_gce_instance_compute_googleapis_com_instance_cpu_utilization{instance_name="vm-1",project_id="my-project",unit="1",zone="us-east1-b"} 0.25`)
	require.Contains(t, body, `stackdriver_monitoring_api_calls_total{project_id="my-project"}`)
	require.Contains(t, body, `stackdriver_monitoring_last_scrape_error{project_id="my-project"} 0`)

	require.Len(t, requests, 2)
	require.True(t, strings.HasPrefix(requests[0], "/v3/projects/my-project/metricDescriptors?"), requests[0])
	require.Contains(t, requests[0], `metric.type = starts_with("compute.googleapis.com/instance/cpu")`)
	require.Contains(t, requests[1], `resource.labels.zone="us-east1-b"`)
}
