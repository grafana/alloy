package metricstarttime_test

import (
	"testing"
	"time"

	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/processor/metricstarttime"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

func TestDecode(t *testing.T) {
	var expected metricstarttime.Arguments
	expected.SetToDefault()
	expected.Output = &otelcol.ConsumerArguments{}
	expected.Config.Strategy = "start_time_metric"
	expected.Config.GCInterval = time.Hour
	expected.Config.StartTimeMetricRegex = "^.+_process_start_time_seconds$"

	syntaxtest.TestDecode(t, []syntaxtest.Case[metricstarttime.Arguments]{
		{
			Name: "every setting",
			Config: `
				strategy                = "start_time_metric"
				gc_interval             = "1h"
				start_time_metric_regex = "^.+_process_start_time_seconds$"
				output {}
			`,
			Expected: expected,
		},
		{
			Name:   "unknown strategy",
			Config: `strategy = "nope"` + "\n" + `output {}`,
			Error:  `"nope" is not a valid strategy`,
		},
	},
		// Covered by the otelcol.processor.interval test.
		syntaxtest.IgnoreType[otelcol.ConsumerArguments](),
		syntaxtest.IgnoreType[otelcolCfg.DebugMetricsArguments](),
	)
}
