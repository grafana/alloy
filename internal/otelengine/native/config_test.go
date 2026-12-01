package native

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.yaml.in/yaml/v3"

	"github.com/grafana/alloy/internal/component"
	_ "github.com/grafana/alloy/internal/component/loki/process"
	lokisourcefile "github.com/grafana/alloy/internal/component/loki/source/file"
	lokiwrite "github.com/grafana/alloy/internal/component/loki/write"
	"github.com/grafana/alloy/syntax"
)

// These tests show that a native component reads the same settings from
// collector YAML as from Alloy syntax: the YAML gives the same Go struct,
// with the same defaults, including in repeated blocks, and the same
// validation.

func decodeYAML(t *testing.T, name, src string) (any, error) {
	t.Helper()
	reg, ok := component.Get(name)
	require.True(t, ok)
	nc, err := newNativeComponent(reg)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(src), &raw))
	cfg := newConfig(nc.configType)
	err = cfg.Unmarshal(confmap.NewFromStringMap(raw))
	return cfg.value.Elem().Interface(), err
}

func TestConfig_MatchesAlloySyntax(t *testing.T) {
	t.Run("loki.write", func(t *testing.T) {
		actual, err := decodeYAML(t, "loki.write", `
endpoint:
  - url: http://loki:3100/loki/api/v1/push
    batch_wait: 2s
    batch_size: 2MiB
    bearer_token: token
    queue_config:
      capacity: 20MiB
  - url: http://other:3100/loki/api/v1/push
external_labels:
  cluster: c
wal:
  enabled: true
`)
		require.NoError(t, err)

		var expected lokiwrite.Arguments
		require.NoError(t, syntax.Unmarshal([]byte(`
			endpoint {
				url          = "http://loki:3100/loki/api/v1/push"
				batch_wait   = "2s"
				batch_size   = "2MiB"
				bearer_token = "token"
				queue_config {
					capacity = "20MiB"
				}
			}
			endpoint {
				url = "http://other:3100/loki/api/v1/push"
			}
			external_labels = { cluster = "c" }
			wal {
				enabled = true
			}
		`), &expected))
		require.Equal(t, expected, actual)
	})

	t.Run("loki.source.file", func(t *testing.T) {
		actual, err := decodeYAML(t, "loki.source.file", `
targets:
  - __path__: /var/log/*.log
    job: app
file_match:
  enabled: true
decompression:
  enabled: true
  format: gz
`)
		require.NoError(t, err)

		var expected lokisourcefile.Arguments
		require.NoError(t, syntax.Unmarshal([]byte(`
			forward_to = []
			targets    = [{__path__ = "/var/log/*.log", job = "app"}]
			file_match {
				enabled = true
			}
			decompression {
				enabled = true
				format  = "gz"
			}
		`), &expected))
		require.Equal(t, expected.Config, actual)
	})
}

func TestConfig_Errors(t *testing.T) {
	tests := []struct {
		name, component, yaml, err string
	}{
		{"missing targets", "loki.source.file", `file_match: {enabled: true}`, `missing required setting "targets"`},
		{"no config at all", "loki.source.file", ``, `missing required setting "targets"`},
		{"endpoint without url", "loki.write", `endpoint: [{batch_wait: 1s}]`, `missing required setting "url"`},
		{"no endpoint", "loki.write", `external_labels: {a: b}`, "at least one endpoint must be configured"},
		{"invalid nested block", "loki.source.file", `{targets: [], file_match: {sync_period: 0s}}`, "sync period must be greater than 0"},
		{"unknown setting", "loki.write", `{endpoint: [{url: "http://a"}], retry: true}`, "retry"},
		{"invalid value", "loki.source.file", `{targets: [], on_positions_file_error: nope}`, "unknown OnPositionsFileError value: nope"},
		{"invalid target", "loki.source.file", `{targets: [{port: 1}]}`, `target label "port" must be a string`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeYAML(t, tc.component, tc.yaml)
			require.ErrorContains(t, err, tc.err)
		})
	}
}

type requiredInner struct {
	URL string `mapstructure:"url"`
}

func (requiredInner) RequiredFields() []string { return []string{"url"} }

type requiredSquashed struct {
	Name string `mapstructure:"name"`
}

func (requiredSquashed) RequiredFields() []string { return []string{"name"} }

type requiredConfig struct {
	requiredSquashed `mapstructure:",squash"`

	Endpoint requiredInner  `mapstructure:"endpoint"`
	Optional *requiredInner `mapstructure:"optional"`
}

func (requiredConfig) RequiredFields() []string { return []string{"endpoint"} }

func TestDecode_RequiredFields(t *testing.T) {
	tests := []struct {
		name  string
		input map[string]any
		err   string
	}{
		{name: "all set", input: map[string]any{"name": "a", "endpoint": map[string]any{"url": "u"}}},
		{name: "empty value", input: map[string]any{"name": "", "endpoint": map[string]any{"url": ""}}},
		{name: "no config at all", input: nil, err: `missing required setting "endpoint"`},
		{name: "missing block", input: map[string]any{"name": "a"}, err: `missing required setting "endpoint"`},
		{name: "missing in block", input: map[string]any{"name": "a", "endpoint": map[string]any{}}, err: `missing required setting "url"`},
		{name: "missing squashed", input: map[string]any{"endpoint": map[string]any{"url": "u"}}, err: `missing required setting "name"`},
		{
			// A required setting inside a block applies only when the block is set.
			name:  "optional block unset",
			input: map[string]any{"name": "a", "endpoint": map[string]any{"url": "u"}},
		},
		{
			name:  "optional block set",
			input: map[string]any{"name": "a", "endpoint": map[string]any{"url": "u"}, "optional": map[string]any{}},
			err:   `missing required setting "url"`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var cfg requiredConfig
			err := decode(tc.input, reflect.ValueOf(&cfg))
			if tc.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.err)
			}
		})
	}
}

func TestNewNativeComponent(t *testing.T) {
	for _, tc := range []struct {
		name, otelType string
		kind           kind
		config         reflect.Type
	}{
		{"loki.source.file", "loki_source_file", kindReceiver, reflect.TypeFor[lokisourcefile.Config]()},
		{"loki.write", "loki_write", kindExporter, reflect.TypeFor[lokiwrite.Arguments]()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg, _ := component.Get(tc.name)
			nc, err := newNativeComponent(reg)
			require.NoError(t, err)
			require.Equal(t, tc.otelType, nc.otelType.String())
			require.Equal(t, tc.kind, nc.kind)
			require.Equal(t, tc.config, nc.configType)
		})
	}

	t.Run("a component that still uses alloy tags for its settings", func(t *testing.T) {
		reg, _ := component.Get("loki.process")
		_, err := newNativeComponent(reg)
		require.ErrorContains(t, err, "isn't supported in the OTel Engine")
	})
}
