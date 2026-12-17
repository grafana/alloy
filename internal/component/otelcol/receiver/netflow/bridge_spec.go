// Package netflow provides an otelcol.receiver.netflow component.
package netflow

import (
	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/netflowreceiver"
)

//go:generate go run github.com/grafana/alloy/internal/cmd/otelbridgegen

// Input for bridge_gen.go.
var _ = bridge.Receiver[netflowreceiver.Config]{
	Name:      "otelcol.receiver.netflow",
	Stability: featuregate.StabilityExperimental,
	Factory:   netflowreceiver.NewFactory,
	Signals:   bridge.Logs,
}
