package node_exporter

import (
	"fmt"
	"regexp"
)

// RegexpField describes a user supplied pattern that the node_exporter
// collectors compile with regexp.MustCompile, which panics on invalid input.
type RegexpField struct {
	// Name is the name of the field as shown to the user.
	Name string
	// Pattern is the user supplied regular expression.
	Pattern string
	// Anchored is true when node_exporter wraps the pattern as ^(?:pattern)$
	// before compiling it.
	Anchored bool
}

// ValidateRegexps checks that every pattern compiles the way node_exporter
// compiles it. It returns an error naming the first offending field.
func ValidateRegexps(fields []RegexpField) error {
	for _, f := range fields {
		p := f.Pattern
		if f.Anchored {
			p = fmt.Sprintf("^(?:%s)$", p)
		}
		if _, err := regexp.Compile(p); err != nil {
			return fmt.Errorf("invalid regular expression in %s: %w", f.Name, err)
		}
	}
	return nil
}

// Validate checks the regular expressions in the config. node_exporter
// compiles them with regexp.MustCompile, so an invalid one would panic.
func (c *Config) Validate() error {
	return ValidateRegexps([]RegexpField{
		{Name: "arp_device_exclude", Pattern: c.ArpDeviceExclude},
		{Name: "arp_device_include", Pattern: c.ArpDeviceInclude},
		{Name: "diskstats_device_exclude", Pattern: c.DiskStatsDeviceExclude},
		{Name: "diskstats_device_include", Pattern: c.DiskStatsDeviceInclude},
		{Name: "ethtool_device_exclude", Pattern: c.EthtoolDeviceExclude},
		{Name: "ethtool_device_include", Pattern: c.EthtoolDeviceInclude},
		{Name: "ethtool_metrics_include", Pattern: c.EthtoolMetricsInclude},
		{Name: "filesystem_fs_types_exclude", Pattern: c.FilesystemFSTypesExclude},
		{Name: "filesystem_mount_points_exclude", Pattern: c.FilesystemMountPointsExclude},
		{Name: "hwmon_chip_exclude", Pattern: c.HwMonChipExclude},
		{Name: "hwmon_chip_include", Pattern: c.HwMonChipInclude},
		{Name: "netclass_ignored_devices", Pattern: c.NetclassIgnoredDevices},
		{Name: "netdev_device_exclude", Pattern: c.NetdevDeviceExclude},
		{Name: "netdev_device_include", Pattern: c.NetdevDeviceInclude},
		{Name: "netstat_fields", Pattern: c.NetstatFields},
		{Name: "powersupply_ignored_supplies", Pattern: c.PowersupplyIgnoredSupplies},
		{Name: "systemd_unit_exclude", Pattern: c.SystemdUnitExclude, Anchored: true},
		{Name: "systemd_unit_include", Pattern: c.SystemdUnitInclude, Anchored: true},
		{Name: "tapestats_ignored_devices", Pattern: c.TapestatsIgnoredDevices},
		{Name: "vmstat_fields", Pattern: c.VMStatFields},
	})
}
