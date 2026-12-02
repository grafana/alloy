package tapextension

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func file(t *testing.T, content *string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.yaml")
	if content != nil {
		require.NoError(t, os.WriteFile(path, []byte(*content), 0o600))
	}
	return path
}

func ptr(s string) *string { return &s }

func TestNoSessionFileMeansOff(t *testing.T) {
	for name, content := range map[string]*string{"missing": nil, "empty": ptr(""), "white space": ptr(" \n\t\n")} {
		t.Run(name, func(t *testing.T) {
			s, err := readSettings(file(t, content))
			require.NoError(t, err)
			require.Empty(t, s.endpoint)
		})
	}
}

func TestEndpointAndProcessors(t *testing.T) {
	s, err := readSettings(file(t, ptr(`endpoint: http://capture.alloy.svc:4318
processors:
  probabilistic_sampler:
    sampling_percentage: 10
  filter:
    traces:
      span: ['name == "x"']
`)))
	require.NoError(t, err)
	require.Equal(t, "http://capture.alloy.svc:4318", s.endpoint)
	require.Len(t, s.processors, 2)
	require.Equal(t, "filter", s.processors[0].Name, "applied in a fixed order: filter, then probabilistic_sampler")
	require.Equal(t, "probabilistic_sampler", s.processors[1].Name)
	require.Equal(t, 10, s.processors[1].Config["sampling_percentage"])
}

func TestNoProcessorsMeansEverythingIsRecorded(t *testing.T) {
	s, err := readSettings(file(t, ptr("endpoint: http://x:4318\n")))
	require.NoError(t, err)
	require.Empty(t, s.processors)
}

func TestInvalidFile(t *testing.T) {
	_, err := readSettings(file(t, ptr("endpoint: [\n")))
	require.Error(t, err)
	_, err = readSettings(file(t, ptr("something: else\n")))
	require.ErrorContains(t, err, "no endpoint")
	_, err = readSettings(file(t, ptr("endpoint: http://x:4318\nprocessors: [a\n")))
	require.Error(t, err)
}

func TestConfigValidation(t *testing.T) {
	require.Error(t, (&Config{ReloadInterval: 1}).Validate(), "session is required")
	require.Error(t, (&Config{Session: "/x"}).Validate(), "reload_interval is required")
	require.NoError(t, (&Config{Session: "/x", ReloadInterval: 1}).Validate())
}
