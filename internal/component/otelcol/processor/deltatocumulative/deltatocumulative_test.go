package deltatocumulative_test

import (
	"testing"
	"time"

	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/processor/deltatocumulative"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

func TestDecode(t *testing.T) {
	var expected deltatocumulative.Arguments
	expected.SetToDefault()
	expected.Output = &otelcol.ConsumerArguments{}
	expected.Config.MaxStale = time.Minute
	expected.Config.MaxStreams = 10

	syntaxtest.TestDecode(t, []syntaxtest.Case[deltatocumulative.Arguments]{
		{
			Name: "every setting",
			Config: `
				max_stale   = "1m"
				max_streams = 10
				output {}
			`,
			Expected: expected,
		},
		{
			Name:   "invalid max_stale",
			Config: `max_stale = "0s"` + "\n" + `output {}`,
			Error:  "max_stale must be a positive duration (got 0s)",
		},
	},
		// Covered by the otelcol.processor.interval test.
		syntaxtest.IgnoreType[otelcol.ConsumerArguments](),
		syntaxtest.IgnoreType[otelcolCfg.DebugMetricsArguments](),
	)
}
