package otlphttp_test

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/config/configcompression"
	"go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configretry"
	"go.opentelemetry.io/collector/config/configtls"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
	"go.opentelemetry.io/collector/pdata/ptrace"

	"github.com/grafana/alloy/internal/component/componenttest/configtest"
	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/exporter/otlphttp"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
)

// Test performs a basic integration test which runs the
// otelcol.exporter.otlphttp component and ensures that it can pass data to an
// OTLP HTTP server.
func Test(t *testing.T) {
	ch := make(chan ptrace.Traces)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		decoder := &ptrace.ProtoUnmarshaler{}
		trace, _ := decoder.UnmarshalTraces(b)
		require.Equal(t, 1, trace.SpanCount())
		name := trace.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0).Name()
		require.Equal(t, "TestSpan", name)
		ch <- trace
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	ctx := componenttest.TestContext(t)
	l := util.TestLogger(t)

	ctrl, err := componenttest.NewControllerFromID(l, "otelcol.exporter.otlphttp")
	require.NoError(t, err)

	cfg := fmt.Sprintf(`
		client {
			endpoint = "%s"

			compression = "none"

			tls {
				insecure             = true
				insecure_skip_verify = true
			}
		}
	`, srv.URL)
	var args otlphttp.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))

	go func() {
		err := ctrl.Run(ctx, args)
		require.NoError(t, err)
	}()

	require.NoError(t, ctrl.WaitRunning(time.Second), "component never started")
	require.NoError(t, ctrl.WaitExports(time.Second), "component never exported anything")

	// Send traces in the background to our exporter.
	go func() {
		exports := ctrl.Exports().(otelcol.ConsumerExports)

		bo := backoff.New(ctx, backoff.Config{
			MinBackoff: 10 * time.Millisecond,
			MaxBackoff: 100 * time.Millisecond,
		})
		for bo.Ongoing() {
			err := exports.Input.ConsumeTraces(ctx, createTestTraces())
			if err != nil {
				l.Error("failed to send traces", "err", err)
				bo.Wait()
				continue
			}

			return
		}
	}()

	// Wait for our exporter to finish and pass data to our HTTP server.
	select {
	case <-time.After(time.Second):
		require.FailNow(t, "failed waiting for traces")
	case tr := <-ch:
		require.Equal(t, 1, tr.SpanCount())
	}
}

func createTestTraces() ptrace.Traces {
	// Matches format from the protobuf definition:
	// https://github.com/open-telemetry/opentelemetry-proto/blob/main/opentelemetry/proto/trace/v1/trace.proto
	var bb = `{
		"resource_spans": [{
			"scope_spans": [{
				"spans": [{
					"name": "TestSpan"
				}]
			}]
		}]
	}`

	decoder := &ptrace.JSONUnmarshaler{}
	data, err := decoder.UnmarshalTraces([]byte(bb))
	if err != nil {
		panic(err)
	}
	return data
}

func TestDebugMetricsConfig(t *testing.T) {
	tests := []struct {
		testName string
		alloyCfg string
		expected otelcolCfg.DebugMetricsArguments
	}{
		{
			testName: "default",
			alloyCfg: `
			client {
				endpoint = "http://tempo:4317"
			}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: true,
			},
		},
		{
			testName: "explicit_false",
			alloyCfg: `
			client {
				endpoint = "http://tempo:4317"
			}
			debug_metrics {
				disable_high_cardinality_metrics = false
			}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: false,
			},
		},
		{
			testName: "explicit_true",
			alloyCfg: `
			client {
				endpoint = "http://tempo:4317"
			}
			debug_metrics {
				disable_high_cardinality_metrics = true
			}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.testName, func(t *testing.T) {
			var args otlphttp.Arguments
			require.NoError(t, syntax.Unmarshal([]byte(tc.alloyCfg), &args))
			_, err := args.Convert()
			require.NoError(t, err)

			require.Equal(t, tc.expected, args.DebugMetricsConfig())
		})
	}
}

// TestConfig checks the files in testdata, in Alloy syntax and against
// upstream's otlphttp exporter, which the OTel Engine runs.
func TestConfig(t *testing.T) {
	// TODO: make HTTPClientArguments.Convert move the deprecated settings into
	// keepalive, the way upstream does, so these settings can be compared.
	const keepalive = "Upstream moves the deprecated idle_conn_timeout, max_idle_conns, " +
		"max_idle_conns_per_host and disable_keep_alives into keepalive, and defaults keepalive. " +
		"Alloy keeps setting the deprecated fields, with its own defaults, even next to a keepalive block."
	configtest.Run(t, "testdata", configtest.Upstream[otlphttp.Arguments](otlphttpexporter.NewFactory()),
		configtest.Expect("defaults", &otlphttpexporter.Config{
			ClientConfig: confighttp.ClientConfig{
				Endpoint:          "http://tempo:4318",
				WriteBufferSize:   524288,
				Timeout:           30 * time.Second,
				Headers:           configopaque.MapList{}, // Upstream leaves headers nil, which means the same.
				Compression:       "gzip",
				HTTP2PingTimeout:  15 * time.Second, // Upstream leaves it at 0, so that Go picks its default.
				ForceAttemptHTTP2: true,
				Keepalive: configoptional.Some(confighttp.KeepaliveClientConfig{
					IdleConnTimeout: 90 * time.Second,
					MaxIdleConns:    100,
				}),
			},
			QueueConfig: configoptional.Some(exporterhelper.QueueBatchConfig{
				Sizer:        exporterhelper.RequestSizerTypeRequests,
				QueueSize:    1000,
				NumConsumers: 10,
				Batch: configoptional.Default(exporterhelper.BatchConfig{
					FlushTimeout: 200 * time.Millisecond,
					Sizer:        exporterhelper.RequestSizerTypeItems,
					MinSize:      8192,
					Partition: exporterhelper.PartitionConfig{
						CacheSize:   10000,
						IdleTimeout: 90 * time.Second,
					},
				}),
			}),
			RetryConfig: configretry.BackOffConfig{
				Enabled:             true,
				InitialInterval:     5 * time.Second,
				MaxElapsedTime:      5 * time.Minute,
				MaxInterval:         30 * time.Second,
				Multiplier:          1.5,
				RandomizationFactor: 0.5,
			},
			Encoding: "proto",
		}),
		configtest.Expect("every_setting", &otlphttpexporter.Config{
			ClientConfig: confighttp.ClientConfig{
				Endpoint: "http://tempo:4318",
				ProxyURL: "http://proxy:8080",
				TLS: configtls.ClientConfig{
					Insecure:           true,
					InsecureSkipVerify: true,
					ServerName:         "tempo",
					Config: configtls.Config{
						CAFile:                      "/ca.pem",
						CertFile:                    "/cert.pem",
						CipherSuites:                []string{"TLS_AES_128_GCM_SHA256"},
						IncludeInsecureCipherSuites: true,
						CurvePreferences:            []string{"X25519"},
						IncludeSystemCACertsPool:    true,
						KeyFile:                     "/key.pem",
						MaxVersion:                  "1.3",
						MinVersion:                  "1.2",
						ReloadInterval:              1 * time.Hour,
						TPMConfig: configtls.TPMConfig{
							Auth:      "auth",
							Enabled:   true,
							OwnerAuth: "owner",
							Path:      "/dev/tpmrm0",
						},
					},
				},
				ReadBufferSize:  1024,
				WriteBufferSize: 2048,
				Timeout:         10 * time.Second,
				Headers: configopaque.MapList{configopaque.Pair{
					Name:  "X-Scope-OrgID",
					Value: "t",
				}},
				Compression: "zstd",
				CompressionParams: configcompression.CompressionParams{
					Level: 3,
				},
				MaxConnsPerHost:      3,
				HTTP2ReadIdleTimeout: 5 * time.Second,
				HTTP2PingTimeout:     6 * time.Second,
				Cookies:              configoptional.Some(confighttp.CookiesConfig{}),
				Keepalive: configoptional.Some(confighttp.KeepaliveClientConfig{
					IdleConnTimeout:     7 * time.Second,
					MaxIdleConns:        8,
					MaxIdleConnsPerHost: 9,
				}),
			},
			QueueConfig: configoptional.Some(exporterhelper.QueueBatchConfig{
				WaitForResult:   true,
				Sizer:           exporterhelper.RequestSizerTypeItems,
				QueueSize:       5000,
				BlockOnOverflow: true,
				NumConsumers:    2,
				Batch: configoptional.Some(exporterhelper.BatchConfig{
					FlushTimeout: 1 * time.Second,
					Sizer:        exporterhelper.RequestSizerTypeItems,
					MinSize:      10,
					MaxSize:      20,
					Partition: exporterhelper.PartitionConfig{
						MetadataKeys: []string{"tenant"},
						CacheSize:    5,
						IdleTimeout:  2 * time.Minute,
					},
				}),
			}),
			RetryConfig: configretry.BackOffConfig{
				InitialInterval:     1 * time.Second,
				MaxElapsedTime:      1 * time.Minute,
				MaxInterval:         10 * time.Second,
				Multiplier:          2,
				RandomizationFactor: 0.1,
			},
			TracesEndpoint:  "http://tempo:4318/traces",
			MetricsEndpoint: "http://tempo:4318/metrics",
			LogsEndpoint:    "http://tempo:4318/logs",
			Encoding:        "json",
		}),
		configtest.Expect("tls_pem", &otlphttpexporter.Config{
			ClientConfig: confighttp.ClientConfig{
				Endpoint: "http://tempo:4318",
				TLS: configtls.ClientConfig{
					Config: configtls.Config{
						CAPem:   "ca",
						CertPem: "cert",
						KeyPem:  "key",
					},
				},
				WriteBufferSize:   524288,
				Timeout:           30 * time.Second,
				Headers:           configopaque.MapList{},
				Compression:       "gzip",
				HTTP2PingTimeout:  15 * time.Second,
				ForceAttemptHTTP2: true,
				Keepalive: configoptional.Some(confighttp.KeepaliveClientConfig{
					IdleConnTimeout: 90 * time.Second,
					MaxIdleConns:    100,
				}),
			},
			QueueConfig: configoptional.Some(exporterhelper.QueueBatchConfig{
				Sizer:        exporterhelper.RequestSizerTypeRequests,
				QueueSize:    1000,
				NumConsumers: 10,
				Batch: configoptional.Default(exporterhelper.BatchConfig{
					FlushTimeout: 200 * time.Millisecond,
					Sizer:        exporterhelper.RequestSizerTypeItems,
					MinSize:      8192,
					Partition: exporterhelper.PartitionConfig{
						CacheSize:   10000,
						IdleTimeout: 90 * time.Second,
					},
				}),
			}),
			RetryConfig: configretry.BackOffConfig{
				Enabled:             true,
				InitialInterval:     5 * time.Second,
				MaxElapsedTime:      5 * time.Minute,
				MaxInterval:         30 * time.Second,
				Multiplier:          1.5,
				RandomizationFactor: 0.5,
			},
			Encoding: "proto",
		}),
		configtest.Expect("deprecated_keepalive", &otlphttpexporter.Config{
			ClientConfig: confighttp.ClientConfig{
				Endpoint:          "http://tempo:4318",
				WriteBufferSize:   524288,
				Timeout:           30 * time.Second,
				Headers:           configopaque.MapList{},
				Compression:       "gzip",
				HTTP2PingTimeout:  15 * time.Second,
				ForceAttemptHTTP2: true,
				Keepalive: configoptional.Some(confighttp.KeepaliveClientConfig{
					IdleConnTimeout:     4 * time.Second,
					MaxIdleConns:        1,
					MaxIdleConnsPerHost: 2,
				}),
			},
			QueueConfig: configoptional.Some(exporterhelper.QueueBatchConfig{
				Sizer:        exporterhelper.RequestSizerTypeRequests,
				QueueSize:    1000,
				NumConsumers: 10,
				Batch: configoptional.Default(exporterhelper.BatchConfig{
					FlushTimeout: 200 * time.Millisecond,
					Sizer:        exporterhelper.RequestSizerTypeItems,
					MinSize:      8192,
					Partition: exporterhelper.PartitionConfig{
						CacheSize:   10000,
						IdleTimeout: 90 * time.Second,
					},
				}),
			}),
			RetryConfig: configretry.BackOffConfig{
				Enabled:             true,
				InitialInterval:     5 * time.Second,
				MaxElapsedTime:      5 * time.Minute,
				MaxInterval:         30 * time.Second,
				Multiplier:          1.5,
				RandomizationFactor: 0.5,
			},
			Encoding: "proto",
		}),
		configtest.NotInAlloy("profiles_endpoint", "TODO: Alloy can't send profiles yet"),
		configtest.Ignore("ClientConfig.Keepalive", keepalive),
		configtest.Ignore("ClientConfig.IdleConnTimeout", keepalive),
		configtest.Ignore("ClientConfig.MaxIdleConns", keepalive),
		configtest.Ignore("ClientConfig.MaxIdleConnsPerHost", keepalive),
		configtest.Ignore("ClientConfig.DisableKeepAlives", keepalive),
	)
}
