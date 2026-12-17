package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/packages"
)

var update = flag.Bool("update", false, "rewrite the golden file")

var (
	golden          = filepath.Join("testdata", "receiver", "bridge_gen.go.golden")
	converterGolden = filepath.Join("testdata", "receiver", "converter_gen.go.golden")
)

// fixture copies testdata/receiver into a throwaway package inside testdata,
// so its imports resolve in this module. A non-empty spec replaces spec.go.
func fixture(t *testing.T, spec string) string {
	t.Helper()
	//nolint:usetesting // t.TempDir is outside the module, where the fixture imports don't resolve.
	dir, err := os.MkdirTemp("testdata", "scratch-")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	b, err := os.ReadFile(filepath.Join("testdata", "receiver", "spec.go"))
	require.NoError(t, err)
	if spec != "" {
		b = []byte(spec)
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "spec.go"), b, 0o644))
	return dir
}

func TestGolden(t *testing.T) {
	dir := fixture(t, "")
	got, _, err := generateDir(dir)
	require.NoError(t, err)
	require.Equal(t, "converter_upstream_gen.go", got.converterName)
	// The converter imports the fixture, whose scratch name changes each run.
	conv := []byte(strings.ReplaceAll(string(got.converter), filepath.ToSlash(dir), "testdata/receiver"))
	for path, src := range map[string][]byte{golden: got.component, converterGolden: conv} {
		if *update {
			require.NoError(t, os.WriteFile(path, src, 0o644))
		}
		want, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, string(want), string(src), path)
	}
}

// The golden output has to build, which a string comparison can't show. The
// converter golden only builds inside otelcolconvert, so the netflow
// receiver's generated converter stands in for it.
func TestGoldenCompiles(t *testing.T) {
	dir := fixture(t, "")
	b, err := os.ReadFile(golden)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, genFile), b, 0o644))

	pkgs, err := packages.Load(&packages.Config{Mode: packages.NeedName | packages.NeedTypes | packages.NeedImports | packages.NeedDeps, Dir: dir}, ".")
	require.NoError(t, err)
	require.Len(t, pkgs, 1)
	require.Empty(t, pkgs[0].Errors)
}

// A bridge_gen.go that is garbage or doesn't type-check must not affect the output.
func TestRegenerateOverBrokenFile(t *testing.T) {
	want, err := os.ReadFile(golden)
	require.NoError(t, err)
	for name, content := range map[string]string{
		"garbage":    "package fixture\n\nthis is not Go {{{",
		"type error": "package fixture\n\nfunc (a Arguments) Nope() int { return undefined }\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := fixture(t, "")
			require.NoError(t, os.WriteFile(filepath.Join(dir, genFile), []byte(content), 0o644))
			require.NoError(t, run(dir, t.TempDir()))
			got, err := os.ReadFile(filepath.Join(dir, genFile))
			require.NoError(t, err)
			require.Equal(t, string(want), string(got))
		})
	}
}

func TestErrors(t *testing.T) {
	spec, err := os.ReadFile(filepath.Join("testdata", "receiver", "spec.go"))
	require.NoError(t, err)
	tests := []struct {
		name, old, new, wantErr string
	}{
		{"unsupported upstream field", `"cache": "a pointer block"`, ``, `upstream field "cache" is a *github.com/grafana/alloy/internal/cmd/otelbridgegen/testdata/upstream.Cache, which isn't supported yet`},
		{"stale Unexposed entry", `"cache": "a pointer block"`, `"cache": "a pointer block", "gone": "removed upstream"`, `stale Unexposed entry "gone"`},
		{"Unexposed entry without a reason", `"cache": "a pointer block"`, `"cache": " "`, `keys and reasons must be non-empty`},
		{"no signals", "\tSignals:   bridge.Logs | bridge.Traces,\n", "", `needs Name, Stability, Factory and Signals`},
		{"unknown field", "\tSignals:", "\tRename: nil,\n\tSignals:", `unknown bridge.Receiver field Rename`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Contains(t, string(spec), tt.old)
			_, _, err := generateDir(fixture(t, strings.Replace(string(spec), tt.old, tt.new, 1)))
			require.ErrorContains(t, err, tt.wantErr)
		})
	}
}
