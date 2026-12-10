package build

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/prometheus/exporter/windows"
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/static/integrations/windows_exporter"
)

func (b *ConfigBuilder) appendWindowsExporter(config *windows_exporter.Config, instanceKey *string) discovery.Exports {
	args := toWindowsExporter(config, b.diags)
	return b.appendExporterBlock(args, config.Name(), instanceKey, "windows")
}

// Splits a string such as "example1,example2"
// into a list such as []string{"example1", "example2"}.
func split(collectorList string) []string {
	if collectorList == "" {
		return []string{}
	}
	return strings.Split(collectorList, ",")
}

// This behavior is copied from getDefaultPath() function in:
// windows_exporter@v0.27.4-0.20241010144849-a0f6d3bcf9a4\pkg\collector\textfile\textfile.go
func getDefaultTextFileConfig() windows_exporter.TextFileConfig {
	execPath, _ := os.Executable()
	return windows_exporter.TextFileConfig{
		TextFileDirectory: filepath.Join(filepath.Dir(execPath), "textfile_inputs"),
	}
}

func toWindowsExporter(config *windows_exporter.Config, diags *diag.Diagnostics) *windows.Arguments {
	reportRemovedFilters(config, diags)

	// In order to support the rename of text_file block to textfile,
	// we need to leave them both as nil in the Arguments default, but that breaks
	// the behavior of the syntax token builder encodeFields function checking for default values
	var textfile *windows.TextFileConfig
	if !reflect.DeepEqual(config.TextFile, getDefaultTextFileConfig()) {
		textfile = &windows.TextFileConfig{
			Directories: split(config.TextFile.TextFileDirectory),
		}
	}

	return &windows.Arguments{
		EnabledCollectors: split(config.EnabledCollectors),
		Dfsr: windows.DfsrConfig{
			SourcesEnabled: split(config.Dfsr.SourcesEnabled),
		},
		Exchange: windows.ExchangeConfig{
			EnabledList: split(config.Exchange.EnabledList),
		},
		Filetime: windows.FiletimeConfig{
			FilePatterns: config.Filetime.FilePatterns,
		},
		IIS: windows.IISConfig{
			AppExclude:  config.IIS.AppExclude,
			AppInclude:  config.IIS.AppInclude,
			SiteExclude: config.IIS.SiteExclude,
			SiteInclude: config.IIS.SiteInclude,
		},
		LogicalDisk: windows.LogicalDiskConfig{
			Include:     config.LogicalDisk.Include,
			Exclude:     config.LogicalDisk.Exclude,
			EnabledList: split(config.LogicalDisk.EnabledList),
		},
		MSSQL: windows.MSSQLConfig{
			EnabledClasses: split(config.MSSQL.EnabledClasses),
		},
		MSCluster: windows.MSClusterConfig{
			EnabledList: split(config.MSCluster.EnabledList),
		},
		NetFramework: windows.NetFrameworkConfig{
			EnabledList: split(config.NetFramework.EnabledList),
		},
		PerformanceCounter: windows.PerformanceCounterConfig{
			Objects: config.PerformanceCounter.Objects,
		},
		PhysicalDisk: windows.PhysicalDiskConfig{
			Exclude: config.PhysicalDisk.Exclude,
			Include: config.PhysicalDisk.Include,
		},
		Printer: windows.PrinterConfig{
			Exclude: config.Printer.Exclude,
			Include: config.Printer.Include,
		},
		Process: windows.ProcessConfig{
			Exclude:                config.Process.Exclude,
			Include:                config.Process.Include,
			EnableIISWorkerProcess: config.Process.EnableIISWorkerProcess,
			CounterVersion:         config.Process.CounterVersion,
		},
		ScheduledTask: windows.ScheduledTaskConfig{
			Exclude: config.ScheduledTask.Exclude,
			Include: config.ScheduledTask.Include,
		},
		Service: windows.ServiceConfig{
			Include: config.Service.Include,
			Exclude: config.Service.Exclude,
		},
		SMB: windows.SMBConfig{
			EnabledList: split(config.SMB.EnabledList),
		},
		SMBClient: windows.SMBClientConfig{
			EnabledList: split(config.SMBClient.EnabledList),
		},
		SMTP: windows.SMTPConfig{
			Exclude: config.SMTP.Exclude,
			Include: config.SMTP.Include,
		},
		TextFile: textfile,
		TCP: windows.TCPConfig{
			EnabledList: split(config.TCP.EnabledList),
		},
		Time: windows.TimeConfig{
			EnabledList: split(config.Time.EnabledList),
		},
		DNS: windows.DNSConfig{
			EnabledList: split(config.DNS.EnabledList),
		},
		Update: windows.UpdateConfig{
			Online:         config.Update.Online,
			ScrapeInterval: config.Update.ScrapeInterval,
		},
		Net: toNetConfig(config),
	}
}

// toNetConfig converts the net block. Alloy has no network block, so the
// include and exclude of a static network block go to the net block.
func toNetConfig(config *windows_exporter.Config) windows.NetConfig {
	net := windows.NetConfig{
		Include:     config.Net.Include,
		Exclude:     config.Net.Exclude,
		EnabledList: split(config.Net.EnabledList),
	}
	if config.Network.Include != "" {
		net.Include = config.Network.Include
	}
	if config.Network.Exclude != "" {
		net.Exclude = config.Network.Exclude
	}
	return net
}

// reportRemovedFilters reports the blacklist and whitelist fields. Alloy does
// not support them, so the converter drops them.
func reportRemovedFilters(config *windows_exporter.Config, diags *diag.Diagnostics) {
	removed := []struct {
		field, value, replacement string
	}{
		{"iis.app_blacklist", config.IIS.AppBlackList, "iis.app_exclude"},
		{"iis.app_whitelist", config.IIS.AppWhiteList, "iis.app_include"},
		{"iis.site_blacklist", config.IIS.SiteBlackList, "iis.site_exclude"},
		{"iis.site_whitelist", config.IIS.SiteWhiteList, "iis.site_include"},
		{"logical_disk.blacklist", config.LogicalDisk.BlackList, "logical_disk.exclude"},
		{"logical_disk.whitelist", config.LogicalDisk.WhiteList, "logical_disk.include"},
		{"network.blacklist", config.Network.BlackList, "net.exclude"},
		{"network.whitelist", config.Network.WhiteList, "net.include"},
		{"process.blacklist", config.Process.BlackList, "process.exclude"},
		{"process.whitelist", config.Process.WhiteList, "process.include"},
		{"smtp.blacklist", config.SMTP.BlackList, "smtp.exclude"},
		{"smtp.whitelist", config.SMTP.WhiteList, "smtp.include"},
	}
	for _, r := range removed {
		if r.value == "" {
			continue
		}
		diags.Add(diag.SeverityLevelWarn, fmt.Sprintf("The windows_exporter %s field is not supported and was not converted. Use %s instead.", r.field, r.replacement))
	}
}
