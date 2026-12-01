package lokisourcefileotelengine

import (
	"testing"

	"github.com/grafana/alloy/integration-tests/k8s/deps"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

// TestLokiSourceFileOtelEngine reruns the loki-source-file test on the OTel
// Engine (`alloy otel`), with loki.source.file and loki.write as collector
// components. The assertions are the same as in loki-source-file, apart from
// the pod structured metadata, which only the pipeline with a transform
// processor adds.
func TestLokiSourceFileOtelEngine(t *testing.T) {
	ns := deps.NewNamespace(deps.NamespaceOptions{
		Name:   "test-loki-source-file-otel-engine",
		Labels: map[string]string{"alloy-integration-test": "true"},
	})
	target := deps.NewNamespace(deps.NamespaceOptions{Name: "file-log-producer-otel"})
	loki := deps.NewLoki(deps.LokiOptions{Namespace: ns.Name()})
	gen := deps.NewLogGen(deps.LogGenOptions{
		Namespace: target.Name(),
		Replicas:  2,
		FilePath:  "./config/test.log",
	})
	alloyOtel := deps.NewAlloyOtel(deps.AlloyOtelOptions{
		Namespace:           ns.Name(),
		CollectorConfigPath: "./config/collector.yaml",
		HostLogMount:        true,
	})
	harness.Setup(t, harness.Options{
		Dependencies: []harness.Dependency{ns, target, loki, gen, alloyOtel},
	})

	t.Run("no processor", func(t *testing.T) {
		loki.QueryLogs(t, "loki-source-file-otel-engine",
			deps.ExpectedLogResult{
				EntryCount: 20,
				Labels:     map[string]string{"namespace": target.Name()},
			},
		)
	})

	t.Run("transform processor", func(t *testing.T) {
		loki.QueryLogs(t, "loki-source-file-otel-engine-transform",
			deps.ExpectedLogResult{
				EntryCount:         10,
				Labels:             map[string]string{"namespace": target.Name()},
				StructuredMetadata: map[string]string{"pod": "log-gen-0"},
			},
			deps.ExpectedLogResult{
				EntryCount:         10,
				Labels:             map[string]string{"namespace": target.Name()},
				StructuredMetadata: map[string]string{"pod": "log-gen-1"},
			},
		)
	})
}
