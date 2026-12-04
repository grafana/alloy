package otelcolconvert

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/confmaptest"

	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/bridge"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/token/builder"
)

// TestConformance converts every configuration in each upstream component's
// own testdata/config.yaml to Alloy syntax, decodes it back, and checks the
// result is what the Collector loads from the YAML. It runs for every bridged
// processor, so a dependency bump is checked against upstream's test cases.
func TestConformance(t *testing.T) {
	for _, p := range bridge.Processors() {
		t.Run(p.Name, func(t *testing.T) {
			path := upstreamTestdata(t, p.Factory, "config.yaml")
			if path == "" {
				t.Skip("upstream module has no testdata/config.yaml")
			}
			conf, err := confmaptest.LoadConf(path)
			require.NoError(t, err)

			// Some upstream testdata is a whole Collector configuration.
			if conf.IsSet("processors") {
				conf, err = conf.Sub("processors")
				require.NoError(t, err)
			}

			// Upstream testdata is either keyed by component ID (resource,
			// resource/2, ...) or is a single flat configuration.
			cases := map[string]*confmap.Conf{}
			for key := range conf.ToStringMap() {
				var id otelcomponent.ID
				if err := id.UnmarshalText([]byte(key)); err == nil && id.Type() == p.Factory.Type() {
					sub, err := conf.Sub(key)
					require.NoError(t, err)
					cases[key] = sub
				}
			}
			if len(cases) == 0 {
				cases[p.Factory.Type().String()] = conf
			}

			for key, sub := range cases {
				t.Run(key, func(t *testing.T) {

					expected := p.Factory.CreateDefaultConfig()
					require.NoError(t, sub.Unmarshal(expected))
					expectValid := true
					if v, ok := expected.(interface{ Validate() error }); ok {
						expectValid = v.Validate() == nil
					}

					// Upstream config -> Alloy syntax.
					f := builder.NewFile()
					f.Body().AppendFrom(p.NewArguments(expected, &otelcol.ConsumerArguments{}))
					alloySrc := f.Bytes()

					// Alloy syntax -> upstream config.
					args := p.NewArguments(p.Factory.CreateDefaultConfig(), nil)
					err = syntax.Unmarshal(alloySrc, args)
					if !expectValid {
						require.Error(t, err, "upstream rejects this config, so Alloy should too:\n%s", alloySrc)
						return
					}
					require.NoError(t, err, "Alloy syntax:\n%s", alloySrc)

					actual, err := args.Convert()
					require.NoError(t, err)
					require.Equal(t, expected, actual, "Alloy syntax:\n%s", alloySrc)
				})
			}
		})
	}
}

// upstreamTestdata returns the path of a file in the testdata directory of
// the package that provides factory, or "" if it doesn't exist.
func upstreamTestdata(t *testing.T, factory otelcomponent.Factory, name string) string {
	t.Helper()

	pkgPath := reflect.TypeOf(factory.CreateDefaultConfig()).Elem().PkgPath()
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", pkgPath).Output()
	require.NoError(t, err)
	path := filepath.Join(strings.TrimSpace(string(out)), "testdata", name)
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}
