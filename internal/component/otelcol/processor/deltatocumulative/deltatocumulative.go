// Package deltatocumulative provides an otelcol.processor.deltatocumulative
// component.
package deltatocumulative

import (
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/deltatocumulativeprocessor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	bridge.RegisterProcessor(deltatocumulativeprocessor.NewFactory(), bridge.ProcessorOptions[deltatocumulativeprocessor.Config]{
		// The upstream type is delta_to_cumulative, but Alloy has always used
		// the name without underscores.
		Name:      "otelcol.processor.deltatocumulative",
		Stability: featuregate.StabilityExperimental,
	})
}

// Arguments configures the otelcol.processor.deltatocumulative component.
type Arguments = bridge.ProcessorArguments[deltatocumulativeprocessor.Config]
