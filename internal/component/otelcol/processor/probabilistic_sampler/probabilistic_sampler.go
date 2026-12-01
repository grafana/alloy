// Package probabilistic_sampler provides an otelcol.processor.probabilistic_sampler component.
package probabilistic_sampler

import (
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/probabilisticsamplerprocessor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	bridge.RegisterProcessor(probabilisticsamplerprocessor.NewFactory(), bridge.ProcessorOptions[probabilisticsamplerprocessor.Config]{
		Stability: featuregate.StabilityGenerallyAvailable,
	})
}

// Arguments configures the otelcol.processor.probabilistic_sampler component.
type Arguments = bridge.ProcessorArguments[probabilisticsamplerprocessor.Config]
