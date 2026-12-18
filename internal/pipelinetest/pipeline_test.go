package pipelinetest

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// linuxOnly lists the tests whose fixtures (procfs, sysfs) only work on Linux.
var linuxOnly = map[string]bool{
	"prometheus-exporter-unix":        true,
	"prometheus-exporter-unix-edited": true,
}

func TestPipelines(t *testing.T) {
	entries, err := os.ReadDir("tests")
	require.NoError(t, err)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		name := entry.Name()
		path := filepath.Join("tests", name, "test.yaml")

		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		require.NoError(t, err)

		t.Run(name, func(t *testing.T) {
			if linuxOnly[name] && runtime.GOOS != "linux" {
				t.Skip("test relies on Linux-only fixtures")
			}

			bb, err := os.ReadFile(path)
			require.NoError(t, err)

			var schema TestSchema
			require.NoError(t, yaml.Unmarshal(bb, &schema))
			require.NoError(t, RunTest(t.Context(), schema, TestConfig{DataPath: t.TempDir()}))
		})
	}
}
