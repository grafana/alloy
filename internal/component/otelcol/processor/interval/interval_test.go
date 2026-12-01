package interval_test

import (
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/intervalprocessor"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/processor/interval"
	"github.com/grafana/alloy/internal/component/otelcol/processor/processortest"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

// TestDecode also covers output and debug_metrics, which every bridged
// processor shares. The other bridged processors' tests leave them out.
func TestDecode(t *testing.T) {
	args := func(set func(*interval.Arguments)) interval.Arguments {
		var a interval.Arguments
		a.SetToDefault()
		a.Output = &otelcol.ConsumerArguments{}
		set(&a)
		return a
	}

	syntaxtest.TestDecode(t, []syntaxtest.Case[interval.Arguments]{
		{
			Name: "every setting",
			Config: `
				interval = "30s"

				passthrough {
					gauge   = true
					summary = true
				}

				output {
					metrics = []
					logs    = []
					traces  = []
				}

				debug_metrics {
					disable_high_cardinality_metrics = false
					level                            = "basic"
				}
			`,
			Expected: args(func(a *interval.Arguments) {
				a.Config.Interval = 30 * time.Second
				a.Config.PassThrough = intervalprocessor.PassThrough{Gauge: true, Summary: true}
				a.Output = &otelcol.ConsumerArguments{
					Metrics: []otelcol.Consumer{},
					Logs:    []otelcol.Consumer{},
					Traces:  []otelcol.Consumer{},
				}
				a.DebugMetrics = otelcolCfg.DebugMetricsArguments{Level: otelcolCfg.LevelBasic}
			}),
		},
		{
			Name: "the upstream name of passthrough",
			Config: `
				pass_through { gauge = true }
				output {}
			`,
			Expected: args(func(a *interval.Arguments) {
				a.Config.PassThrough.Gauge = true
			}),
		},
		{
			Name: "both names of passthrough",
			Config: `
				passthrough  { gauge = true }
				pass_through { gauge = true }
				output {}
			`,
			Error: `"passthrough" and "pass_through" are two names for the same setting; use only one`,
		},
		{
			Name:   "missing output",
			Config: `interval = "30s"`,
			Error:  `missing required block "output"`,
		},
	})
}

const gaugeJSON = `{
	"resourceMetrics": [{
		"scopeMetrics": [{
			"metrics": [{
				"name": "temperature",
				"gauge": { "dataPoints": [{ "asDouble": 21.5, "timeUnixNano": "1000000" }] }
			}]
		}]
	}]
}`

// TestEndToEnd runs the bridged upstream processor as an Alloy component.
// Gauges are configured to pass through, so the gauge arrives unchanged right
// away instead of after the one-hour interval.
func TestEndToEnd(t *testing.T) {
	var args interval.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(`
		interval = "1h"
		passthrough { gauge = true }
		output {}
	`), &args))

	signal := processortest.NewMetricSignal(gaugeJSON, gaugeJSON)
	args.Output = signal.MakeOutput()

	l := util.TestLogger(t)
	ctrl, err := componenttest.NewControllerFromID(l, "otelcol.processor.interval")
	require.NoError(t, err)

	processortest.TestRunProcessor(processortest.ProcessorRunConfig{
		Ctx:        componenttest.TestContext(t),
		T:          t,
		Args:       args,
		TestSignal: signal,
		Ctrl:       ctrl,
		L:          l,
	})
}
