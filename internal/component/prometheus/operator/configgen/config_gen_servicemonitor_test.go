package configgen

import (
	"fmt"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/alecthomas/units"
	promopv1 "github.com/prometheus-operator/prometheus-operator/pkg/apis/monitoring/v1"
	commonConfig "github.com/prometheus/common/config"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/config"
	"github.com/prometheus/prometheus/discovery"
	promk8s "github.com/prometheus/prometheus/discovery/kubernetes"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/utils/ptr"

	alloy_config "github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/common/kubernetes"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/prometheus/operator"
	"github.com/grafana/alloy/internal/util"
)

func TestGenerateServiceMonitorConfig(t *testing.T) {
	var (
		falsePtr    = ptr.To(false)
		truePtr     = ptr.To(true)
		proxyURL    = "https://proxy:8080"
		httpsScheme = promopv1.Scheme("https")
	)
	suite := []struct {
		name                   string
		m                      *promopv1.ServiceMonitor
		ep                     promopv1.Endpoint
		role                   promk8s.Role
		expectedRelabels       string
		expectedMetricRelabels string
		expected               *config.ScrapeConfig
	}{
		{
			name: "default",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
			},
			ep:   promopv1.Endpoint{},
			role: promk8s.RoleEndpoint,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- source_labels: [__meta_kubernetes_pod_phase]
				  regex: (Failed|Succeeded)
				  action: drop
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
			`),
			expected: &config.ScrapeConfig{
				JobName:                        "serviceMonitor/operator/svcmonitor/1",
				HonorTimestamps:                true,
				ScrapeInterval:                 model.Duration(time.Minute),
				ScrapeTimeout:                  model.Duration(10 * time.Second),
				ScrapeProtocols:                config.DefaultScrapeProtocols,
				ScrapeFallbackProtocol:         config.PrometheusText0_0_4,
				ExtraScrapeMetrics:             falsePtr,
				ScrapeNativeHistograms:         falsePtr,
				AlwaysScrapeClassicHistograms:  falsePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				EnableCompression:              true,
				MetricsPath:                    "/metrics",
				Scheme:                         "http",
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: true,
					EnableHTTP2:     true,
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role: "endpoints",

						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"operator"},
						},
					},
				},
			},
		},
		{
			name: "targetport_string",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
			},
			ep: promopv1.Endpoint{
				TargetPort: &intstr.IntOrString{StrVal: "http_metrics", Type: intstr.String},
			},
			role: promk8s.RoleEndpoint,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: ["__meta_kubernetes_pod_container_port_name"]
				  regex: "http_metrics"
				  action: "keep"
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- source_labels: [__meta_kubernetes_pod_phase]
				  regex: (Failed|Succeeded)
				  action: drop
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
				- target_label: endpoint
				  replacement: http_metrics
			`),
			expected: &config.ScrapeConfig{
				JobName:                        "serviceMonitor/operator/svcmonitor/1",
				HonorTimestamps:                true,
				ScrapeInterval:                 model.Duration(time.Minute),
				ScrapeTimeout:                  model.Duration(10 * time.Second),
				ExtraScrapeMetrics:             falsePtr,
				ScrapeProtocols:                config.DefaultScrapeProtocols,
				ScrapeFallbackProtocol:         config.PrometheusText0_0_4,
				ScrapeNativeHistograms:         falsePtr,
				AlwaysScrapeClassicHistograms:  falsePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				EnableCompression:              true,
				MetricsPath:                    "/metrics",
				Scheme:                         "http",
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: true,
					EnableHTTP2:     true,
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role: "endpoints",

						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"operator"},
						},
					},
				},
			},
		},
		{
			name: "targetport_int",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
			},
			ep: promopv1.Endpoint{
				TargetPort: &intstr.IntOrString{IntVal: 4242, Type: intstr.Int},
			},
			role: promk8s.RoleEndpoint,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: ["__meta_kubernetes_pod_container_port_number"]
				  regex: "4242"
				  action: "keep"
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- source_labels: [__meta_kubernetes_pod_phase]
				  regex: (Failed|Succeeded)
				  action: drop
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
				- target_label: endpoint
				  replacement: "4242"
			`),
			expected: &config.ScrapeConfig{
				JobName:                        "serviceMonitor/operator/svcmonitor/1",
				HonorTimestamps:                true,
				ScrapeInterval:                 model.Duration(time.Minute),
				ScrapeTimeout:                  model.Duration(10 * time.Second),
				ScrapeProtocols:                config.DefaultScrapeProtocols,
				ScrapeFallbackProtocol:         config.PrometheusText0_0_4,
				ExtraScrapeMetrics:             falsePtr,
				ScrapeNativeHistograms:         falsePtr,
				AlwaysScrapeClassicHistograms:  falsePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				EnableCompression:              true,
				MetricsPath:                    "/metrics",
				Scheme:                         "http",
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: true,
					EnableHTTP2:     true,
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role: "endpoints",

						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"operator"},
						},
					},
				},
			},
		},
		{
			name: "role_endpointslice",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
			},
			ep: promopv1.Endpoint{
				TargetPort: &intstr.IntOrString{IntVal: 4242, Type: intstr.Int},
			},
			role: promk8s.RoleEndpointSlice,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: ["__meta_kubernetes_pod_container_port_number"]
				  regex: "4242"
				  action: "keep"
				- source_labels: [__meta_kubernetes_endpointslice_address_target_kind, __meta_kubernetes_endpointslice_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpointslice_address_target_kind, __meta_kubernetes_endpointslice_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- source_labels: [__meta_kubernetes_pod_phase]
				  regex: (Failed|Succeeded)
				  action: drop
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
				- target_label: endpoint
				  replacement: "4242"
			`),
			expected: &config.ScrapeConfig{
				JobName:                        "serviceMonitor/operator/svcmonitor/1",
				HonorTimestamps:                true,
				ScrapeInterval:                 model.Duration(time.Minute),
				ScrapeTimeout:                  model.Duration(10 * time.Second),
				ScrapeProtocols:                config.DefaultScrapeProtocols,
				ScrapeFallbackProtocol:         config.PrometheusText0_0_4,
				ExtraScrapeMetrics:             falsePtr,
				ScrapeNativeHistograms:         falsePtr,
				AlwaysScrapeClassicHistograms:  falsePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				EnableCompression:              true,
				MetricsPath:                    "/metrics",
				Scheme:                         "http",
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: true,
					EnableHTTP2:     true,
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role: "endpointslice",

						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"operator"},
						},
					},
				},
			},
		},
		{
			name: "everything",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
				Spec: promopv1.ServiceMonitorSpec{
					JobLabel:        "joblabelispecify",
					TargetLabels:    []string{"a", "b"},
					PodTargetLabels: []string{"c", "d"},
					Selector: metav1.LabelSelector{
						MatchLabels: map[string]string{"foo": "bar"},
						MatchExpressions: []metav1.LabelSelectorRequirement{
							{
								Key:      "key",
								Operator: metav1.LabelSelectorOpIn,
								Values:   []string{"val0", "val1"},
							},
							{
								Key:      "key",
								Operator: metav1.LabelSelectorOpNotIn,
								Values:   []string{"val2", "val3"},
							},
							{
								Key:      "key",
								Operator: metav1.LabelSelectorOpExists,
							},
							{
								Key:      "key2",
								Operator: metav1.LabelSelectorOpDoesNotExist,
							},
						},
					},
					ScrapeProtocols: []promopv1.ScrapeProtocol{
						promopv1.ScrapeProtocol(config.PrometheusProto),
					},
					NativeHistogramConfig: promopv1.NativeHistogramConfig{
						ScrapeNativeHistograms:  truePtr,
						ScrapeClassicHistograms: truePtr,
					},
					NamespaceSelector:     promopv1.NamespaceSelector{Any: false, MatchNames: []string{"ns_a", "ns_b"}},
					SampleLimit:           ptr.To(int64(101)),
					TargetLimit:           ptr.To(int64(102)),
					LabelLimit:            ptr.To(int64(103)),
					LabelNameLengthLimit:  ptr.To(int64(104)),
					LabelValueLengthLimit: ptr.To(int64(105)),
					AttachMetadata:        &promopv1.AttachMetadata{Node: boolPtr(true)},
					BodySizeLimit:         ptr.To(promopv1.ByteSize("15MiB")),
				},
			},
			ep: promopv1.Endpoint{
				Port:                     "metrics",
				Path:                     "/foo",
				Params:                   map[string][]string{"a": {"b"}},
				Scheme:                   &httpsScheme,
				ScrapeTimeout:            "17s",
				Interval:                 "12m",
				HonorLabels:              true,
				HonorTimestamps:          falsePtr,
				TrackTimestampsStaleness: truePtr,
				FilterRunning:            falsePtr,
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
						HTTPConfigWithoutTLS: promopv1.HTTPConfigWithoutTLS{
							EnableHTTP2:     falsePtr,
							FollowRedirects: falsePtr,
						},
						TLSConfig: &promopv1.TLSConfig{
							SafeTLSConfig: promopv1.SafeTLSConfig{
								ServerName:         stringPtr("foo.com"),
								InsecureSkipVerify: boolPtr(true),
							},
						},
					},
					ProxyConfig: promopv1.ProxyConfig{
						ProxyURL: &proxyURL,
					},
				},
				RelabelConfigs: []promopv1.RelabelConfig{
					{
						SourceLabels: []promopv1.LabelName{"foo"},
						TargetLabel:  "bar",
					},
				},
			},
			role: promk8s.RoleEndpoint,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: [__meta_kubernetes_service_label_foo, __meta_kubernetes_service_labelpresent_foo]
				  action: keep
				  regex: (bar);true
				- source_labels: [__meta_kubernetes_service_label_key, __meta_kubernetes_service_labelpresent_key]
				  action: keep
				  regex: (val0|val1);true
				- source_labels: [__meta_kubernetes_service_label_key, __meta_kubernetes_service_labelpresent_key]
				  action: drop
				  regex: (val2|val3);true
				- source_labels: [__meta_kubernetes_service_labelpresent_key]
				  action: keep
				  regex: true
				- source_labels: [__meta_kubernetes_service_labelpresent_key2]
				  action: drop
				  regex: true
				- source_labels: [__meta_kubernetes_endpoint_port_name]
				  regex: metrics
				  action: keep
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- regex: "(.+)"
				  replacement: ${1}
				  source_labels: [__meta_kubernetes_service_label_a]
				  target_label: a
				- regex: "(.+)"
				  replacement: ${1}
				  source_labels: [__meta_kubernetes_service_label_b]
				  target_label: b
				- regex: "(.+)"
				  replacement: ${1}
				  source_labels: [__meta_kubernetes_pod_label_c]
				  target_label: c
				- regex: "(.+)"
				  replacement: ${1}
				  source_labels: [__meta_kubernetes_pod_label_d]
				  target_label: d
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_service_label_joblabelispecify]
				  target_label: job
				  regex: "(.+)"
				  replacement: ${1}
				- target_label: endpoint
				  replacement: metrics
				  action: replace
				- target_label: bar
				  source_labels: [foo]
			`),
			expected: &config.ScrapeConfig{
				JobName:                  "serviceMonitor/operator/svcmonitor/1",
				HonorLabels:              true,
				HonorTimestamps:          false,
				TrackTimestampsStaleness: true,
				Params: url.Values{
					"a": []string{"b"},
				},
				ScrapeInterval:         model.Duration(12 * time.Minute),
				ScrapeTimeout:          model.Duration(17 * time.Second),
				ScrapeProtocols:        []config.ScrapeProtocol{config.PrometheusProto},
				ScrapeFallbackProtocol: config.PrometheusText0_0_4,
				EnableCompression:      true,
				MetricsPath:            "/foo",
				Scheme:                 "https",
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: false,
					EnableHTTP2:     false,
					TLSConfig: commonConfig.TLSConfig{
						ServerName:         "foo.com",
						InsecureSkipVerify: true,
					},
					ProxyConfig: commonConfig.ProxyConfig{
						ProxyURL: commonConfig.URL{URL: &url.URL{Scheme: "https", Host: "proxy:8080"}},
					},
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role:           "endpoints",
						AttachMetadata: promk8s.AttachMetadataConfig{Node: true},
						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"ns_a", "ns_b"},
						},
					},
				},
				SampleLimit:                    101,
				TargetLimit:                    102,
				LabelLimit:                     103,
				LabelNameLengthLimit:           104,
				LabelValueLengthLimit:          105,
				BodySizeLimit:                  15 * units.MiB,
				ExtraScrapeMetrics:             falsePtr,
				ScrapeNativeHistograms:         truePtr,
				AlwaysScrapeClassicHistograms:  truePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
			},
		},
		{
			name: "invalid-relabelling-action",
			m: &promopv1.ServiceMonitor{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: "operator",
					Name:      "svcmonitor",
				},
			},
			ep: promopv1.Endpoint{
				MetricRelabelConfigs: []promopv1.RelabelConfig{
					{
						SourceLabels: []promopv1.LabelName{"foo"},
						TargetLabel:  "bar",
						Action:       "Replace",
					},
				},
			},
			role: promk8s.RoleEndpoint,
			expectedRelabels: util.Untab(`
				- target_label: __meta_foo
				  replacement: bar
				- source_labels: [job]
				  target_label: __tmp_prometheus_job_name
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Node;(.*)
				  target_label: node
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_endpoint_address_target_kind, __meta_kubernetes_endpoint_address_target_name]
				  regex: Pod;(.*)
				  target_label: pod
				  action: replace
				  replacement: ${1}
				- source_labels: [__meta_kubernetes_namespace]
				  target_label: namespace
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: service
				- source_labels: [__meta_kubernetes_pod_container_name]
				  target_label: container
				- source_labels: [__meta_kubernetes_pod_name]
				  target_label: pod
				- source_labels: [__meta_kubernetes_pod_phase]
				  regex: (Failed|Succeeded)
				  action: drop
				- source_labels: [__meta_kubernetes_service_name]
				  target_label: job
				  replacement: ${1}
			`),
			expectedMetricRelabels: util.Untab(`
				- action: replace
				  source_labels: [foo]
				  target_label: bar
			`),
			expected: &config.ScrapeConfig{
				JobName:                        "serviceMonitor/operator/svcmonitor/1",
				HonorTimestamps:                true,
				ScrapeInterval:                 model.Duration(time.Minute),
				ScrapeTimeout:                  model.Duration(10 * time.Second),
				ScrapeProtocols:                config.DefaultScrapeProtocols,
				ScrapeFallbackProtocol:         config.PrometheusText0_0_4,
				ExtraScrapeMetrics:             falsePtr,
				ScrapeNativeHistograms:         falsePtr,
				AlwaysScrapeClassicHistograms:  falsePtr,
				ConvertClassicHistogramsToNHCB: falsePtr,
				EnableCompression:              true,
				MetricsPath:                    "/metrics",
				Scheme:                         "http",
				MetricNameValidationScheme:     model.LegacyValidation,
				MetricNameEscapingScheme:       model.UnderscoreEscaping.String(),
				HTTPClientConfig: commonConfig.HTTPClientConfig{
					FollowRedirects: true,
					EnableHTTP2:     true,
				},
				ServiceDiscoveryConfigs: discovery.Configs{
					&promk8s.SDConfig{
						Role: "endpoints",
						NamespaceDiscovery: promk8s.NamespaceDiscovery{
							IncludeOwnNamespace: false,
							Names:               []string{"operator"},
						},
					},
				},
			},
		},
	}
	for _, tc := range suite {
		t.Run(tc.name, func(t *testing.T) {
			cg := &ConfigGenerator{
				Client: &kubernetes.ClientArguments{},
				AdditionalRelabelConfigs: []*alloy_relabel.Config{
					{TargetLabel: "__meta_foo", Replacement: "bar"},
				},
			}
			cfg, err := cg.GenerateServiceMonitorConfig(tc.m, tc.ep, 1, tc.role)
			require.NoError(t, err)
			// check relabel configs separately
			rlcs := cfg.RelabelConfigs
			mrlcs := cfg.MetricRelabelConfigs
			cfg.RelabelConfigs = nil
			cfg.MetricRelabelConfigs = nil
			require.NoError(t, err)

			assert.Equal(t, tc.expected, cfg)

			checkRelabels := func(actual []*relabel.Config, expected string) {
				// load the expected relabel rules as yaml so we get the defaults put in there.
				ex := []*relabel.Config{}
				err := yaml.Unmarshal([]byte(expected), &ex)
				require.NoError(t, err)
				y, err := yaml.Marshal(ex)
				require.NoError(t, err)
				expected = string(y)

				y, err = yaml.Marshal(actual)
				require.NoError(t, err)

				if !assert.YAMLEq(t, expected, string(y)) {
					fmt.Fprintln(os.Stderr, string(y))
					fmt.Fprintln(os.Stderr, expected)
				}
			}
			checkRelabels(rlcs, tc.expectedRelabels)
			checkRelabels(mrlcs, tc.expectedMetricRelabels)
		})
	}
}

func TestGenerateServiceMonitorConfigScrapeClassDefaultApplied(t *testing.T) {
	cg := scrapeClassTestGenerator()
	m := &promopv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "sm"}}
	ep := promopv1.Endpoint{
		RelabelConfigs:       []promopv1.RelabelConfig{{TargetLabel: "from_endpoint", Replacement: ptr.To("yes")}},
		MetricRelabelConfigs: []promopv1.RelabelConfig{{TargetLabel: "metric_from_endpoint", Replacement: ptr.To("yes")}},
	}

	cfg, err := cg.GenerateServiceMonitorConfig(m, ep, 0, promk8s.RoleEndpoint)
	require.NoError(t, err)

	assert.True(t, cfg.HTTPClientConfig.TLSConfig.InsecureSkipVerify)
	require.NotNil(t, cfg.HTTPClientConfig.Authorization)
	assert.Equal(t, "class-token", string(cfg.HTTPClientConfig.Authorization.Credentials))

	sd, ok := cfg.ServiceDiscoveryConfigs[0].(*promk8s.SDConfig)
	require.True(t, ok)
	assert.True(t, sd.AttachMetadata.Node)

	requireRuleOrder(t, cfg.RelabelConfigs, "from_class", "from_endpoint")
	requireRuleOrder(t, cfg.MetricRelabelConfigs, "metric_from_class", "metric_from_endpoint")
}

func TestGenerateServiceMonitorConfigScrapeClassTLSMerge(t *testing.T) {
	cg := &ConfigGenerator{
		Client: &kubernetes.ClientArguments{},
		// Lets the endpoint set tlsConfig.caFile.
		AllowArbitraryFileAccess: true,
		ScrapeClasses: operator.NewScrapeClassIndex([]operator.ScrapeClass{{
			Name:    "mesh",
			Default: true,
			TLSConfig: &alloy_config.TLSConfig{
				CAFile:             "/class/ca.crt",
				CertFile:           "/class/client.crt",
				KeyFile:            "/class/client.key",
				InsecureSkipVerify: true,
			},
		}}),
	}
	m := &promopv1.ServiceMonitor{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "sm"}}

	tests := []struct {
		name     string
		tls      *promopv1.TLSConfig
		expected commonConfig.TLSConfig
	}{
		{
			name: "class fills CA, cert and key but not other settings",
			tls: &promopv1.TLSConfig{
				SafeTLSConfig: promopv1.SafeTLSConfig{ServerName: ptr.To("example.com")},
			},
			expected: commonConfig.TLSConfig{
				CAFile:     "/class/ca.crt",
				CertFile:   "/class/client.crt",
				KeyFile:    "/class/client.key",
				ServerName: "example.com",
			},
		},
		{
			name: "endpoint CA takes precedence over the class CA",
			tls: &promopv1.TLSConfig{
				TLSFilesConfig: promopv1.TLSFilesConfig{CAFile: "/endpoint/ca.crt"},
			},
			expected: commonConfig.TLSConfig{
				CAFile:   "/endpoint/ca.crt",
				CertFile: "/class/client.crt",
				KeyFile:  "/class/client.key",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ep := promopv1.Endpoint{
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{TLSConfig: tc.tls},
				},
			}
			cfg, err := cg.GenerateServiceMonitorConfig(m, ep, 0, promk8s.RoleEndpoint)
			require.NoError(t, err)
			assert.Equal(t, tc.expected, cfg.HTTPClientConfig.TLSConfig)
		})
	}
}

func TestGenerateServiceMonitorConfigScrapeClassNotDefined(t *testing.T) {
	cg := scrapeClassTestGenerator()
	m := &promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "sm"},
		Spec:       promopv1.ServiceMonitorSpec{ScrapeClassName: ptr.To("does-not-exist")},
	}

	_, err := cg.GenerateServiceMonitorConfig(m, promopv1.Endpoint{}, 0, promk8s.RoleEndpoint)
	require.Error(t, err)
}

func TestGenerateServiceMonitorConfigArbitraryFileAccess(t *testing.T) {
	serviceMonitor := &promopv1.ServiceMonitor{
		ObjectMeta: metav1.ObjectMeta{
			Namespace: "operator",
			Name:      "svcmonitor",
		},
	}

	tests := []struct {
		name                     string
		allowArbitraryFileAccess bool
		ep                       promopv1.Endpoint
		expectedBearerTokenFile  string
		expectedTLSConfig        commonConfig.TLSConfig
		expectedErr              string
	}{
		{
			name:                     "flag on honors bearer token file",
			allowArbitraryFileAccess: true,
			ep: promopv1.Endpoint{
				BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token", //nolint:staticcheck
			},
			expectedBearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token",
		},
		{
			name:                     "flag on honors tls file fields",
			allowArbitraryFileAccess: true,
			ep: promopv1.Endpoint{
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
						TLSConfig: &promopv1.TLSConfig{
							TLSFilesConfig: promopv1.TLSFilesConfig{
								CAFile:   "/etc/prometheus/ca.crt",
								CertFile: "/etc/prometheus/client.crt",
								KeyFile:  "/etc/prometheus/client.key",
							},
						},
					},
				},
			},
			expectedTLSConfig: commonConfig.TLSConfig{
				CAFile:   "/etc/prometheus/ca.crt",
				CertFile: "/etc/prometheus/client.crt",
				KeyFile:  "/etc/prometheus/client.key",
			},
		},
		{
			name: "flag off rejects bearer token file",
			ep: promopv1.Endpoint{
				BearerTokenFile: "/var/run/secrets/kubernetes.io/serviceaccount/token", //nolint:staticcheck
			},
			expectedErr: "bearerTokenFile, which is disallowed because allow_arbitrary_file_access is false; use bearerTokenSecret or authorization instead",
		},
		{
			name: "flag off rejects tls ca file",
			ep: promopv1.Endpoint{
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
						TLSConfig: &promopv1.TLSConfig{
							TLSFilesConfig: promopv1.TLSFilesConfig{CAFile: "/etc/prometheus/ca.crt"},
						},
					},
				},
			},
			expectedErr: "tlsConfig.caFile, which is disallowed because allow_arbitrary_file_access is false; use tlsConfig.ca instead",
		},
		{
			name: "flag off rejects tls cert file",
			ep: promopv1.Endpoint{
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
						TLSConfig: &promopv1.TLSConfig{
							TLSFilesConfig: promopv1.TLSFilesConfig{CertFile: "/etc/prometheus/client.crt"},
						},
					},
				},
			},
			expectedErr: "tlsConfig.certFile, which is disallowed because allow_arbitrary_file_access is false; use tlsConfig.cert instead",
		},
		{
			name: "flag off rejects tls key file",
			ep: promopv1.Endpoint{
				HTTPConfigWithProxyAndTLSFiles: promopv1.HTTPConfigWithProxyAndTLSFiles{
					HTTPConfigWithTLSFiles: promopv1.HTTPConfigWithTLSFiles{
						TLSConfig: &promopv1.TLSConfig{
							TLSFilesConfig: promopv1.TLSFilesConfig{KeyFile: "/etc/prometheus/client.key"},
						},
					},
				},
			},
			expectedErr: "tlsConfig.keyFile, which is disallowed because allow_arbitrary_file_access is false; use tlsConfig.keySecret instead",
		},
		{
			name: "flag off allows endpoints without file fields",
			ep:   promopv1.Endpoint{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cg := &ConfigGenerator{
				Client:                   &kubernetes.ClientArguments{},
				AllowArbitraryFileAccess: tc.allowArbitraryFileAccess,
			}

			cfg, err := cg.GenerateServiceMonitorConfig(serviceMonitor, tc.ep, 0, promk8s.RoleEndpoint)
			if tc.expectedErr != "" {
				require.ErrorContains(t, err, tc.expectedErr)
				return
			}

			require.NoError(t, err)
			require.Equal(t, tc.expectedBearerTokenFile, cfg.HTTPClientConfig.BearerTokenFile)
			require.Equal(t, tc.expectedTLSConfig, cfg.HTTPClientConfig.TLSConfig)
		})
	}
}
