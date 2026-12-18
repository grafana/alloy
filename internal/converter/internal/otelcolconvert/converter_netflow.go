package otelcolconvert

import (
	"fmt"

	"github.com/grafana/alloy/internal/component/otelcol/receiver/netflow"
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/netflowreceiver"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
)

func init() {
	converters = append(converters, netflowReceiver{})
}

type netflowReceiver struct{}

func (netflowReceiver) Factory() component.Factory {
	return netflowreceiver.NewFactory()
}

func (netflowReceiver) InputComponentName() string {
	if true {
		panic("test")
	}
	return "otelcol.receiver.netflow"
}

func (netflowReceiver) ConvertAndAppend(state *State, id componentstatus.InstanceID, cfg component.Config) diag.Diagnostics {
	var diags diag.Diagnostics

	label := state.AlloyComponentLabel()

	args := toOtelcolReceivernetflow(cfg.(*netflowreceiver.Config))
	block := common.NewBlockWithOverride([]string{"otelcol", "receiver", "netflow"}, label, args)

	diags.Add(
		diag.SeverityLevelInfo,
		fmt.Sprintf("Converted %s into %s", StringifyInstanceID(id), StringifyBlock(block)),
	)

	state.Body().AppendBlock(block)
	return diags
}

func toOtelcolReceivernetflow(cfg *netflowreceiver.Config) *netflow.Arguments {
	args := &netflow.Arguments{
		DebugMetrics: common.DefaultValue[netflow.Arguments]().DebugMetrics,
		Output:       &netflow.ConsumerArguments{},
		Scheme:       cfg.Scheme,
		Port:         cfg.Port,
		Sockets:      cfg.Sockets,
		Workers:      cfg.Workers,
		Hostname:     cfg.Hostname,
		QueueSize:    cfg.QueueSize,
		SendRaw:      cfg.SendRaw,
	}

	return args
}
