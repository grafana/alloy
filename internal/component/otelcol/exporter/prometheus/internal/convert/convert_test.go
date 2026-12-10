package convert_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/grafana/alloy/internal/component/otelcol/exporter/prometheus/internal/convert"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/testappender"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric"
)

func TestConverter(t *testing.T) {
	tt := []struct {
		name   string
		input  string
		expect string

		showTimestamps                bool
		includeTargetInfo             bool
		includeScopeInfo              bool
		includeScopeLabels            bool
		addMetricSuffixes             bool
		enableOpenMetrics             bool
		resourceToTelemetryConversion bool
		keepIdentifyingResourceAttrs  bool
	}{
		{
			name: "Gauge with metadata",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"description": "A test gauge metric measuring duration",
							"gauge": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# HELP test_metric_seconds A test gauge metric measuring duration
				# TYPE test_metric_seconds gauge
				test_metric_seconds 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Monotonic sum without metadata",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds_total",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": true,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15,
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds counter
				test_metric_seconds_total 15.0 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Non-monotonic sum",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": false,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds 15.0
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Histogram",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"description": "A histogram of request durations",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"bucket_counts": [0, 111, 0, 222],
									"explicit_bounds": [0.25, 0.5, 0.75, 1.0],
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										},
										{
											"time_unix_nano": 1000000003,
											"as_double": 1.5,
											"span_id": "cccccccccccccccc",
											"trace_id": "cccccccccccccccccccccccccccccccc"
										},
										{
											"time_unix_nano": 1000000002,
											"as_double": 0.5,
											"span_id": "bbbbbbbbbbbbbbbb",
											"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# HELP test_metric_seconds A histogram of request durations
				# TYPE test_metric_seconds histogram
				test_metric_seconds_bucket{le="0.25"} 0
				test_metric_seconds_bucket{le="0.5"} 111 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
				test_metric_seconds_bucket{le="0.75"} 111 # {span_id="bbbbbbbbbbbbbbbb",trace_id="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} 0.5
				test_metric_seconds_bucket{le="1.0"} 333
				test_metric_seconds_bucket{le="+Inf"} 333 # {span_id="cccccccccccccccc",trace_id="cccccccccccccccccccccccccccccccc"} 1.5
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Histogram out-of-order exemplars",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"start_time_unix_nano": 1000000010,
									"time_unix_nano": 1000000010,
									"count": 333,
									"sum": 100,
									"bucket_counts": [0, 111, 0, 222],
									"explicit_bounds": [0.25, 0.5, 0.75, 1.0],
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										},
										{
											"time_unix_nano": 1000000000,
											"as_double": 0.3,
											"span_id": "dddddddddddddddd",
											"trace_id": "dddddddddddddddddddddddddddddddd"
										},
										{
											"time_unix_nano": 1000000003,
											"as_double": 1.5,
											"span_id": "cccccccccccccccc",
											"trace_id": "cccccccccccccccccccccccccccccccc"
										},
										{
											"time_unix_nano": 1000000002,
											"as_double": 0.5,
											"span_id": "bbbbbbbbbbbbbbbb",
											"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds histogram
				test_metric_seconds_bucket{le="0.25"} 0
				test_metric_seconds_bucket{le="0.5"} 111 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
				test_metric_seconds_bucket{le="0.75"} 111 # {span_id="bbbbbbbbbbbbbbbb",trace_id="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} 0.5
				test_metric_seconds_bucket{le="1.0"} 333
				test_metric_seconds_bucket{le="+Inf"} 333 # {span_id="cccccccccccccccc",trace_id="cccccccccccccccccccccccccccccccc"} 1.5
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Histogram out-of-order bounds",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"bucket_counts": [0, 111, 0, 222],
									"explicit_bounds": [0.5, 1.0, 0.25, 0.75]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds histogram
				test_metric_seconds_bucket{le="0.25"} 0
				test_metric_seconds_bucket{le="0.5"} 0
				test_metric_seconds_bucket{le="0.75"} 222
				test_metric_seconds_bucket{le="1.0"} 333
				test_metric_seconds_bucket{le="+Inf"} 333
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Summary with metadata",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"description": "A test summary metric measuring duration",
							"summary": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"quantile_values": [
										{ "quantile": 0, "value": 100 },
										{ "quantile": 0.25, "value": 200 },
										{ "quantile": 0.5, "value": 300 },
										{ "quantile": 0.75, "value": 400 },
										{ "quantile": 1, "value": 500 }
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# HELP test_metric_seconds A test summary metric measuring duration
				# TYPE test_metric_seconds summary
				test_metric_seconds{quantile="0.0"} 100.0
				test_metric_seconds{quantile="0.25"} 200.0
				test_metric_seconds{quantile="0.5"} 300.0
				test_metric_seconds{quantile="0.75"} 400.0
				test_metric_seconds{quantile="1.0"} 500.0
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Timestamps",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			showTimestamps: true,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds 1234.56 1.0
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Labels from resource attributes",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "do_not_display",
							"value": { "stringValue": "test" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds{instance="instance",job="myservice"} 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Labels from scope name and version",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"scope": {
							"name": "a-name",
							"version": "a-version",
							"attributes": [{
								"key": "something.extra",
								"value": { "stringValue": "zzz-extra-value" }
							}]
						},
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			includeScopeInfo: true,
			expect: `
				# TYPE otel_scope_info gauge
				otel_scope_info{otel_scope_name="a-name",otel_scope_version="a-version",something_extra="zzz-extra-value"} 1.0
				# TYPE test_metric_seconds gauge
				test_metric_seconds 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Labels from data point",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"scope": {
							"name": "a-name",
							"version": "a-version",
							"attributes": [{
								"key": "something.extra",
								"value": { "stringValue": "zzz-extra-value" }
							}]
						},
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"attributes": [{
										"key": "foo",
										"value": { "stringValue": "bar" }
									}],
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			includeScopeLabels: true,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds{otel_scope_name="a-name",otel_scope_version="a-version",foo="bar"} 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Target info metric",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "custom_attr",
							"value": { "stringValue": "test" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			includeTargetInfo: true,
			expect: `
				# HELP target_info Target metadata
				# TYPE target_info gauge
				target_info{instance="instance",job="myservice",custom_attr="test"} 1.0
				# TYPE test_metric_seconds gauge
				test_metric_seconds{instance="instance",job="myservice"} 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Target info metric with keep_identifying_resource_attributes",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.namespace",
							"value": { "stringValue": "myns" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "custom_attr",
							"value": { "stringValue": "test" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_seconds",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			includeTargetInfo:            true,
			keepIdentifyingResourceAttrs: true,
			expect: `
				# HELP target_info Target metadata
				# TYPE target_info gauge
				target_info{instance="instance",service_instance_id="instance",service_namespace="myns",job="myns/myservice",service_name="myservice",custom_attr="test"} 1.0
				# TYPE test_metric_seconds gauge
				test_metric_seconds{instance="instance",job="myns/myservice"} 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Gauge: add_metric_suffixes = false",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"gauge": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric gauge
				test_metric 1234.56
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Gauge: add_metric_suffixes = true",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"gauge": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds 1234.56
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: true,
		},
		{
			name: "Monotonic sum: add_metric_suffixes = false",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_total",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": true,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15,
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric counter
				test_metric_total 15.0 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Monotonic sum: add_metric_suffixes = true",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_total",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": true,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15,
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds counter
				test_metric_seconds_total 15.0 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: true,
		},
		{
			name: "Monotonic sum: add_metric_suffixes = false, don't convert to open metrics",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": true,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15,
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric counter
				test_metric 15
			`,
			enableOpenMetrics: false,
		},
		{
			name: "Monotonic sum: add_metric_suffixes = true, don't convert to open metrics",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": true,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15,
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds_total counter
				test_metric_seconds_total 15
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: false,
		},
		{
			name: "Non-monotonic sum: add_metric_suffixes = false",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": false,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric gauge
				test_metric 15.0
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Non-monotonic sum: add_metric_suffixes = true",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"sum": {
								"aggregation_temporality": 2,
								"is_monotonic": false,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"as_double": 15
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds gauge
				test_metric_seconds 15.0
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: true,
		},
		{
			name: "Histogram: add_metric_suffixes = false",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"bucket_counts": [0, 111, 0, 222],
									"explicit_bounds": [0.25, 0.5, 0.75, 1.0],
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										},
										{
											"time_unix_nano": 1000000003,
											"as_double": 1.5,
											"span_id": "cccccccccccccccc",
											"trace_id": "cccccccccccccccccccccccccccccccc"
										},
										{
											"time_unix_nano": 1000000002,
											"as_double": 0.5,
											"span_id": "bbbbbbbbbbbbbbbb",
											"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric histogram
				test_metric_bucket{le="0.25"} 0
				test_metric_bucket{le="0.5"} 111 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
				test_metric_bucket{le="0.75"} 111 # {span_id="bbbbbbbbbbbbbbbb",trace_id="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} 0.5
				test_metric_bucket{le="1.0"} 333
				test_metric_bucket{le="+Inf"} 333 # {span_id="cccccccccccccccc",trace_id="cccccccccccccccccccccccccccccccc"} 1.5
				test_metric_sum 100.0
				test_metric_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Histogram: add_metric_suffixes = true",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"bucket_counts": [0, 111, 0, 222],
									"explicit_bounds": [0.25, 0.5, 0.75, 1.0],
									"exemplars":[
										{
											"time_unix_nano": 1000000001,
											"as_double": 0.3,
											"span_id": "aaaaaaaaaaaaaaaa",
											"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
										},
										{
											"time_unix_nano": 1000000003,
											"as_double": 1.5,
											"span_id": "cccccccccccccccc",
											"trace_id": "cccccccccccccccccccccccccccccccc"
										},
										{
											"time_unix_nano": 1000000002,
											"as_double": 0.5,
											"span_id": "bbbbbbbbbbbbbbbb",
											"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
										}
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds histogram
				test_metric_seconds_bucket{le="0.25"} 0
				test_metric_seconds_bucket{le="0.5"} 111 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
				test_metric_seconds_bucket{le="0.75"} 111 # {span_id="bbbbbbbbbbbbbbbb",trace_id="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} 0.5
				test_metric_seconds_bucket{le="1.0"} 333
				test_metric_seconds_bucket{le="+Inf"} 333 # {span_id="cccccccccccccccc",trace_id="cccccccccccccccccccccccccccccccc"} 1.5
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: true,
		},
		{
			name: "Summary: add_metric_suffixes = false",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"summary": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"quantile_values": [
										{ "quantile": 0, "value": 100 },
										{ "quantile": 0.25, "value": 200 },
										{ "quantile": 0.5, "value": 300 },
										{ "quantile": 0.75, "value": 400 },
										{ "quantile": 1, "value": 500 }
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric summary
				test_metric{quantile="0.0"} 100.0
				test_metric{quantile="0.25"} 200.0
				test_metric{quantile="0.5"} 300.0
				test_metric{quantile="0.75"} 400.0
				test_metric{quantile="1.0"} 500.0
				test_metric_sum 100.0
				test_metric_count 333
			`,
			enableOpenMetrics: true,
		},
		{
			name: "Summary: add_metric_suffixes = true",
			input: `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric",
							"unit": "seconds",
							"summary": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"quantile_values": [
										{ "quantile": 0, "value": 100 },
										{ "quantile": 0.25, "value": 200 },
										{ "quantile": 0.5, "value": 300 },
										{ "quantile": 0.75, "value": 400 },
										{ "quantile": 1, "value": 500 }
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_seconds summary
				test_metric_seconds{quantile="0.0"} 100.0
				test_metric_seconds{quantile="0.25"} 200.0
				test_metric_seconds{quantile="0.5"} 300.0
				test_metric_seconds{quantile="0.75"} 400.0
				test_metric_seconds{quantile="1.0"} 500.0
				test_metric_seconds_sum 100.0
				test_metric_seconds_count 333
			`,
			addMetricSuffixes: true,
			enableOpenMetrics: true,
		},
		{
			name: "Gauge: convert resource attributes to metric label",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "raw",
							"value": { "stringValue": "test" }
						},{
							"key": "foo.one",
							"value": { "stringValue": "foo" }
						}, {
							"key": "bar.one",
							"value": { "stringValue": "bar" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_gauge",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_gauge gauge
				test_metric_gauge{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 1234.56
			`,
			enableOpenMetrics:             true,
			resourceToTelemetryConversion: true,
		},
		{
			name: "Gauge: NOT convert resource attributes to metric label",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "raw",
							"value": { "stringValue": "test" }
						},{
							"key": "foo.one",
							"value": { "stringValue": "foo" }
						}, {
							"key": "bar.one",
							"value": { "stringValue": "bar" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_gauge",
							"gauge": {
								"data_points": [{
									"as_double": 1234.56
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_gauge gauge
				test_metric_gauge{instance="instance",job="myservice"} 1234.56
			`,
			enableOpenMetrics:             true,
			resourceToTelemetryConversion: false,
		},
		{
			name: "Summary: convert resource attributes to metric label",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "raw",
							"value": { "stringValue": "test" }
						},{
							"key": "foo.one",
							"value": { "stringValue": "foo" }
						}, {
							"key": "bar.one",
							"value": { "stringValue": "bar" }
						}]
					},
					"scope_metrics": [{
						"metrics": [{
							"name": "test_metric_summary",
							"unit": "seconds",
							"summary": {
								"data_points": [{
									"start_time_unix_nano": 1000000000,
									"time_unix_nano": 1000000000,
									"count": 333,
									"sum": 100,
									"quantile_values": [
										{ "quantile": 0, "value": 100 },
										{ "quantile": 0.5, "value": 400 },
										{ "quantile": 1, "value": 500 }
									]
								}]
							}
						}]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_summary summary
				test_metric_summary{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",quantile="0.0"} 100.0
				test_metric_summary{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",quantile="0.5"} 400.0
				test_metric_summary{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",quantile="1.0"} 500.0
				test_metric_summary_sum{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 100.0
				test_metric_summary_count{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 333
			`,
			enableOpenMetrics:             true,
			resourceToTelemetryConversion: true,
		},
		{
			name: "Histogram: convert resource attributes to metric label",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "raw",
							"value": { "stringValue": "test" }
						},{
							"key": "foo.one",
							"value": { "stringValue": "foo" }
						}, {
							"key": "bar.one",
							"value": { "stringValue": "bar" }
						}]
					},
					"scope_metrics": [{
						"metrics": [
							{
								"name": "test_metric_histogram",
								"unit": "seconds",
								"histogram": {
									"aggregation_temporality": 2,
									"data_points": [{
										"start_time_unix_nano": 1000000000,
										"time_unix_nano": 1000000000,
										"count": 333,
										"sum": 100,
										"bucket_counts": [0, 111, 0, 222],
										"explicit_bounds": [0.25, 0.5, 0.75, 1.0],
										"exemplars":[
											{
												"time_unix_nano": 1000000001,
												"as_double": 0.3,
												"span_id": "aaaaaaaaaaaaaaaa",
												"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
											},
											{
												"time_unix_nano": 1000000003,
												"as_double": 1.5,
												"span_id": "cccccccccccccccc",
												"trace_id": "cccccccccccccccccccccccccccccccc"
											},
											{
												"time_unix_nano": 1000000002,
												"as_double": 0.5,
												"span_id": "bbbbbbbbbbbbbbbb",
												"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
											}
										]
									}]
								}
							}
						]
					}]
				}]
			}`,
			expect: `
				# TYPE test_metric_histogram histogram
				test_metric_histogram_bucket{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",le="0.25"} 0
				test_metric_histogram_bucket{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",le="0.5"} 111 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
				test_metric_histogram_bucket{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",le="0.75"} 111 # {span_id="bbbbbbbbbbbbbbbb",trace_id="bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"} 0.5
				test_metric_histogram_bucket{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",le="1.0"} 333
				test_metric_histogram_bucket{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test",le="+Inf"} 333 # {span_id="cccccccccccccccc",trace_id="cccccccccccccccccccccccccccccccc"} 1.5
				test_metric_histogram_sum{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 100.0
				test_metric_histogram_count{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 333
			`,
			enableOpenMetrics:             true,
			resourceToTelemetryConversion: true,
		},
		{
			name: "Monotonic sum: convert resource attributes to metric label",
			input: `{
				"resource_metrics": [{
					"resource": {
						"attributes": [{
							"key": "service.name",
							"value": { "stringValue": "myservice" }
						}, {
							"key": "service.instance.id",
							"value": { "stringValue": "instance" }
						}, {
							"key": "raw",
							"value": { "stringValue": "test" }
						},{
							"key": "foo.one",
							"value": { "stringValue": "foo" }
						}, {
							"key": "bar.one",
							"value": { "stringValue": "bar" }
						}]
					},
					"scope_metrics": [{
						"metrics": [
							{
								"name": "test_metric_mono_sum_total",
								"description": "Total count of monotonic sum operations",
								"unit": "seconds",
								"sum": {
									"aggregation_temporality": 2,
									"is_monotonic": true,
									"data_points": [{
										"start_time_unix_nano": 1000000000,
										"time_unix_nano": 1000000000,
										"as_double": 15,
										"exemplars":[
											{
												"time_unix_nano": 1000000001,
												"as_double": 0.3,
												"span_id": "aaaaaaaaaaaaaaaa",
												"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
											}
										]
									}]
								}
							}
						]
					}]
				}]
			}`,
			expect: `
				# HELP test_metric_mono_sum Total count of monotonic sum operations
				# TYPE test_metric_mono_sum counter
				test_metric_mono_sum_total{bar_one="bar",foo_one="foo",instance="instance",service_instance_id="instance",job="myservice",service_name="myservice",raw="test"} 15.0 # {span_id="aaaaaaaaaaaaaaaa",trace_id="aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"} 0.3
			`,
			enableOpenMetrics:             true,
			resourceToTelemetryConversion: true,
		},
	}

	decoder := &pmetric.JSONUnmarshaler{}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := decoder.UnmarshalMetrics([]byte(tc.input))
			require.NoError(t, err)

			var app testappender.Appender
			app.HideTimestamps = !tc.showTimestamps

			l := util.TestAlloyLogger(t)
			conv := convert.New(l.Slog(), appenderAppendable{Inner: &app}, convert.Options{
				IncludeTargetInfo:                 tc.includeTargetInfo,
				IncludeScopeInfo:                  tc.includeScopeInfo,
				IncludeScopeLabels:                tc.includeScopeLabels,
				AddMetricSuffixes:                 tc.addMetricSuffixes,
				ResourceToTelemetryConversion:     tc.resourceToTelemetryConversion,
				HonorMetadata:                     true,
				KeepIdentifyingResourceAttributes: tc.keepIdentifyingResourceAttrs,
			})
			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

			families, err := app.MetricFamilies()
			require.NoError(t, err)

			c := testappender.Comparer{OpenMetrics: tc.enableOpenMetrics}
			require.NoError(t, c.Compare(families, tc.expect))
		})
	}
}

// Exponential histograms don't have a text format representation.
// In this test we are comparing the JSON format.
func TestConverterExponentialHistograms(t *testing.T) {
	input1 := `{
			"resource_metrics": [{
				"scope_metrics": [{
					"metrics": [{
						"name": "test_exponential_histogram",
						"description": "An exponential histogram for latency measurements",
						"exponential_histogram": {
							"aggregation_temporality": 2,
							"data_points": [{
								"start_time_unix_nano": 1000000000,
								"time_unix_nano": 1000000000,
								"scale": 0,
								"count": 11,
								"sum": 158.63,
								"positive": {
									"offset": -1,
									"bucket_counts": [2, 1, 3, 2, 0, 0, 3]
								},
								"exemplars":[
									{
										"time_unix_nano": 1000000001,
										"as_double": 3.0,
										"span_id": "aaaaaaaaaaaaaaaa",
										"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
									},
									{
										"time_unix_nano": 1000000003,
										"as_double": 1.0,
										"span_id": "cccccccccccccccc",
										"trace_id": "cccccccccccccccccccccccccccccccc"
									},
									{
										"time_unix_nano": 1000000002,
										"as_double": 1.5,
										"span_id": "bbbbbbbbbbbbbbbb",
										"trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
									}
								]
							}]
						}
					}]
				}]
			}]
		}`

	tt := []struct {
		name          string
		input         string
		expect        string
		honorMetadata bool
	}{
		{
			name:          "Exponential Histogram with metadata",
			honorMetadata: true,
			input:         input1,
			// The tests only allow one exemplar/series because it uses a map[series]exemplar as storage.
			// Therefore only the exemplar "cccccccccccccccc" is stored (bbbbbbbbbbbbbbbb is out-of-order).
			// The MetricFamily includes name, help, and type fields when HonorMetadata is enabled.
			// Type 4 = HISTOGRAM in the dto.MetricType enum.
			expect: `{
				"name": "test_exponential_histogram",
				"help": "An exponential histogram for latency measurements",
				"type": 4,
				"metric": [{
					"histogram": {
						"bucket": [{
							"exemplar": {
								"label": [
									{"name": "span_id", "value": "cccccccccccccccc"},
									{"name": "trace_id", "value": "cccccccccccccccccccccccccccccccc"}
								],
								"value": 1.0
							}
						}],
						"positive_delta": [2, -1, 2, -1, -2, 0, 3],
						"positive_span": [{"length": 7, "offset": 0}],
						"sample_count": 11,
						"sample_sum": 158.63,
						"schema": 0,
						"zero_count": 0,
						"zero_threshold": 1e-128
					}
				}]
			}`,
		},
		{
			name:          "Exponential Histogram without metadata",
			honorMetadata: false,
			input:         input1,
			// Without SendMetadata, the MetricFamily has type 3 (UNTYPED).
			// Note: exemplar bucket data is not present without proper metadata.
			expect: `{
				"name": "test_exponential_histogram",
				"type": 3,
				"metric": [{
					"histogram": {
						"positive_delta": [2, -1, 2, -1, -2, 0, 3],
						"positive_span": [{"length": 7, "offset": 0}],
						"sample_count": 11,
						"sample_sum": 158.63,
						"schema": 0,
						"zero_count": 0,
						"zero_threshold": 1e-128
					}
				}]
			}`,
		},
		{
			name:          "Exponential Histogram 2 with metadata",
			honorMetadata: true,
			input: `{
			"resource_metrics": [{
				"scope_metrics": [{
					"metrics": [{
						"name": "test_exponential_histogram_2",
						"description": "A second exponential histogram with negative buckets",
						"exponential_histogram": {
							"aggregation_temporality": 2,
							"data_points": [{
								"start_time_unix_nano": 1000000000,
								"time_unix_nano": 1000000000,
								"scale": 2,
								"count": 19,
								"sum": 200,
								"zero_count" : 5,
								"zero_threshold": 0.1,
								"positive": {
									"offset": 3,
									"bucket_counts": [0, 0, 0, 0, 2, 1, 1, 0, 3, 0, 0]
								},
								"negative": {
									"offset": 0,
									"bucket_counts": [0, 4, 0, 2, 3, 0, 0, 3]
								},
								"exemplars":[
									{
										"time_unix_nano": 1000000001,
										"as_double": 3.0,
										"span_id": "aaaaaaaaaaaaaaaa",
										"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
									}
								]
							}]
						}
					}]
				}]
			}]
		}`,
			// zero_threshold is set to 1e-128 because dp.ZeroThreshold() is not yet available.
			// Type 4 = HISTOGRAM in the dto.MetricType enum.
			expect: `{
				"name": "test_exponential_histogram_2",
				"help": "A second exponential histogram with negative buckets",
				"type": 4,
				"metric": [{
					"histogram": {
						"bucket": [{
							"exemplar": {
								"label": [
									{"name": "span_id", "value": "aaaaaaaaaaaaaaaa"},
									{"name": "trace_id", "value": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
								],
								"value": 3
							}
						}],
						"negative_delta": [0, 4, -4, 2, 1, -3, 0, 3],
						"negative_span": [{"length": 8, "offset": 1}],
						"positive_delta": [2, -1, 0, -1, 3, -3, 0],
						"positive_span": [
							{"length": 0, "offset": 4},
							{"length": 7, "offset": 4}
						],
						"sample_count": 19,
						"sample_sum": 200,
						"schema": 2,
						"zero_count": 5,
						"zero_threshold": 1e-128
					}
				}]
			}`,
		},
	}
	decoder := &pmetric.JSONUnmarshaler{}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := decoder.UnmarshalMetrics([]byte(tc.input))
			require.NoError(t, err)

			var app testappender.Appender
			l := util.TestAlloyLogger(t)
			conv := convert.New(l.Slog(), appenderAppendable{Inner: &app}, convert.Options{
				HonorMetadata: tc.honorMetadata,
			})
			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

			families, err := app.MetricFamilies()
			require.NoError(t, err)

			require.NotEmpty(t, families)
			require.NotNil(t, families[0])

			// Marshal the entire MetricFamily to get a complete representation
			// including metadata (name, type, help) when SendMetadata is enabled.
			familyJsonRep, err := json.Marshal(families[0])
			require.NoError(t, err)
			require.JSONEq(t, tc.expect, string(familyJsonRep))
		})
	}
}

// Classic histograms converted to NHCB don't have a text format
// representation. Compare via the JSON form of the MetricFamily, like the
// exponential histogram test does.
func TestConverterClassicHistogramToNHCB(t *testing.T) {
	input := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_histogram",
					"description": "A classic histogram converted to NHCB",
					"histogram": {
						"aggregation_temporality": 2,
						"data_points": [{
							"start_time_unix_nano": 1000000000,
							"time_unix_nano": 1000000000,
							"count": 11,
							"sum": 158.63,
							"bucket_counts": [2, 3, 4, 2],
							"explicit_bounds": [0.1, 0.5, 1.0],
							"exemplars":[
								{
									"time_unix_nano": 1000000001,
									"as_double": 0.3,
									"span_id": "aaaaaaaaaaaaaaaa",
									"trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
								}
							]
						}]
					}
				}]
			}]
		}]
	}`

	decoder := &pmetric.JSONUnmarshaler{}
	payload, err := decoder.UnmarshalMetrics([]byte(input))
	require.NoError(t, err)

	var app testappender.Appender
	l := util.TestAlloyLogger(t)
	conv := convert.New(l.Slog(), appenderAppendable{Inner: &app}, convert.Options{
		ConvertClassicHistogramsToNHCB: true,
	})
	require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

	families, err := app.MetricFamilies()
	require.NoError(t, err)
	require.NotEmpty(t, families)

	// Find the family for the native histogram (written at the base metric name).
	var nhcb *dto.MetricFamily
	for _, mf := range families {
		if mf.GetName() == "test_histogram" {
			nhcb = mf
			break
		}
	}
	require.NotNil(t, nhcb, "expected a metric family at the base name 'test_histogram'")

	// Without HonorMetadata, the family is UNTYPED (type 3). The single Metric
	// holds the converted native histogram: schema -53 (CustomBucketsSchema),
	// spans/deltas computed from the cumulative bucket counts, and sum/count
	// inline. CustomValues is not exposed in this version of client_model so
	// we don't assert on it here; the conversion is verified separately in
	// unit tests of explicitToCustomBucketsHistogram.
	familyJSON, err := json.Marshal(nhcb)
	require.NoError(t, err)
	expect := `{
		"name": "test_histogram",
		"type": 3,
		"metric": [{
			"histogram": {
				"positive_delta": [2, 1, 1, -2],
				"positive_span": [{"length": 4, "offset": 0}],
				"sample_count": 11,
				"sample_sum": 158.63,
				"schema": -53,
				"zero_count": 0,
				"zero_threshold": 0
			}
		}]
	}`
	require.JSONEq(t, expect, string(familyJSON))

	// No classic per-bucket series should have been emitted.
	for _, mf := range families {
		switch mf.GetName() {
		case "test_histogram_bucket", "test_histogram_sum", "test_histogram_count":
			t.Fatalf("unexpected classic histogram family emitted: %s", mf.GetName())
		}
	}
}

func TestExplicitToCustomBucketsHistogram_Layout(t *testing.T) {
	// Layout-focused unit test that exercises convertCustomBucketsLayout
	// indirectly via explicitToCustomBucketsHistogram. Verifies leading-zero
	// trimming and the CustomValues passthrough that the dto.MetricFamily
	// JSON form doesn't expose.
	cases := []struct {
		name            string
		bounds          []float64
		buckets         []uint64
		count           uint64
		sum             float64
		wantSpansOffset int32
		wantSpansLen    uint32
		wantDeltas      []int64
	}{
		{
			name:            "simple",
			bounds:          []float64{0.1, 0.5, 1.0},
			buckets:         []uint64{2, 3, 4, 2},
			count:           11,
			sum:             158.63,
			wantSpansOffset: 0,
			wantSpansLen:    4,
			wantDeltas:      []int64{2, 1, 1, -2},
		},
		{
			name:            "leading zeros trimmed",
			bounds:          []float64{0.1, 0.5, 1.0},
			buckets:         []uint64{0, 0, 4, 2},
			count:           6,
			sum:             3.0,
			wantSpansOffset: 2,
			wantSpansLen:    2,
			wantDeltas:      []int64{4, -2},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			input := `{
				"resource_metrics": [{
					"scope_metrics": [{
						"metrics": [{
							"name": "h",
							"histogram": {
								"aggregation_temporality": 2,
								"data_points": [{
									"time_unix_nano": 1000000000,
									"count": ` + strconv.FormatUint(tc.count, 10) + `,
									"sum": ` + strconv.FormatFloat(tc.sum, 'f', -1, 64) + `,
									"bucket_counts": ` + uint64SliceJSON(tc.buckets) + `,
									"explicit_bounds": ` + float64SliceJSON(tc.bounds) + `
								}]
							}
						}]
					}]
				}]
			}`
			decoder := &pmetric.JSONUnmarshaler{}
			payload, err := decoder.UnmarshalMetrics([]byte(input))
			require.NoError(t, err)

			var app testappender.Appender
			l := util.TestAlloyLogger(t)
			conv := convert.New(l.Slog(), appenderAppendable{Inner: &app}, convert.Options{
				ConvertClassicHistogramsToNHCB: true,
			})
			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

			families, err := app.MetricFamilies()
			require.NoError(t, err)
			require.Len(t, families, 1)
			require.Len(t, families[0].Metric, 1)
			h := families[0].Metric[0].Histogram
			require.NotNil(t, h)
			require.Equal(t, histogram.CustomBucketsSchema, h.GetSchema())
			require.Equal(t, tc.count, h.GetSampleCount())
			require.Equal(t, tc.sum, h.GetSampleSum())
			require.Len(t, h.PositiveSpan, 1)
			require.Equal(t, tc.wantSpansOffset, h.PositiveSpan[0].GetOffset())
			require.Equal(t, tc.wantSpansLen, h.PositiveSpan[0].GetLength())
			require.Equal(t, tc.wantDeltas, h.PositiveDelta)
		})
	}
}

func uint64SliceJSON(s []uint64) string {
	parts := make([]string, len(s))
	for i, v := range s {
		parts[i] = strconv.FormatUint(v, 10)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func float64SliceJSON(s []float64) string {
	parts := make([]string, len(s))
	for i, v := range s {
		parts[i] = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return "[" + strings.Join(parts, ",") + "]"
}

// appenderAppendable always returns the same Appender.
type appenderAppendable struct {
	Inner storage.Appender
}

var _ storage.Appendable = appenderAppendable{}

func (aa appenderAppendable) Appender(context.Context) storage.Appender {
	return aa.Inner
}

// TestMetadataWrittenAfterSeries verifies that metadata is written after series
// data, so that appenders like the WAL (which require series to exist before
// metadata can be updated) work correctly.
func TestMetadataWrittenAfterSeries(t *testing.T) {
	input := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "traces_service_graph_request_server_seconds",
					"description": "Histogram of request durations",
					"histogram": {
						"aggregation_temporality": 2,
						"data_points": [{
							"start_time_unix_nano": 1000000000,
							"time_unix_nano": 1000000000,
							"count": 10,
							"sum": 5.5,
							"bucket_counts": [2, 5, 3],
							"explicit_bounds": [0.1, 0.5, 1.0]
						}]
					}
				}]
			}]
		}]
	}`

	decoder := &pmetric.JSONUnmarshaler{}
	payload, err := decoder.UnmarshalMetrics([]byte(input))
	require.NoError(t, err)

	// strictMetadataAppender requires series to exist before metadata can be updated,
	// mimicking the behavior of the WAL appender.
	app := &strictMetadataAppender{
		metricFamilies: make(map[string]bool),
	}

	l := util.TestAlloyLogger(t)

	// With HonorMetadata enabled, there should be NO metadata errors because
	// the series is now created before metadata is written.
	conv := convert.New(l.Slog(), appenderAppendable{Inner: app}, convert.Options{
		HonorMetadata: true,
	})
	err = conv.ConsumeMetrics(t.Context(), payload)
	require.NoError(t, err)

	// Verify that NO metadata errors occurred (the fix ensures series exists before metadata)
	require.Equal(t, 0, app.metadataErrorCount, "expected no metadata errors when series is created before metadata")

	// Verify that metadata was actually written
	require.True(t, app.metadataWriteCount > 0, "expected metadata to be written when HonorMetadata is true")

	// Reset the appender
	app = &strictMetadataAppender{
		metricFamilies: make(map[string]bool),
	}

	// With HonorMetadata disabled, no metadata should be written at all
	conv = convert.New(l.Slog(), appenderAppendable{Inner: app}, convert.Options{
		HonorMetadata: false,
	})
	err = conv.ConsumeMetrics(t.Context(), payload)
	require.NoError(t, err)

	require.Equal(t, 0, app.metadataErrorCount, "expected no metadata errors when HonorMetadata is false")
	require.Equal(t, 0, app.metadataWriteCount, "expected no metadata writes when HonorMetadata is false")
}

// TestConverterGCMetadata checks GC through metadata writes: unchanged metadata
// is written once, so a second write means GC evicted the cache entry.
func TestConverterGCMetadata(t *testing.T) {
	input := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_metric",
					"gauge": {
						"data_points": [{
							"time_unix_nano": 1000000000,
							"as_double": 1234
						}]
					}
				}]
			}]
		}]
	}`

	tt := []struct {
		name       string
		staleTime  time.Duration
		wantWrites int
	}{
		{name: "fresh metadata is kept", staleTime: time.Hour, wantWrites: 1},
		// A negative staleTime makes every entry stale without waiting on the clock.
		{name: "stale metadata is evicted", staleTime: -time.Nanosecond, wantWrites: 2},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := (&pmetric.JSONUnmarshaler{}).UnmarshalMetrics([]byte(input))
			require.NoError(t, err)

			app := &strictMetadataAppender{metricFamilies: make(map[string]bool)}
			conv := convert.New(util.TestAlloyLogger(t).Slog(), appenderAppendable{Inner: app}, convert.Options{
				HonorMetadata: true,
			})

			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))
			conv.GC(tc.staleTime)
			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

			require.Equal(t, 0, app.metadataErrorCount)
			require.Equal(t, tc.wantWrites, app.metadataWriteCount)
		})
	}
}

// strictMetadataAppender is a test appender that mimics the WAL behavior:
// UpdateMetadata fails if the series doesn't exist.
// It tracks metric family names (base names without suffixes) to allow metadata
// to be matched against series with _sum, _count, _bucket suffixes.
type strictMetadataAppender struct {
	metricFamilies     map[string]bool // metric family names (base names)
	metadataErrorCount int
	metadataWriteCount int
}

func (a *strictMetadataAppender) Append(ref storage.SeriesRef, l labels.Labels, t int64, v float64) (storage.SeriesRef, error) {
	// Extract the metric family name (base name without suffixes)
	name := l.Get("__name__")
	a.metricFamilies[getMetricFamilyName(name)] = true
	return 0, nil
}

func (a *strictMetadataAppender) AppendExemplar(ref storage.SeriesRef, l labels.Labels, e exemplar.Exemplar) (storage.SeriesRef, error) {
	return 0, nil
}

func (a *strictMetadataAppender) UpdateMetadata(ref storage.SeriesRef, l labels.Labels, m metadata.Metadata) (storage.SeriesRef, error) {
	// Mimic WAL behavior: fail if no series with this metric family exists
	name := l.Get("__name__")
	if !a.metricFamilies[name] {
		a.metadataErrorCount++
		return 0, fmt.Errorf("unknown series when trying to add metadata with SeriesRef: %d and labels: %s", ref, l)
	}
	a.metadataWriteCount++
	return 0, nil
}

func (a *strictMetadataAppender) AppendHistogram(ref storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram) (storage.SeriesRef, error) {
	// Extract the metric family name (base name without suffixes)
	name := l.Get("__name__")
	a.metricFamilies[getMetricFamilyName(name)] = true
	return 0, nil
}

// getMetricFamilyName returns the base metric name without histogram/summary suffixes.
func getMetricFamilyName(name string) string {
	// Remove histogram suffixes
	for _, suffix := range []string{"_bucket", "_sum", "_count", "_total"} {
		if strings.HasSuffix(name, suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

func (a *strictMetadataAppender) Commit() error {
	return nil
}

func (a *strictMetadataAppender) Rollback() error {
	return nil
}

func (a *strictMetadataAppender) AppendSTZeroSample(ref storage.SeriesRef, l labels.Labels, t, st int64) (storage.SeriesRef, error) {
	return 0, nil
}

func (a *strictMetadataAppender) AppendHistogramSTZeroSample(ref storage.SeriesRef, l labels.Labels, t, st int64, h *histogram.Histogram, fh *histogram.FloatHistogram) (storage.SeriesRef, error) {
	return 0, nil
}

func (a *strictMetadataAppender) SetOptions(o *storage.AppendOptions) {}

// TestConverterStartTimestampZeroIngestion verifies that a zero sample is
// injected at the start timestamp of cumulative series when the feature is
// enabled, and only then.
func TestConverterStartTimestampZeroIngestion(t *testing.T) {
	// start_time_unix_nano = 50s, time_unix_nano = 100s.
	counter := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_metric_seconds_total",
					"sum": {
						"aggregation_temporality": 2,
						"is_monotonic": true,
						"data_points": [{
							"start_time_unix_nano": 50000000000,
							"time_unix_nano": 100000000000,
							"as_double": 15
						}]
					}
				}]
			}]
		}]
	}`

	// Non-monotonic sum -> gauge; a start timestamp is meaningless.
	gauge := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_metric_seconds",
					"sum": {
						"aggregation_temporality": 2,
						"is_monotonic": false,
						"data_points": [{
							"start_time_unix_nano": 50000000000,
							"time_unix_nano": 100000000000,
							"as_double": 15
						}]
					}
				}]
			}]
		}]
	}`

	// Counter without a start timestamp.
	counterNoStart := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_metric_seconds_total",
					"sum": {
						"aggregation_temporality": 2,
						"is_monotonic": true,
						"data_points": [{
							"time_unix_nano": 100000000000,
							"as_double": 15
						}]
					}
				}]
			}]
		}]
	}`

	tt := []struct {
		name             string
		input            string
		enable           bool
		expectZeroSample bool
	}{
		{name: "counter, enabled", input: counter, enable: true, expectZeroSample: true},
		{name: "counter, disabled", input: counter, enable: false, expectZeroSample: false},
		{name: "gauge, enabled", input: gauge, enable: true, expectZeroSample: false},
		{name: "counter without start timestamp, enabled", input: counterNoStart, enable: true, expectZeroSample: false},
	}

	decoder := &pmetric.JSONUnmarshaler{}
	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := decoder.UnmarshalMetrics([]byte(tc.input))
			require.NoError(t, err)

			app := &recordingAppender{}
			l := util.TestAlloyLogger(t)
			conv := convert.New(l.Slog(), appenderAppendable{Inner: app}, convert.Options{
				EnableStartTimestampZeroIngestion: tc.enable,
			})
			require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

			var zeroSamples []recordedSample
			for _, s := range app.samples {
				if s.method == "append_st_zero" {
					zeroSamples = append(zeroSamples, s)
				}
			}

			if !tc.expectZeroSample {
				require.Empty(t, zeroSamples)
				return
			}

			require.Len(t, zeroSamples, 1)
			require.Equal(t, int64(100000), zeroSamples[0].t) // sample timestamp, 100s in ms
			require.Equal(t, int64(50000), zeroSamples[0].st) // start timestamp, 50s in ms

			// The zero sample is injected ahead of the real sample for the same series.
			require.Equal(t, "append_st_zero", app.samples[0].method)
			require.Equal(t, "append", app.samples[1].method)
			require.Equal(t, app.samples[0].labels, app.samples[1].labels)
		})
	}
}

// TestConverterStartTimestampZeroIngestionDedup verifies that when a single
// batch contains multiple data points for the same series, all carrying the
// same start timestamp, only one zero sample is injected.
func TestConverterStartTimestampZeroIngestionDedup(t *testing.T) {
	// Two data points, same series (no attributes), same start timestamp (50s),
	// different sample timestamps (100s, 200s).
	input := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "test_metric_seconds_total",
					"sum": {
						"aggregation_temporality": 2,
						"is_monotonic": true,
						"data_points": [
							{ "start_time_unix_nano": 50000000000, "time_unix_nano": 100000000000, "as_double": 15 },
							{ "start_time_unix_nano": 50000000000, "time_unix_nano": 200000000000, "as_double": 20 }
						]
					}
				}]
			}]
		}]
	}`

	payload, err := (&pmetric.JSONUnmarshaler{}).UnmarshalMetrics([]byte(input))
	require.NoError(t, err)

	app := &recordingAppender{}
	l := util.TestAlloyLogger(t)
	conv := convert.New(l.Slog(), appenderAppendable{Inner: app}, convert.Options{
		EnableStartTimestampZeroIngestion: true,
	})
	require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

	var zeroSamples, realSamples []recordedSample
	for _, s := range app.samples {
		switch s.method {
		case "append_st_zero":
			zeroSamples = append(zeroSamples, s)
		case "append":
			realSamples = append(realSamples, s)
		}
	}

	// Exactly one zero sample despite two data points sharing the start timestamp.
	require.Len(t, zeroSamples, 1)
	require.Equal(t, int64(50000), zeroSamples[0].st)
	// Both real samples are still written.
	require.Len(t, realSamples, 2)
}

// TestConverterOutOfOrderSample checks what is written for an out-of-order data
// point: one with an earlier timestamp than a data point of the same series that
// was already written. For example, a late batch arrives after a newer one. Its
// sample is skipped, but its start timestamp and exemplar are still written.
func TestConverterOutOfOrderSample(t *testing.T) {
	// Two data points of the same counter. The second one (100s) is older than the
	// first one (200s).
	input := `{
		"resource_metrics": [{
			"scope_metrics": [{
				"metrics": [{
					"name": "http_requests_total",
					"sum": {
						"aggregation_temporality": 2,
						"is_monotonic": true,
						"data_points": [
							{ "start_time_unix_nano": 50000000000, "time_unix_nano": 200000000000, "as_double": 20,
							  "exemplars": [{ "time_unix_nano": 200000000000, "as_double": 1, "trace_id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" }] },
							{ "start_time_unix_nano": 60000000000, "time_unix_nano": 100000000000, "as_double": 15,
							  "exemplars": [{ "time_unix_nano": 300000000000, "as_double": 2, "trace_id": "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb" }] }
						]
					}
				}]
			}]
		}]
	}`

	payload, err := (&pmetric.JSONUnmarshaler{}).UnmarshalMetrics([]byte(input))
	require.NoError(t, err)

	app := &recordingAppender{}
	l := util.TestAlloyLogger(t)
	conv := convert.New(l.Slog(), appenderAppendable{Inner: app}, convert.Options{
		EnableStartTimestampZeroIngestion: true,
	})
	require.NoError(t, conv.ConsumeMetrics(t.Context(), payload))

	var calls []string
	for _, s := range app.samples {
		calls = append(calls, fmt.Sprintf("%s t=%d", s.method, s.t))
	}
	require.Equal(t, []string{
		"append_st_zero t=200000", "append t=200000", "append_exemplar t=200000",
		// The second data point is out of order.
		"append_st_zero t=100000", "append_exemplar t=300000",
	}, calls)
}

type recordedSample struct {
	method string
	labels string
	t, st  int64
	v      float64
}

// recordingAppender records the order and arguments of append calls so tests
// can assert start-timestamp zero-sample injection.
type recordingAppender struct {
	samples []recordedSample
}

var _ storage.Appender = (*recordingAppender)(nil)

func (a *recordingAppender) Append(_ storage.SeriesRef, l labels.Labels, t int64, v float64) (storage.SeriesRef, error) {
	a.samples = append(a.samples, recordedSample{method: "append", labels: l.String(), t: t, v: v})
	return 0, nil
}

func (a *recordingAppender) AppendSTZeroSample(_ storage.SeriesRef, l labels.Labels, t, st int64) (storage.SeriesRef, error) {
	a.samples = append(a.samples, recordedSample{method: "append_st_zero", labels: l.String(), t: t, st: st})
	return 0, nil
}

func (a *recordingAppender) AppendHistogram(_ storage.SeriesRef, l labels.Labels, t int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	a.samples = append(a.samples, recordedSample{method: "append_histogram", labels: l.String(), t: t})
	return 0, nil
}

func (a *recordingAppender) AppendHistogramSTZeroSample(_ storage.SeriesRef, l labels.Labels, t, st int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	a.samples = append(a.samples, recordedSample{method: "append_histogram_st_zero", labels: l.String(), t: t, st: st})
	return 0, nil
}

func (a *recordingAppender) AppendExemplar(_ storage.SeriesRef, l labels.Labels, e exemplar.Exemplar) (storage.SeriesRef, error) {
	a.samples = append(a.samples, recordedSample{method: "append_exemplar", labels: l.String(), t: e.Ts, v: e.Value})
	return 0, nil
}

func (a *recordingAppender) UpdateMetadata(storage.SeriesRef, labels.Labels, metadata.Metadata) (storage.SeriesRef, error) {
	return 0, nil
}

func (a *recordingAppender) Commit() error                     { return nil }
func (a *recordingAppender) Rollback() error                   { return nil }
func (a *recordingAppender) SetOptions(*storage.AppendOptions) {}
