package fixture

import (
	"github.com/grafana/alloy/internal/cmd/otelbridgegen/testdata/upstream"
	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
)

var _ = bridge.Receiver[upstream.Config]{
	Name:      "otelcol.receiver.fixture",
	Stability: featuregate.StabilityExperimental,
	Factory:   upstream.NewFactory,
	Signals:   bridge.Logs | bridge.Traces,
	Unexposed: map[string]string{"cache": "a pointer block"},
}
