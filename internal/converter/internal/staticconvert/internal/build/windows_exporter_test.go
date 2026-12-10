package build

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/static/integrations/windows_exporter"
)

func Test_split(t *testing.T) {
	tests := []struct {
		testName       string
		input          string
		expectedOutput []string
	}{
		{
			testName:       "multiple values",
			input:          "example1,example2",
			expectedOutput: []string{"example1", "example2"},
		},
		{
			testName:       "single value",
			input:          "example1",
			expectedOutput: []string{"example1"},
		},
		{
			testName:       "empty string",
			input:          "",
			expectedOutput: []string{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.testName, func(t *testing.T) {
			got := split(tt.input)
			require.Equal(t, tt.expectedOutput, got)
		})
	}
}

func TestToWindowsExporter_RemovedFilters(t *testing.T) {
	var diags diag.Diagnostics
	args := toWindowsExporter(&windows_exporter.Config{
		Process: windows_exporter.ProcessConfig{WhiteList: "alloy.*"},
		Network: windows_exporter.NetworkConfig{Include: "Ethernet.*", Exclude: "Loopback.*", BlackList: "vEthernet.*"},
	}, &diags)

	// The static network block goes to the net block.
	require.Equal(t, "Ethernet.*", args.Net.Include)
	require.Equal(t, "Loopback.*", args.Net.Exclude)
	// The blacklist and whitelist fields are dropped with a warning.
	require.Empty(t, args.Process.Include)
	require.Len(t, diags, 2)
	require.Contains(t, diags[0].Summary, "network.blacklist")
	require.Contains(t, diags[1].Summary, "process.whitelist")
}
