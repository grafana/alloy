package pipelinetest

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestPipelines(t *testing.T) {
	runPipelineTests(t, "tests")
}

// runPipelineTests runs the test.yaml in each subdirectory of dir.
func runPipelineTests(t *testing.T, dir string) {
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)

	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}

		name := entry.Name()
		path := filepath.Join(dir, name, "test.yaml")

		_, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		require.NoError(t, err)

		t.Run(name, func(t *testing.T) {
			// The zero value means go test has no deadline.
			deadline, _ := t.Deadline()

			bb, err := os.ReadFile(path)
			require.NoError(t, err)

			var schema TestSchema
			dec := yaml.NewDecoder(bytes.NewReader(bb))
			dec.KnownFields(true)
			require.NoError(t, dec.Decode(&schema))
			require.NoError(t, RunTest(t.Context(), schema, TestConfig{DataPath: t.TempDir(), WorkDir: t.TempDir(), Deadline: deadline}))
		})
	}
}
