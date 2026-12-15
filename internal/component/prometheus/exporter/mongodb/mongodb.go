package mongodb

import (
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/prometheus/exporter"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/static/integrations"
	"github.com/grafana/alloy/internal/static/integrations/mongodb_exporter"
	"github.com/grafana/alloy/syntax/alloytypes"
	config_util "github.com/prometheus/common/config"
)

func init() {
	component.Register(component.Registration{
		Name:      "prometheus.exporter.mongodb",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   exporter.Exports{},

		Build: exporter.New(createExporter, "mongodb"),
	})
}

func createExporter(opts component.Options, args component.Arguments) (integrations.Integration, string, error) {
	a := args.(Arguments)
	defaultInstanceKey := opts.ID // if cannot resolve instance key, use the component ID
	return integrations.NewIntegrationWithInstanceKey(opts.Logger, a.Convert(), defaultInstanceKey)
}

type Arguments struct {
	URI                      alloytypes.Secret `alloy:"mongodb_uri,attr"`
	CompatibleMode           bool              `alloy:"compatible_mode,attr,optional"`
	CollectAll               bool              `alloy:"collect_all,attr,optional"`
	DirectConnect            bool              `alloy:"direct_connect,attr,optional"`
	DiscoveringMode          bool              `alloy:"discovering_mode,attr,optional"`
	CurrentopSlowTime        time.Duration     `alloy:"currentop_slow_time,attr,optional"`
	EnableDBStats            bool              `alloy:"enable_db_stats,attr,optional"`
	EnableDBStatsFreeStorage bool              `alloy:"enable_db_stats_free_storage,attr,optional"`
	EnableDiagnosticData     bool              `alloy:"enable_diagnostic_data,attr,optional"`
	EnableReplicasetStatus   bool              `alloy:"enable_replicaset_status,attr,optional"`
	EnableReplicasetConfig   bool              `alloy:"enable_replicaset_config,attr,optional"`
	EnableCurrentopMetrics   bool              `alloy:"enable_currentop_metrics,attr,optional"`
	EnableTopMetrics         bool              `alloy:"enable_top_metrics,attr,optional"`
	EnableIndexStats         bool              `alloy:"enable_index_stats,attr,optional"`
	EnableCollStats          bool              `alloy:"enable_coll_stats,attr,optional"`
	EnableProfile            bool              `alloy:"enable_profile,attr,optional"`
	EnableShards             bool              `alloy:"enable_shards,attr,optional"`
	EnableFCV                bool              `alloy:"enable_fcv,attr,optional"`
	EnablePBMMetrics         bool              `alloy:"enable_pbm_metrics,attr,optional"`
	CollStatsNamespaces      []string          `alloy:"collstats_colls,attr,optional"`
	CollStatsLimit           int               `alloy:"collstats_limit,attr,optional"`
	IndexStatsCollections    []string          `alloy:"indexstats_colls,attr,optional"`
	GlobalConnPool           bool              `alloy:"global_conn_pool,attr,optional"`
	ProfileTimeTS            int               `alloy:"profile_time_ts,attr,optional"`
}

func (a *Arguments) Convert() *mongodb_exporter.Config {
	return &mongodb_exporter.Config{
		URI:                      config_util.Secret(a.URI),
		CompatibleMode:           a.CompatibleMode,
		CollectAll:               a.CollectAll,
		DirectConnect:            a.DirectConnect,
		DiscoveringMode:          a.DiscoveringMode,
		CurrentopSlowTime:        a.CurrentopSlowTime,
		EnableDBStats:            a.EnableDBStats,
		EnableDBStatsFreeStorage: a.EnableDBStatsFreeStorage,
		EnableDiagnosticData:     a.EnableDiagnosticData,
		EnableReplicasetStatus:   a.EnableReplicasetStatus,
		EnableReplicasetConfig:   a.EnableReplicasetConfig,
		EnableCurrentopMetrics:   a.EnableCurrentopMetrics,
		EnableTopMetrics:         a.EnableTopMetrics,
		EnableIndexStats:         a.EnableIndexStats,
		EnableCollStats:          a.EnableCollStats,
		EnableProfile:            a.EnableProfile,
		EnableShards:             a.EnableShards,
		EnableFCV:                a.EnableFCV,
		EnablePBMMetrics:         a.EnablePBMMetrics,
		CollStatsNamespaces:      a.CollStatsNamespaces,
		CollStatsLimit:           a.CollStatsLimit,
		IndexStatsCollections:    a.IndexStatsCollections,
		GlobalConnPool:           a.GlobalConnPool,
		ProfileTimeTS:            a.ProfileTimeTS,
	}
}

// SetToDefault sets the default values for the Arguments.
func (a *Arguments) SetToDefault() {
	a.DirectConnect = false
	a.CompatibleMode = true
	a.CollectAll = true
	a.DiscoveringMode = false
	// Same default as upstream collector https://github.com/percona/mongodb_exporter/blob/43a703c25d752b910e4457428a0cded0f9c5962d/main.go#L80
	a.CurrentopSlowTime = 1 * time.Minute
	a.EnableDBStats = false
	a.EnableDBStatsFreeStorage = false
	a.EnableDiagnosticData = false
	a.EnableReplicasetStatus = false
	a.EnableReplicasetConfig = false
	a.EnableCurrentopMetrics = false
	a.EnableTopMetrics = false
	a.EnableIndexStats = false
	a.EnableCollStats = false
	a.EnableProfile = false
	a.EnableShards = false
	a.EnableFCV = false
	a.EnablePBMMetrics = false
	a.CollStatsLimit = 0
	a.GlobalConnPool = false
	// Same default as upstream collector. The profile collector is disabled when this is 0.
	a.ProfileTimeTS = 30
}
