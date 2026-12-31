package build

import (
	"github.com/grafana/alloy/internal/component/prometheus/remote_write"
	"github.com/grafana/alloy/internal/converter/internal/common"
)

type GlobalContext struct {
	IntegrationsLabelPrefix        string
	IntegrationsRemoteWriteExports *remote_write.Exports
}

func (g *GlobalContext) InitializeIntegrationsRemoteWriteExports() {
	if g.IntegrationsRemoteWriteExports == nil {
		g.IntegrationsRemoteWriteExports = &remote_write.Exports{
			Receiver: common.ConvertAppendable{Expr: "prometheus.remote_write." + g.IntegrationsLabelPrefix + ".receiver"},
		}
	}
}
