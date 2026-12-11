package beylaconfig

import (
	"testing"

	"github.com/grafana/alloy/integration-tests/k8s/deps"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

const namespace = "test-beyla-config"

// TestBeylaConfig runs beyla.ebpf with most of its arguments set. It checks
// that Beyla accepts the generated configuration and still instruments the
// Mimir pod. Beyla exits at startup when it rejects a value, for example a
// value of the wrong type. Alloy's unit tests only check that the keys exist.
//
// The configuration skips arguments that depend on the kernel or on other
// systems, such as network flows, GeoIP databases and the Kubernetes
// kubeconfig path.
func TestBeylaConfig(t *testing.T) {
	ns := deps.NewNamespace(deps.NamespaceOptions{
		Name:   namespace,
		Labels: map[string]string{"alloy-integration-test": "true"},
	})
	mimir := deps.NewMimir(deps.MimirOptions{Namespace: ns.Name()})
	alloy := deps.NewAlloy(deps.AlloyOptions{
		Namespace:  ns.Name(),
		Release:    "alloy-test-beyla-config",
		ConfigPath: "./config/config.alloy",
		ValuesPath: "./config/alloy-values.yaml",
	})
	harness.Setup(t, harness.Options{
		Dependencies: []harness.Dependency{ns, mimir, alloy},
	})

	// Beyla serves this metric only after it loads its configuration.
	t.Run("BeylaStarted", func(t *testing.T) {
		mimir.AssertMetricNames(t, "beyla-config", []string{"beyla_internal_build_info"})
	})

	// The discovery settings, such as min_process_age and poll_interval, still find the process.
	t.Run("Metrics", func(t *testing.T) {
		mimir.AssertMetricNamesWithLabels(t, "beyla-config", []string{
			"http_server_request_duration_seconds_count",
			"http_server_request_duration_seconds_sum",
		}, map[string]string{
			"service_name":        "mimir",
			"k8s_namespace_name":  namespace,
			"k8s_deployment_name": "mimir",
		})
	})

	t.Run("Traces", func(t *testing.T) {
		mimir.AssertMetricNamesWithLabels(t, "beyla-config-traces", []string{
			"traces_span_metrics_calls_total",
		}, map[string]string{"service_name": "mimir"})
	})
}
