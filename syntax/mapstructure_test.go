package syntax_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
)

type upstreamTLS struct {
	Insecure bool   `mapstructure:"insecure"`
	CAFile   string `mapstructure:"ca_file"`
}

type upstreamClient struct {
	Endpoint string        `mapstructure:"endpoint"`
	Timeout  time.Duration `mapstructure:"timeout"`
	TLS      upstreamTLS   `mapstructure:"tls"`
}

type upstreamConfig struct {
	upstreamClient `mapstructure:",squash"`

	Headers map[string]string `mapstructure:"headers"`
	Rules   []upstreamRule    `mapstructure:"rules"`
}

type upstreamRule struct {
	Match string `mapstructure:"match"`
}

// wrapper mimics how an Alloy component wraps an upstream config: the upstream
// struct is squashed in using mapstructure tags, next to Alloy-only fields.
type wrapper struct {
	Config upstreamConfig `alloy:",squash"`
	Label  string         `alloy:"label,attr,optional"`
}

func (w *wrapper) SetToDefault() {
	w.Config = upstreamConfig{upstreamClient: upstreamClient{
		Timeout: 5 * time.Second,
		TLS:     upstreamTLS{CAFile: "/default/ca.pem"},
	}}
}

func TestMapstructure_Decode(t *testing.T) {
	in := `
		endpoint = "localhost:4317"
		headers  = { "X-Scope-OrgID" = "tenant" }
		label    = "alloy-only"

		tls {
			insecure = true
		}

		rules { match = "a" }
		rules { match = "b" }
	`

	var actual wrapper
	require.NoError(t, syntax.Unmarshal([]byte(in), &actual))

	require.Equal(t, wrapper{
		Config: upstreamConfig{
			upstreamClient: upstreamClient{
				Endpoint: "localhost:4317",
				Timeout:  5 * time.Second, // Default kept.
				// The nested block keeps defaults for fields it doesn't set.
				TLS: upstreamTLS{Insecure: true, CAFile: "/default/ca.pem"},
			},
			Headers: map[string]string{"X-Scope-OrgID": "tenant"},
			Rules:   []upstreamRule{{Match: "a"}, {Match: "b"}},
		},
		Label: "alloy-only",
	}, actual)
}

func TestMapstructure_DecodeErrors(t *testing.T) {
	var actual wrapper
	err := syntax.Unmarshal([]byte(`not_a_field = 1`), &actual)
	require.ErrorContains(t, err, `unrecognized attribute name "not_a_field"`)

	err = syntax.Unmarshal([]byte(`tls = {}`), &actual)
	require.ErrorContains(t, err, `"tls" must be a block, but is used as an attribute`)

	err = syntax.Unmarshal([]byte(`endpoint { }`), &actual)
	require.ErrorContains(t, err, `"endpoint" must be an attribute, but is used as a block`)
}

func TestMapstructure_Encode(t *testing.T) {
	var w wrapper
	w.SetToDefault()
	w.Config.Endpoint = "localhost:4317"
	w.Config.TLS.Insecure = true
	w.Config.Rules = []upstreamRule{{Match: "a"}}

	out, err := syntax.Marshal(w)
	require.NoError(t, err)
	// Top-level values equal to the defaults are omitted, as for alloy tags.
	require.Equal(t, `endpoint = "localhost:4317"

tls {
	insecure = true
	ca_file  = "/default/ca.pem"
}

rules {
	match = "a"
}`, string(out))
}

type requiredClient struct {
	Endpoint string        `mapstructure:"endpoint"`
	Timeout  time.Duration `mapstructure:"timeout"`
	TLS      upstreamTLS   `mapstructure:"tls"`
}

func (requiredClient) RequiredFields() []string { return []string{"endpoint", "tls"} }

func TestMapstructure_RequiredFields(t *testing.T) {
	tests := []struct {
		name   string
		config string
		err    string
	}{
		{name: "all set", config: `endpoint = "a"` + "\n" + `tls {}`},
		{name: "empty value", config: `endpoint = ""` + "\n" + `tls {}`},
		{name: "missing attribute", config: `tls {}`, err: `missing required attribute "endpoint"`},
		{name: "missing block", config: `endpoint = "a"`, err: `missing required block "tls"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var actual requiredClient
			err := syntax.Unmarshal([]byte(tt.config), &actual)
			if tt.err == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tt.err)
			}
		})
	}

	// Required settings are printed even when they're empty.
	out, err := syntax.Marshal(requiredClient{})
	require.NoError(t, err)
	require.Equal(t, "endpoint = \"\"\n\ntls { }", string(out))
}

func TestBlockMap(t *testing.T) {
	in := `
		endpoint = "localhost:4317"
		tls {
			insecure = true
		}
		rules { match = "a" }
		rules { match = "b" }
	`

	var actual syntax.BlockMap
	require.NoError(t, syntax.Unmarshal([]byte(in), &actual))
	require.Equal(t, syntax.BlockMap{
		"endpoint": "localhost:4317",
		"tls":      map[string]any{"insecure": true},
		"rules": []any{
			map[string]any{"match": "a"},
			map[string]any{"match": "b"},
		},
	}, actual)

	err := syntax.Unmarshal([]byte("tls = 1\ntls {}"), &actual)
	require.ErrorContains(t, err, `"tls" is used as both an attribute and a block`)
}

// native mimics an Alloy-native component whose arguments carry only
// `mapstructure` tags, with no `alloy` tags and no opt-in option.
type native struct {
	Name    string         `mapstructure:"name"`
	Period  time.Duration  `mapstructure:"period"`
	Filters []upstreamRule `mapstructure:"filter"`
}

func TestMapstructureOnlyStruct(t *testing.T) {
	var actual native
	require.NoError(t, syntax.Unmarshal([]byte(`
		name   = "x"
		period = "5s"
		filter { match = "a" }
		filter { match = "b" }
	`), &actual))

	require.Equal(t, native{
		Name:    "x",
		Period:  5 * time.Second,
		Filters: []upstreamRule{{Match: "a"}, {Match: "b"}},
	}, actual)

	bb, err := syntax.Marshal(actual)
	require.NoError(t, err)

	var roundTrip native
	require.NoError(t, syntax.Unmarshal(bb, &roundTrip))
	require.Equal(t, actual, roundTrip)
}

type dottedBlock struct {
	Enabled bool `mapstructure:"enabled"`
}

type dotted struct {
	Inner dottedBlock `mapstructure:"inner.settings"`
}

func TestMapstructureDottedBlockName(t *testing.T) {
	var actual dotted
	require.NoError(t, syntax.Unmarshal([]byte(`inner.settings { enabled = true }`), &actual))
	require.True(t, actual.Inner.Enabled)
}

type dottedAttr struct {
	Value string `mapstructure:"a.b"`
}

func TestMapstructureDottedAttrPanics(t *testing.T) {
	require.PanicsWithValue(t,
		`syntaxtags: mapstructure name "a.b" at syntax_test.dottedAttr.Value: dotted names are only supported for blocks`,
		func() { _ = syntax.Unmarshal([]byte(`x = 1`), &dottedAttr{}) })
}

type withSecret struct {
	Content alloytypes.OptionalSecret `mapstructure:"content"`
}

// Capsule types such as secrets are structs in Go but values in Alloy, so a
// field of a capsule type must be an attribute, not a block.
func TestMapstructureCapsuleIsAttribute(t *testing.T) {
	var actual withSecret
	require.NoError(t, syntax.Unmarshal([]byte(`content = "hello"`), &actual))
	require.Equal(t, "hello", actual.Content.Value)

	bb, err := syntax.Marshal(withSecret{Content: alloytypes.OptionalSecret{IsSecret: true, Value: "hidden"}})
	require.NoError(t, err)
	require.Contains(t, string(bb), "content")
	require.NotContains(t, string(bb), "hidden")
}

// alloyOwned still uses `alloy` tags, including a required attribute.
type alloyOwned struct {
	URL     string `alloy:"url,attr"`
	Timeout string `alloy:"timeout,attr,optional"`
}

type mixedOuter struct {
	Name     string     `mapstructure:"name"`
	Endpoint alloyOwned `mapstructure:"endpoint"`
}

// A struct with `alloy` tags keeps following them when it is used from a
// mapstructure struct. Shared Alloy types can therefore be migrated one at a
// time without changing their schema for every other user.
func TestMapstructureKeepsAlloyTagsOfNestedTypes(t *testing.T) {
	var actual mixedOuter
	require.NoError(t, syntax.Unmarshal([]byte(`
		name = "x"
		endpoint { url = "http://a" }
	`), &actual))
	require.Equal(t, mixedOuter{Name: "x", Endpoint: alloyOwned{URL: "http://a"}}, actual)

	// The nested type still has its required attribute.
	err := syntax.Unmarshal([]byte(`endpoint { timeout = "1s" }`), &mixedOuter{})
	require.ErrorContains(t, err, `missing required attribute "url"`)

	// Using it from a mapstructure struct did not change it for others.
	var direct alloyOwned
	err = syntax.Unmarshal([]byte(`timeout = "1s"`), &direct)
	require.ErrorContains(t, err, `missing required attribute "url"`)
}
