package unix

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestValidateRegexps(t *testing.T) {
	tests := []struct {
		name    string
		block   string
		attr    string
		wantErr string
	}{
		{name: "arp exclude", block: "arp", attr: "device_exclude"},
		{name: "arp include", block: "arp", attr: "device_include"},
		{name: "disk exclude", block: "disk", attr: "device_exclude"},
		{name: "disk include", block: "disk", attr: "device_include"},
		{name: "ethtool exclude", block: "ethtool", attr: "device_exclude"},
		{name: "ethtool include", block: "ethtool", attr: "device_include"},
		{name: "ethtool metrics", block: "ethtool", attr: "metrics_include"},
		{name: "filesystem fs types", block: "filesystem", attr: "fs_types_exclude"},
		{name: "filesystem mount points", block: "filesystem", attr: "mount_points_exclude"},
		{name: "hwmon exclude", block: "hwmon", attr: "chip_exclude"},
		{name: "hwmon include", block: "hwmon", attr: "chip_include"},
		{name: "netclass", block: "netclass", attr: "ignored_devices"},
		{name: "netdev exclude", block: "netdev", attr: "device_exclude"},
		{name: "netdev include", block: "netdev", attr: "device_include"},
		{name: "netstat", block: "netstat", attr: "fields"},
		{name: "powersupply", block: "powersupply", attr: "ignored_supplies"},
		{name: "systemd exclude", block: "systemd", attr: "unit_exclude"},
		{name: "systemd include", block: "systemd", attr: "unit_include"},
		{name: "tapestats", block: "tapestats", attr: "ignored_devices"},
		{name: "vmstat", block: "vmstat", attr: "fields"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			field := tc.block + "." + tc.attr

			var args Arguments
			err := syntax.Unmarshal([]byte(tc.block+" {\n"+tc.attr+" = \"(\"\n}"), &args)
			require.ErrorContains(t, err, field)

			// Valid and empty patterns pass.
			for _, valid := range []string{"", "^eth[0-9]+$", ".+"} {
				err := syntax.Unmarshal([]byte(tc.block+" {\n"+tc.attr+" = \""+valid+"\"\n}"), &args)
				require.NoError(t, err, "pattern %q", valid)
			}
		})
	}
}

func TestValidateDefaults(t *testing.T) {
	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(``), &args))
}
