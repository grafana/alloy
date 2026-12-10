package snmp

import (
	"testing"
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/syntax"

	"github.com/prometheus/common/model"
	"github.com/prometheus/snmp_exporter/config"
	"github.com/stretchr/testify/require"
)

func TestUnmarshalAlloy(t *testing.T) {
	alloyCfg := `
		config_file = "modules.yml"
		config_merge_strategy = "replace"
		concurrency = 2

		target "network_switch_1" {
			address = "192.168.1.2"
			module = "if_mib"
			walk_params = "public"
			auth = "public_v2"
			snmp_context = "testcontext"
		}
		target "network_router_2" {
			address = "192.168.1.3"
			module = "system,mikrotik"
			walk_params = "private"
		}
		walk_param "private" {
			retries = 1
		}
		walk_param "public" {
			retries = 2
		}
		walk_param "unset" {
			max_repetitions = 10
		}
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.NoError(t, err)
	require.Equal(t, 2, args.SnmpConcurrency)
	require.Equal(t, "replace", args.ConfigMergeStrategy)
	require.Equal(t, "modules.yml", args.ConfigFile)
	require.Equal(t, 2, len(args.Targets))

	require.Contains(t, "network_switch_1", args.Targets[0].Name)
	require.Contains(t, "192.168.1.2", args.Targets[0].Target)
	require.Contains(t, "if_mib", args.Targets[0].Module)
	require.Contains(t, "public", args.Targets[0].WalkParams)
	require.Contains(t, "public_v2", args.Targets[0].Auth)
	require.Contains(t, "testcontext", args.Targets[0].SNMPContext)

	require.Contains(t, "network_router_2", args.Targets[1].Name)
	require.Contains(t, "192.168.1.3", args.Targets[1].Target)
	require.Contains(t, "system,mikrotik", args.Targets[1].Module)
	require.Contains(t, "private", args.Targets[1].WalkParams)
	require.Empty(t, args.Targets[1].Auth)

	require.Equal(t, 3, len(args.WalkParams))

	require.Contains(t, "private", args.WalkParams[0].Name)
	require.Equal(t, new(1), args.WalkParams[0].Retries)
	require.Contains(t, "public", args.WalkParams[1].Name)
	require.Equal(t, new(2), args.WalkParams[1].Retries)
	require.Contains(t, "unset", args.WalkParams[2].Name)
	require.Nil(t, args.WalkParams[2].Retries)
}

func TestUnmarshalAlloyTargets(t *testing.T) {
	alloyCfg := `
		config_file = "modules.yml"
		targets = [
			{
				"name" = "network_switch_1", 
				"address" = "192.168.1.2", 
				"module" = "if_mib",
				"walk_params" = "public",
				"auth" = "public_v2",
			},
			{
				"name" = "network_router_2", 
				"address" = "192.168.1.3", 
				"module" = "mikrotik",
				"walk_params" = "private",
			},
		  ]
		walk_param "private" {
			retries = 1
		}
		walk_param "public" {
			retries = 2
		}		
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.NoError(t, err)
	require.Equal(t, 1, args.SnmpConcurrency)
	require.Equal(t, "modules.yml", args.ConfigFile)
	require.Equal(t, 2, len(args.TargetsList))

	require.Contains(t, "network_switch_1", args.TargetsList[0]["name"])
	require.Contains(t, "192.168.1.2", args.TargetsList[0]["address"])
	require.Contains(t, "if_mib", args.TargetsList[0]["module"])
	require.Contains(t, "public", args.TargetsList[0]["walk_params"])
	require.Contains(t, "public_v2", args.TargetsList[0]["auth"])

	require.Contains(t, "network_router_2", args.TargetsList[1]["name"])
	require.Contains(t, "192.168.1.3", args.TargetsList[1]["address"])
	require.Contains(t, "mikrotik", args.TargetsList[1]["module"])
	require.Contains(t, "private", args.TargetsList[1]["walk_params"])
	require.Empty(t, args.TargetsList[1]["auth"])

	require.Equal(t, 2, len(args.WalkParams))

	require.Contains(t, "private", args.WalkParams[0].Name)
	require.Equal(t, new(1), args.WalkParams[0].Retries)
	require.Contains(t, "public", args.WalkParams[1].Name)
	require.Equal(t, new(2), args.WalkParams[1].Retries)
}

func TestConvertConfig(t *testing.T) {
	args := Arguments{
		ConfigFile: "modules.yml",
		Targets:    TargetBlock{{Name: "network_switch_1", Target: "192.168.1.2", Module: "if_mib"}},
		WalkParams: WalkParams{{Name: "public", Retries: new(2)}},
	}

	res := args.Convert()
	require.Equal(t, []string{"modules.yml"}, res.SnmpConfigFiles)
	require.Equal(t, 1, len(res.SnmpTargets))
	require.Equal(t, "network_switch_1", res.SnmpTargets[0].Name)
}

func TestConfigLabels(t *testing.T) {
	lbls := map[string]string{"env": "dev"}
	args := Arguments{
		ConfigFile: "modules.yml",
		Targets:    TargetBlock{{Name: "network_switch_1", Target: "192.168.1.2", Module: "if_mib", Labels: lbls}},
		WalkParams: WalkParams{{Name: "public", Retries: new(2)}},
	}

	res := args.Convert()
	require.Equal(t, []string{"modules.yml"}, res.SnmpConfigFiles)
	require.Equal(t, 1, len(res.SnmpTargets))
	require.Equal(t, "network_switch_1", res.SnmpTargets[0].Name)
	require.Equal(t, res.SnmpTargets[0].Labels["env"], "dev")
}

func TestConvertConfigWithInlineConfig(t *testing.T) {
	args := Arguments{
		ConfigStruct: config.Config{Modules: map[string]*config.Module{"if_mib": {Walk: []string{"1.3.6.1.2.1.2"}}}},
		Targets:      TargetBlock{{Name: "network_switch_1", Target: "192.168.1.2", Module: "if_mib"}},
		WalkParams:   WalkParams{{Name: "public", Retries: new(2)}},
	}

	res := args.Convert()
	require.Equal(t, 1, len(res.SnmpTargets))
	require.Equal(t, "network_switch_1", res.SnmpTargets[0].Name)
	require.Equal(t, 1, len(res.SnmpConfig.Modules))
}

func TestConvertTargets(t *testing.T) {
	targets := TargetBlock{{
		Name:        "network_switch_1",
		Target:      "192.168.1.2",
		Module:      "if_mib",
		Auth:        "public_v2",
		SNMPContext: "testcontext",
	}}

	res := targets.Convert()
	require.Equal(t, 1, len(res))
	require.Equal(t, "network_switch_1", res[0].Name)
	require.Equal(t, "192.168.1.2", res[0].Target)
	require.Equal(t, "if_mib", res[0].Module)
	require.Equal(t, "public_v2", res[0].Auth)
	require.Equal(t, "testcontext", res[0].SNMPContext)
}

func TestConvertTargetsList(t *testing.T) {
	targets := TargetsList{
		{
			"name":        "network_switch_1",
			"address":     "192.168.1.2",
			"module":      "if_mib",
			"auth":        "public_v2",
			"walk_params": "1.3.6.1.2.1.2",
		},
	}

	res := targets.Convert()
	require.Equal(t, 1, len(res))
	require.Equal(t, "network_switch_1", res[0].Name)
	require.Equal(t, "192.168.1.2", res[0].Target)
	require.Equal(t, "if_mib", res[0].Module)
	require.Equal(t, "public_v2", res[0].Auth)
	require.Equal(t, "1.3.6.1.2.1.2", res[0].WalkParams)
}

func TestConvertTargetsListWithLabels(t *testing.T) {
	targets := TargetsList{
		{
			"name":        "network_switch_1",
			"address":     "192.168.1.2",
			"module":      "if_mib",
			"auth":        "public_v2",
			"walk_params": "1.3.6.1.2.1.2",
			"env":         "dev",
			"app":         "falcon",
		},
	}

	res := targets.Convert()
	require.Equal(t, 1, len(res))
	require.Equal(t, "network_switch_1", res[0].Name)
	require.Equal(t, "192.168.1.2", res[0].Target)
	require.Equal(t, "if_mib", res[0].Module)
	require.Equal(t, "public_v2", res[0].Auth)
	require.Equal(t, "1.3.6.1.2.1.2", res[0].WalkParams)
	require.Len(t, res[0].Labels, 2)
	require.Equal(t, "dev", res[0].Labels["env"])
	require.Equal(t, "falcon", res[0].Labels["app"])
}

func TestConvertTargetsListAlternativeAddress(t *testing.T) {
	targets := TargetsList{
		{
			"name":        "network_switch_1",
			"address":     "192.168.1.2",
			"__address__": "192.168.1.3",
			"module":      "if_mib",
			"auth":        "public_v2",
			"walk_params": "1.3.6.1.2.1.2",
		},
	}

	res := targets.Convert()
	require.Equal(t, 1, len(res))
	require.Equal(t, "network_switch_1", res[0].Name)
	require.Equal(t, "192.168.1.2", res[0].Target)
	require.Equal(t, "if_mib", res[0].Module)
	require.Equal(t, "public_v2", res[0].Auth)
	require.Equal(t, "1.3.6.1.2.1.2", res[0].WalkParams)
}

func TestConvertTargetsListAddressOverride(t *testing.T) {
	targets := TargetsList{
		{
			"name":        "network_switch_1",
			"__address__": "192.168.1.2",
			"module":      "if_mib",
			"auth":        "public_v2",
			"walk_params": "1.3.6.1.2.1.2",
		},
	}

	res := targets.Convert()
	require.Equal(t, 1, len(res))
	require.Equal(t, "network_switch_1", res[0].Name)
	require.Equal(t, "192.168.1.2", res[0].Target)
	require.Equal(t, "if_mib", res[0].Module)
	require.Equal(t, "public_v2", res[0].Auth)
	require.Equal(t, "1.3.6.1.2.1.2", res[0].WalkParams)
}

func TestValidateTargetMissingName(t *testing.T) {
	alloyCfg := `
		config_file = "modules.yml"
		targets = [
			{
				"address" = "192.168.1.2", 
				"module" = "if_mib",
				"walk_params" = "public",
				"auth" = "public_v2",
			},
		  ]		
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.ErrorContains(t, err, "all targets must have a `name`")
}

func TestValidateTargetMissingAddress(t *testing.T) {
	alloyCfg := `
		config_file = "modules.yml"
		targets = [
			{
				"name" = "t1",
				"module" = "if_mib",
				"walk_params" = "public",
				"auth" = "public_v2",
			},
		  ]		
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.ErrorContains(t, err, "all targets must have an `address`")
}

func TestValidateTargetsMutualExclusivity(t *testing.T) {
	alloyCfg := `
		config_file = "modules.yml"
		targets = [
			{
				"name" = "t1",
				"address" = "192.168.1.2", 
				"module" = "if_mib",
				"walk_params" = "public",
				"auth" = "public_v2",
			},
		  ]		
		target "t2" {
			address = "192.168.1.3"
			module = "mikrotik"
			walk_params = "private"
		}
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.ErrorContains(t, err, "the block `target` and the attribute `targets` are mutually exclusive")
}

func TestConvertWalkParams(t *testing.T) {
	walkParams := WalkParams{{
		Name:                    "public",
		MaxRepetitions:          uint32(10),
		Retries:                 new(3),
		Timeout:                 time.Duration(5),
		UseUnconnectedUDPSocket: true,
	}, {
		Name: "unset",
	}}

	res := walkParams.Convert()
	require.Equal(t, 2, len(res))
	require.Equal(t, uint32(10), res["public"].MaxRepetitions)
	require.Equal(t, new(3), res["public"].Retries)
	require.Equal(t, time.Duration(5), res["public"].Timeout)
	require.Equal(t, true, res["public"].UseUnconnectedUDPSocket)
	// Unset retries stays nil so the module's own retries apply.
	require.Nil(t, res["unset"].Retries)
}

func TestBuildSNMPTargets(t *testing.T) {
	baseArgs := Arguments{
		ConfigFile: "modules.yml",
		Targets: TargetBlock{{Name: "network_switch_1", Target: "192.168.1.2", Module: "if_mib",
			WalkParams: "public", Auth: "public_v2"}},
		WalkParams: WalkParams{{Name: "public", Retries: new(2)}},
	}
	baseTarget := discovery.NewTargetFromMap(map[string]string{
		model.SchemeLabel:                   "http",
		model.MetricsPathLabel:              "component/prometheus.exporter.snmp.default/metrics",
		"instance":                          "prometheus.exporter.snmp.default",
		"job":                               "integrations/snmp",
		"__meta_agent_integration_name":     "snmp",
		"__meta_agent_integration_instance": "prometheus.exporter.snmp.default",
	})
	args := component.Arguments(baseArgs)
	targets := buildSNMPTargets(baseTarget, args)
	require.Equal(t, 1, len(targets))
	requireTargetLabel(t, targets[0], "job", "integrations/snmp/network_switch_1")
	requireTargetLabel(t, targets[0], "__param_target", "192.168.1.2")
	requireTargetLabel(t, targets[0], "__param_module", "if_mib")
	requireTargetLabel(t, targets[0], "__param_walk_params", "public")
	requireTargetLabel(t, targets[0], "__param_auth", "public_v2")
}

func TestUnmarshalAlloyWithInlineConfig(t *testing.T) {
	alloyCfg := `
		config = "{ modules: {if_mib: {walk: [1.3.6.1.2.1.2], get: [1.3.6.1.2.1.1.3.0], metrics: [{name: sysUpTime, oid: 1.3.6.1.2.1.1.3, type: gauge}]}}, auths: { public_v1: { community: public, security_level: noAuthNoPriv, auth_protocol: MD5, priv_protocol: DES, version: 1 } } }"

		target "network_switch_1" {
			address = "192.168.1.2"
			module = "if_mib"
			walk_params = "public"
			auth = "public_v1"
		}
		target "network_router_2" {
			address = "192.168.1.3"
			module = "if_mib"
			walk_params = "private"
		}
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.NoError(t, err)
	require.Equal(t, "", args.ConfigFile)
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Walk, []string{"1.3.6.1.2.1.2"})
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Get, []string{"1.3.6.1.2.1.1.3.0"})
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Name, "sysUpTime")
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Oid, "1.3.6.1.2.1.1.3")
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Type, "gauge")

	require.Equal(t, args.ConfigStruct.Auths["public_v1"].Community, config.Secret("public"))
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].SecurityLevel, "noAuthNoPriv")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].AuthProtocol, "MD5")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].PrivProtocol, "DES")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].Version, 1)

	require.Equal(t, 2, len(args.Targets))
	require.Contains(t, "network_switch_1", args.Targets[0].Name)
	require.Contains(t, "192.168.1.2", args.Targets[0].Target)
	require.Contains(t, "if_mib", args.Targets[0].Module)
	require.Contains(t, "public", args.Targets[0].WalkParams)
	require.Contains(t, "public_v1", args.Targets[0].Auth)

	require.Contains(t, "network_router_2", args.Targets[1].Name)
	require.Contains(t, "192.168.1.3", args.Targets[1].Target)
	require.Contains(t, "if_mib", args.Targets[1].Module)
	require.Contains(t, "private", args.Targets[1].WalkParams)
	require.Contains(t, "public_v2", args.Targets[1].Auth)
}
func TestUnmarshalAlloyWithMultipleInlineConfigs(t *testing.T) {
	alloyCfg := `
		configs = [
      "{ modules: {if_mib: {walk: [1.3.6.1.2.1.2], get: [1.3.6.1.2.1.1.3.0], metrics: [{name: sysUpTime, oid: 1.3.6.1.2.1.1.3, type: gauge}]}}, auths: { public_v1: { community: public, security_level: noAuthNoPriv, auth_protocol: MD5, priv_protocol: DES, version: 1 } } }",
      "{ modules: {other_mib: {walk: [1.3.6.1.2.1.2], get: [1.3.6.1.2.1.1.3.0], metrics: [{name: sysUpTimeOther, oid: 1.3.6.1.2.1.1.3, type: gauge}]}}, auths: { public_v2c: { community: public, version: 2 } } }",
    ]

		target "network_switch_1" {
			address = "192.168.1.2"
			module = "if_mib"
			walk_params = "public"
			auth = "public_v1"
		}
		target "network_router_2" {
			address = "192.168.1.3"
			module = "if_mib"
			walk_params = "private"
		}
`
	var args Arguments
	err := syntax.Unmarshal([]byte(alloyCfg), &args)
	require.NoError(t, err)
	require.Equal(t, "", args.ConfigFile)
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Walk, []string{"1.3.6.1.2.1.2"})
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Get, []string{"1.3.6.1.2.1.1.3.0"})
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Name, "sysUpTime")
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Oid, "1.3.6.1.2.1.1.3")
	require.Equal(t, args.ConfigStruct.Modules["if_mib"].Metrics[0].Type, "gauge")
	require.Equal(t, args.ConfigStruct.Modules["other_mib"].Walk, []string{"1.3.6.1.2.1.2"})
	require.Equal(t, args.ConfigStruct.Modules["other_mib"].Get, []string{"1.3.6.1.2.1.1.3.0"})
	require.Equal(t, args.ConfigStruct.Modules["other_mib"].Metrics[0].Name, "sysUpTimeOther")
	require.Equal(t, args.ConfigStruct.Modules["other_mib"].Metrics[0].Oid, "1.3.6.1.2.1.1.3")
	require.Equal(t, args.ConfigStruct.Modules["other_mib"].Metrics[0].Type, "gauge")

	require.Equal(t, args.ConfigStruct.Auths["public_v1"].Community, config.Secret("public"))
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].SecurityLevel, "noAuthNoPriv")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].AuthProtocol, "MD5")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].PrivProtocol, "DES")
	require.Equal(t, args.ConfigStruct.Auths["public_v1"].Version, 1)
	require.Equal(t, args.ConfigStruct.Auths["public_v2c"].Community, config.Secret("public"))
	require.Equal(t, args.ConfigStruct.Auths["public_v2c"].Version, 2)

	require.Equal(t, 2, len(args.Targets))
	require.Contains(t, "network_switch_1", args.Targets[0].Name)
	require.Contains(t, "192.168.1.2", args.Targets[0].Target)
	require.Contains(t, "if_mib", args.Targets[0].Module)
	require.Contains(t, "public", args.Targets[0].WalkParams)
	require.Contains(t, "public_v1", args.Targets[0].Auth)

	require.Contains(t, "network_router_2", args.Targets[1].Name)
	require.Contains(t, "192.168.1.3", args.Targets[1].Target)
	require.Contains(t, "if_mib", args.Targets[1].Module)
	require.Contains(t, "private", args.Targets[1].WalkParams)
	require.Contains(t, "public_v2", args.Targets[1].Auth)
}
func TestUnmarshalAlloyWithInvalidInlineConfig(t *testing.T) {
	var tests = []struct {
		testname      string
		cfg           string
		expectedError string
	}{
		{
			"Invalid YAML",
			`
			config = "{ auth: { public_v1: { community: public, version: 1 } }"


			target "network_switch_1" {
				address = "192.168.1.2"
				module = "if_mib"
				walk_params = "public"
				auth = "public_v2"
			}
			`,
			`invalid snmp_exporter config: yaml: line 1: did not find expected ',' or '}'`,
		},
		{
			"Invalid property",
			`
			config = "{ auths: { public_v1: { community: public, versions: 1 } } }"

			target "network_switch_1" {
				address = "192.168.1.2"
				module = "if_mib"
				walk_params = "public"
				auth = "public_v2"
			}
			`,
			"invalid snmp_exporter config: yaml: unmarshal errors:\n  line 1: field versions not found in type config.plain",
		},
		{
			"Define config and config_file",
			`
			config_file = "config"
			config = "{ auths: { public_v1: { community: public, version: 1 } } }"

			target "network_switch_1" {
				address = "192.168.1.2"
				module = "if_mib"
				walk_params = "public"
				auth = "public_v2"
			}
			`,
			`inline config and config_files are mutually exclusive`,
		},
		{
			"Define config_file and config_files",
			`
				config_file = "config.yaml"
				config_files = ["config1.yaml", "config2.yaml"]
				`,
			`config_files and config_file are mutually exclusive`,
		},
		{
			"Define configs and config",
			`
				config = "#todo"
				configs = ["#one", "#two"]
				`,
			`configs and config are mutually exclusive`,
		},
		{
			"Define configs and config_file",
			`
				configs = ["#one", "#two"]
				config_file = "config.yaml"
				`,
			`inline config and config_files are mutually exclusive`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.testname, func(t *testing.T) {
			var args Arguments
			require.EqualError(t, syntax.Unmarshal([]byte(tt.cfg), &args), tt.expectedError)
		})
	}
}

func requireTargetLabel(t *testing.T, target discovery.Target, label, expectedValue string) {
	t.Helper()
	actual, ok := target.Get(label)
	require.True(t, ok)
	require.Equal(t, expectedValue, actual)
}
