package netflow_test

import (
	"testing"

	"github.com/grafana/alloy/internal/component/otelcol/receiver/netflow"
	"github.com/grafana/alloy/syntax"
	"github.com/open-telemetry/opentelemetry-collector-contrib/receiver/netflowreceiver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestConfig(t *testing.T) {
	alloyCfg := `
    workers = 5
		output {
		}
	`
	var args netflow.Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.NoError(t, err)
	require.NoError(t, args.Validate())

	comCfg, err := args.Convert()
	require.NoError(t, err)

	netflowCfg, ok := comCfg.(*netflowreceiver.Config)
	require.True(t, ok)

	assert.Equal(t, "netflow", netflowCfg.Scheme)
	assert.Equal(t, 5, netflowCfg.Workers)
}

func TestConfigDefault(t *testing.T) {
	args := netflow.Arguments{}
	args.SetToDefault()

	fCfg, err := args.Convert()
	require.NoError(t, err)
	// Canary for the upstream defaults. If this fails, a contrib bump changed one:
	// document it, then update these values.
	assert.Equal(t, &netflowreceiver.Config{
		Scheme:    "netflow",
		Hostname:  "",
		Port:      2055,
		Sockets:   1,
		Workers:   2,
		QueueSize: 1000,
		SendRaw:   false,
	}, fCfg)

	assert.NoError(t, args.Validate())

	// An empty port is invalid.
	args.Scheme = "netflow"
	require.NoError(t, args.Validate())
	args.Port = 0
	assert.Error(t, args.Validate())
}
