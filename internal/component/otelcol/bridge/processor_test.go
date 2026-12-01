package bridge_test

import (
	"testing"

	"github.com/stretchr/testify/require"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	otelprocessor "go.opentelemetry.io/collector/processor"

	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/syntax"
)

type presenceRetry struct {
	Enabled bool `mapstructure:"enabled"`
}

type presenceRule struct {
	Match string `mapstructure:"match"`
}

// presenceConfig is like upstream configs, such as filterprocessor's, whose
// Unmarshal method depends on which settings are set, not only on their values.
type presenceConfig struct {
	Mode    string         `mapstructure:"mode"`
	Retry   presenceRetry  `mapstructure:"retry"`
	Rules   []presenceRule `mapstructure:"rules"`
	ModeSet bool           `mapstructure:"-"`
}

func (c *presenceConfig) Unmarshal(conf *confmap.Conf) error {
	c.ModeSet = conf.IsSet("mode")
	return conf.Unmarshal(c)
}

var presenceFactory = otelprocessor.NewFactory(otelcomponent.MustNewType("presence_test"), func() otelcomponent.Config {
	return &presenceConfig{Mode: "auto", Retry: presenceRetry{Enabled: true}}
})

func init() {
	bridge.RegisterProcessor(presenceFactory, bridge.ProcessorOptions[presenceConfig]{Stability: featuregate.StabilityExperimental})
}

// A bridged processor builds its config the way the Collector does. Only the
// first step differs:
//
//	Collector: YAML text  ──YAML parser──▶ map ──confmap, onto the defaults──▶ Config
//	Alloy:     Alloy text ──BlockMap─────▶ map ──confmap, onto the defaults──▶ Config
//
// Upstream code, such as presenceConfig.Unmarshal, runs in the confmap step,
// so it sees only the settings the user wrote. That's why leaving mode out
// isn't the same as setting it to its default, in both the Collector and Alloy.
func TestProcessorArguments_DecodesLikeTheCollector(t *testing.T) {
	tests := []struct {
		name   string
		yaml   string
		alloy  string
		expect presenceConfig
	}{
		{
			name: "mode is left out",
			yaml: `
retry:
  enabled: false
rules:
  - match: a
  - match: b
`,
			alloy: `
				retry {
					enabled = false
				}
				rules { match = "a" }
				rules { match = "b" }
			`,
			expect: presenceConfig{
				Mode:  "auto",
				Retry: presenceRetry{Enabled: false},
				Rules: []presenceRule{{Match: "a"}, {Match: "b"}},
			},
		},
		{
			name:   "mode is set to its default",
			yaml:   `mode: auto`,
			alloy:  `mode = "auto"`,
			expect: presenceConfig{Mode: "auto", Retry: presenceRetry{Enabled: true}, ModeSet: true},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			// The Collector: YAML text to a map, then confmap onto the defaults.
			retrieved, err := confmap.NewRetrievedFromYAML([]byte(tc.yaml))
			require.NoError(t, err)
			conf, err := retrieved.AsConf()
			require.NoError(t, err)
			fromCollector := presenceFactory.CreateDefaultConfig().(*presenceConfig)
			require.NoError(t, conf.Unmarshal(fromCollector))
			require.Equal(t, tc.expect, *fromCollector)

			// Alloy: Alloy text to a BlockMap, which is the same map.
			var blockMap syntax.BlockMap
			require.NoError(t, syntax.Unmarshal([]byte(tc.alloy), &blockMap))
			require.Equal(t, conf.ToStringMap(), map[string]any(blockMap))

			// The bridge runs confmap on that map, so it builds the same Config.
			var args bridge.ProcessorArguments[presenceConfig]
			require.NoError(t, syntax.Unmarshal([]byte(tc.alloy+"\noutput {}"), &args))
			require.Equal(t, tc.expect, args.Config)
		})
	}
}
