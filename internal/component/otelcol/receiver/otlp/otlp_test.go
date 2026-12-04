package otlp_test

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/config/confignet"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configtls"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/receiver/otlpreceiver"

	"github.com/grafana/alloy/internal/component/componenttest/configtest"
	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/internal/fakeconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/receiver/otlp"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

// Test performs a basic integration test which runs the otelcol.receiver.otlp
// component and ensures that it can receive and forward data.
func Test(t *testing.T) {
	httpAddr := componenttest.GetFreeAddr(t)

	ctx := componenttest.TestContext(t)
	l := util.TestLogger(t)

	ctrl, err := componenttest.NewControllerFromID(l, "otelcol.receiver.otlp")
	require.NoError(t, err)

	cfg := fmt.Sprintf(`
		http {
			endpoint = "%s"
		}

		output {
			// no-op: will be overridden by test code.
		}
	`, httpAddr)

	require.NoError(t, err)

	var args otlp.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))

	// Override our settings so traces get forwarded to traceCh.
	traceCh := make(chan ptrace.Traces)
	args.Output = makeTracesOutput(traceCh)

	go func() {
		err := ctrl.Run(ctx, args)
		require.NoError(t, err)
	}()

	require.NoError(t, ctrl.WaitRunning(time.Second))

	// Send traces in the background to our receiver.
	go func() {
		request := func() error {
			f, err := os.Open("testdata/payload.json")
			require.NoError(t, err)
			defer f.Close()

			tracesURL := fmt.Sprintf("http://%s/v1/traces", httpAddr)
			_, err = http.DefaultClient.Post(tracesURL, "application/json", f)
			return err
		}

		bo := backoff.New(ctx, backoff.Config{
			MinBackoff: 10 * time.Millisecond,
			MaxBackoff: 100 * time.Millisecond,
		})
		for bo.Ongoing() {
			if err := request(); err != nil {
				l.Error("failed to send traces", "err", err)
				bo.Wait()
				continue
			}

			return
		}
	}()

	// Wait for our client to get a span.
	select {
	case <-time.After(time.Second):
		require.FailNow(t, "failed waiting for traces")
	case tr := <-traceCh:
		require.Equal(t, 1, tr.SpanCount())
	}
}

// makeTracesOutput returns ConsumerArguments which will forward traces to the
// provided channel.
func makeTracesOutput(ch chan ptrace.Traces) *otelcol.ConsumerArguments {
	traceConsumer := fakeconsumer.Consumer{
		ConsumeTracesFunc: func(ctx context.Context, t ptrace.Traces) error {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case ch <- t:
				return nil
			}
		},
	}

	return &otelcol.ConsumerArguments{
		Traces: []otelcol.Consumer{&traceConsumer},
	}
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
			grpc {
				endpoint = "/v1/traces"
			}
			output {}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: true,
			},
		},
		{
			testName: "explicit_false",
			alloyCfg: `
			grpc {
				endpoint = "/v1/traces"
			}
			debug_metrics {
				disable_high_cardinality_metrics = false
			}
			output {}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: false,
			},
		},
		{
			testName: "explicit_true",
			alloyCfg: `
			grpc {
				endpoint = "/v1/traces"
			}
			debug_metrics {
				disable_high_cardinality_metrics = true
			}
			output {}
			`,
			expected: otelcolCfg.DebugMetricsArguments{
				DisableHighCardinalityMetrics: true,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.testName, func(t *testing.T) {
			var args otlp.Arguments
			require.NoError(t, syntax.Unmarshal([]byte(tc.alloyCfg), &args))
			_, err := args.Convert()
			require.NoError(t, err)

			require.Equal(t, tc.expected, args.DebugMetricsConfig())
		})
	}
}

// TestConfig checks the files in testdata, in Alloy syntax and against
// upstream's OTLP receiver, which the OTel Engine runs.
func TestConfig(t *testing.T) {
	// TODO: make HTTPServerArguments.Convert move the deprecated settings into
	// keepalive, the way upstream does, so these settings can be compared.
	const keepalive = "Upstream moves the deprecated idle_timeout and keep_alives_enabled into keepalive, " +
		"and defaults keepalive. Alloy keeps setting the deprecated fields, with its own defaults."
	configtest.Run(t, "testdata", configtest.Upstream[otlp.Arguments](otlpreceiver.NewFactory()),
		configtest.Expect("defaults", &otlpreceiver.Config{
			Protocols: otlpreceiver.Protocols{
				GRPC: configoptional.Some(configgrpc.ServerConfig{
					Keepalive: configoptional.Some(configgrpc.KeepaliveServerConfig{
						EnforcementPolicy: configoptional.Some(configgrpc.KeepaliveEnforcementPolicy{}),
						ServerParameters:  configoptional.Some(configgrpc.KeepaliveServerParameters{}),
					}),
					ReadBufferSize: 524288,
					NetAddr: confignet.AddrConfig{
						Endpoint:  "0.0.0.0:4317", // Alloy listens on all interfaces; upstream, on localhost.
						Transport: "tcp",
					},
				}),
				HTTP: configoptional.Some(otlpreceiver.HTTPConfig{
					ServerConfig: confighttp.ServerConfig{
						NetAddr: confignet.AddrConfig{
							Endpoint:  "0.0.0.0:4318", // Alloy listens on all interfaces; upstream, on localhost.
							Transport: "tcp",
						},
						CORS: configoptional.Some(confighttp.CORSConfig{}), // Upstream has no cors block by default.
						CompressionAlgorithms: []string{ // Upstream leaves the list empty, which means the same.
							"", "gzip", "zstd", "zlib", "snappy", "deflate", "lz4"},
						ReadHeaderTimeout: 1 * time.Minute,  // Alloy limits slow clients by default; upstream doesn't.
						WriteTimeout:      30 * time.Second, // Alloy limits slow clients by default; upstream doesn't.
						Keepalive: configoptional.Some(confighttp.KeepaliveServerConfig{
							IdleTimeout: 1 * time.Minute,
						}),
					},
					TracesURLPath:  "/v1/traces",
					MetricsURLPath: "/v1/metrics",
					LogsURLPath:    "/v1/logs",
				}),
			},
		}),
		configtest.Expect("every_setting", &otlpreceiver.Config{
			Protocols: otlpreceiver.Protocols{
				GRPC: configoptional.Some(configgrpc.ServerConfig{
					IncludeMetadata: true,
					Keepalive: configoptional.Some(configgrpc.KeepaliveServerConfig{
						EnforcementPolicy: configoptional.Some(configgrpc.KeepaliveEnforcementPolicy{
							MinTime:             6 * time.Second,
							PermitWithoutStream: true,
						}),
						ServerParameters: configoptional.Some(configgrpc.KeepaliveServerParameters{
							MaxConnectionAge:      2 * time.Minute,
							MaxConnectionAgeGrace: 3 * time.Minute,
							MaxConnectionIdle:     1 * time.Minute,
							Time:                  4 * time.Minute,
							Timeout:               5 * time.Second,
						}),
					}),
					MaxConcurrentStreams: 10,
					MaxRecvMsgSizeMiB:    4,
					ReadBufferSize:       1048576,
					TLS: configoptional.Some(configtls.ServerConfig{
						ClientCAFile: "/client-ca.pem",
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
					}),
					WriteBufferSize: 2097152,
					NetAddr: confignet.AddrConfig{
						Endpoint:  "127.0.0.1:4317",
						Transport: "tcp",
					},
				}),
				HTTP: configoptional.Some(otlpreceiver.HTTPConfig{
					ServerConfig: confighttp.ServerConfig{
						NetAddr: confignet.AddrConfig{
							Endpoint:  "127.0.0.1:4318",
							Transport: "tcp",
						},
						TLS: configoptional.Some(configtls.ServerConfig{
							ClientCAFile: "/client-ca.pem",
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
						}),
						CORS: configoptional.Some(confighttp.CORSConfig{
							AllowedOrigins: []string{"https://example.com"},
							AllowedHeaders: []string{"X-A"},
							ExposedHeaders: []string{"X-B"},
							MaxAge:         60,
						}),
						MaxRequestBodySize:    1048576,
						IncludeMetadata:       true,
						CompressionAlgorithms: []string{"gzip"},
						ReadTimeout:           1 * time.Second,
						ReadHeaderTimeout:     3 * time.Second,
						WriteTimeout:          2 * time.Second,
						Keepalive: configoptional.Some(confighttp.KeepaliveServerConfig{
							IdleTimeout: 4 * time.Second,
						}),
					},
					TracesURLPath:  "/t",
					MetricsURLPath: "/m",
					LogsURLPath:    "/l",
				}),
			},
		}),
		configtest.Expect("tls_pem", &otlpreceiver.Config{
			Protocols: otlpreceiver.Protocols{
				GRPC: configoptional.Some(configgrpc.ServerConfig{
					Keepalive: configoptional.Some(configgrpc.KeepaliveServerConfig{
						EnforcementPolicy: configoptional.Some(configgrpc.KeepaliveEnforcementPolicy{}),
						ServerParameters:  configoptional.Some(configgrpc.KeepaliveServerParameters{}),
					}),
					ReadBufferSize: 524288,
					TLS: configoptional.Some(configtls.ServerConfig{
						Config: configtls.Config{
							CAPem:   "ca",
							CertPem: "cert",
							KeyPem:  "key",
						},
					}),
					NetAddr: confignet.AddrConfig{
						Endpoint:  "0.0.0.0:4317",
						Transport: "tcp",
					},
				}),
				HTTP: configoptional.Some(otlpreceiver.HTTPConfig{
					ServerConfig: confighttp.ServerConfig{
						NetAddr: confignet.AddrConfig{
							Endpoint:  "0.0.0.0:4318",
							Transport: "tcp",
						},
						TLS: configoptional.Some(configtls.ServerConfig{
							Config: configtls.Config{
								CAPem:   "ca",
								CertPem: "cert",
								KeyPem:  "key",
							},
						}),
						CORS:                  configoptional.Some(confighttp.CORSConfig{}),
						CompressionAlgorithms: []string{"", "gzip", "zstd", "zlib", "snappy", "deflate", "lz4"},
						ReadHeaderTimeout:     1 * time.Minute,
						WriteTimeout:          30 * time.Second,
						Keepalive: configoptional.Some(confighttp.KeepaliveServerConfig{
							IdleTimeout: 1 * time.Minute,
						}),
					},
					TracesURLPath:  "/v1/traces",
					MetricsURLPath: "/v1/metrics",
					LogsURLPath:    "/v1/logs",
				}),
			},
		}),
		configtest.Expect("deprecated_keepalive", &otlpreceiver.Config{
			Protocols: otlpreceiver.Protocols{
				GRPC: configoptional.Default(configgrpc.ServerConfig{
					Keepalive: configoptional.Some(configgrpc.KeepaliveServerConfig{
						EnforcementPolicy: configoptional.Some(configgrpc.KeepaliveEnforcementPolicy{}),
						ServerParameters:  configoptional.Some(configgrpc.KeepaliveServerParameters{}),
					}),
					ReadBufferSize: 524288,
					NetAddr: confignet.AddrConfig{
						Endpoint:  "localhost:4317",
						Transport: "tcp",
					},
				}),
				HTTP: configoptional.Some(otlpreceiver.HTTPConfig{
					ServerConfig: confighttp.ServerConfig{
						NetAddr: confignet.AddrConfig{
							Endpoint:  "0.0.0.0:4318",
							Transport: "tcp",
						},
						CORS:                  configoptional.Some(confighttp.CORSConfig{}),
						CompressionAlgorithms: []string{"", "gzip", "zstd", "zlib", "snappy", "deflate", "lz4"},
						ReadHeaderTimeout:     1 * time.Minute,
						WriteTimeout:          30 * time.Second,
						Keepalive: configoptional.Some(confighttp.KeepaliveServerConfig{
							IdleTimeout: 2 * time.Minute,
						}),
					},
					TracesURLPath:  "/v1/traces",
					MetricsURLPath: "/v1/metrics",
					LogsURLPath:    "/v1/logs",
				}),
			},
		}),
		configtest.NotInAlloy("protocols.http.transport", "Alloy's HTTP server always uses tcp"),
		configtest.Syntax(syntaxtest.IgnoreType[otelcol.ConsumerArguments]()),
		configtest.Ignore("Protocols.HTTP.value.ServerConfig.Keepalive", keepalive),
		configtest.Ignore("Protocols.HTTP.value.ServerConfig.IdleTimeout", keepalive),
		configtest.Ignore("Protocols.HTTP.value.ServerConfig.KeepAlivesEnabled", keepalive),
	)
}
