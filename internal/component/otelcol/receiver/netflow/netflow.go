package netflow

import (
	"fmt"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolConfig "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/receiver"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/syntax"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/netflowreceiver"
	collectorComponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/pipeline"
)

func init() {
	component.Register(component.Registration{
		Name:      "otelcol.receiver.netflow",
		Stability: featuregate.StabilityExperimental,
		Args:      Arguments{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			factory := netflowreceiver.NewFactory()
			return receiver.New(opts, factory, args.(Arguments))
		},
	})
}

var (
	_ receiver.Arguments = (*Arguments)(nil)
	_ syntax.Defaulter   = (*Arguments)(nil)
	_ syntax.Validator   = (*Arguments)(nil)
)

type Arguments struct {
	// Scheme used to process incoming data
	Scheme string `alloy:"scheme,attr,optional"`

	// Hostname sets the address to listen on for packets
	Hostname string `alloy:"hostname,attr,optional"`

	// Port sets the port to listen on for packets
	Port int `alloy:"port,attr,optional"`

	// Sockets sets the number of sockets used when listening
	Sockets int `alloy:"sockets,attr,optional"`

	// Workers sets the number of workers used to decode incoming flow messages
	Workers int `alloy:"workers,attr,optional"`

	// QueueSize is the size of the incoming netflow packets queue
	QueueSize int `alloy:"queue_size,attr,optional"`

	// SendRaw chooses whether to send raw flow messages instead of parsing them
	SendRaw bool `alloy:"send_raw,attr,optional"`

	// DebugMetrics configures component internal metrics. Optional.
	DebugMetrics otelcolConfig.DebugMetricsArguments `alloy:"debug_metrics,block,optional"`

	// Output configures where to send received data. Required.
	Output *ConsumerArguments `alloy:"output,block"`
}

func (a *Arguments) Validate() error {
	if a.Port <= 0 {
		return fmt.Errorf("port must be greater than 0")
	}
	return nil
}

func (a *Arguments) SetToDefault() {
	// Follow the default of the upstream receiver, so an upstream change doesn't leave a stale value.
	upstream := netflowreceiver.NewFactory().CreateDefaultConfig().(*netflowreceiver.Config)
	a.Scheme = upstream.Scheme
	a.Port = upstream.Port
	a.Sockets = upstream.Sockets
	a.Workers = upstream.Workers
	a.Hostname = upstream.Hostname
	a.SendRaw = upstream.SendRaw
	a.DebugMetrics.SetToDefault()
}

type ConsumerArguments struct {
	Logs []otelcol.Consumer `alloy:"logs,attr,optional"`
}

func (a Arguments) Convert() (collectorComponent.Config, error) {
	cfg := netflowreceiver.NewFactory().CreateDefaultConfig().(*netflowreceiver.Config)
	cfg.Scheme = a.Scheme
	cfg.Port = a.Port
	cfg.Sockets = a.Sockets
	cfg.Workers = a.Workers
	cfg.Hostname = a.Hostname
	cfg.SendRaw = a.SendRaw
	return cfg, nil
}

func (a Arguments) DebugMetricsConfig() otelcolConfig.DebugMetricsArguments {
	return a.DebugMetrics
}

func (a Arguments) Exporters() map[pipeline.Signal]map[collectorComponent.ID]collectorComponent.Component {
	return nil
}

func (a Arguments) Extensions() map[collectorComponent.ID]collectorComponent.Component {
	return nil
}

func (a Arguments) NextConsumers() *otelcol.ConsumerArguments {
	return &otelcol.ConsumerArguments{
		Logs: a.Output.Logs,
	}
}
