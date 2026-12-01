// Package groupbyattrs provides an otelcol.processor.groupbyattrs component.
package groupbyattrs

import (
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/groupbyattrsprocessor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	bridge.RegisterProcessor(groupbyattrsprocessor.NewFactory(), bridge.ProcessorOptions[groupbyattrsprocessor.Config]{
		Stability: featuregate.StabilityGenerallyAvailable,
	})
}

// Arguments configures the otelcol.processor.groupbyattrs component.
type Arguments = bridge.ProcessorArguments[groupbyattrsprocessor.Config]
