package beyla

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/syntax"
)

func TestConfigComponent_ExportsItsArguments(t *testing.T) {
	var args ConfigArguments
	require.NoError(t, syntax.Unmarshal([]byte(`
		log_level = "debug"
		discovery {
			instrument {
				name       = "payments"
				open_ports = "8080"
			}
		}
	`), &args))

	var exports ConfigExports
	_, err := NewConfig(component.Options{
		OnStateChange: func(e component.Exports) { exports = e.(ConfigExports) },
	}, args)
	require.NoError(t, err)

	exported := exports.Config.Config
	require.NotNil(t, exported)
	require.Equal(t, "debug", exported.LogLevel)
	require.Equal(t, "payments", exported.Discovery.Instrument[0].Name)
}

func TestConfigArguments_Unsupported(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		wantErr string
	}{
		{"output", `output {}`, "unrecognized"},
		{"configs", `configs = []`, "unrecognized"},
		{"deprecated top-level attribute", `debug = true`, "unrecognized"},
		{"deprecated block", `discovery { services { open_ports = "80" } }`, "beyla.config doesn't support the deprecated discovery.services"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args ConfigArguments

			require.ErrorContains(t, syntax.Unmarshal([]byte(tt.config), &args), tt.wantErr)
		})
	}
}
