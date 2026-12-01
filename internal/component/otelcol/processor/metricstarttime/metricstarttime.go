// Package metricstarttime provides an otelcol.processor.metric_start_time
// component.
package metricstarttime

import (
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/metricstarttimeprocessor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	bridge.RegisterProcessor(metricstarttimeprocessor.NewFactory(), bridge.ProcessorOptions[metricstarttimeprocessor.Config]{
		// The upstream type is metricstarttime, but Alloy has always used
		// underscores.
		Name:      "otelcol.processor.metric_start_time",
		Stability: featuregate.StabilityGenerallyAvailable,
	})
}

// Arguments configures the otelcol.processor.metric_start_time component.
type Arguments = bridge.ProcessorArguments[metricstarttimeprocessor.Config]
