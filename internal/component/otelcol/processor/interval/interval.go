// Package interval provides an otelcol.processor.interval component.
package interval

import (
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/intervalprocessor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	bridge.RegisterProcessor(intervalprocessor.NewFactory(), bridge.ProcessorOptions[intervalprocessor.Config]{
		Stability: featuregate.StabilityExperimental,
		// Alloy has always called this block "passthrough".
		AlloyNames: map[string]string{"pass_through": "passthrough"},
	})
}

// Arguments configures the otelcol.processor.interval component.
type Arguments = bridge.ProcessorArguments[intervalprocessor.Config]
