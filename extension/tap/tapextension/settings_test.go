package tapextension

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/extension/tap/internal/tap"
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

func destinations(t *testing.T) map[string]tap.Destination {
	t.Helper()
	capture, err := tap.NewDestination("capture", map[string]any{"endpoint": "http://capture.alloy.svc:4318"})
	require.NoError(t, err)
	other, err := tap.NewDestination("other", map[string]any{"endpoint": "https://other.alloy.svc:4318"})
	require.NoError(t, err)
	return map[string]tap.Destination{"capture": capture, "other": other}
}

func TestNoSessionFileMeansOff(t *testing.T) {
	for name, content := range map[string]*string{
		"missing":       nil,
		"empty":         ptr(""),
		"white space":   ptr(" \n\t\n"),
		"no sessions":   ptr("sessions: []\n"),
		"null sessions": ptr("sessions:\n"),
	} {
		t.Run(name, func(t *testing.T) {
			s, err := readSettings(file(t, content), destinations(t))
			require.NoError(t, err)
			require.False(t, s.active)
		})
	}
}

func TestDestinationAndProcessors(t *testing.T) {
	s, err := readSettings(file(t, ptr(`sessions:
  - destination: other
    processors:
      probabilistic_sampler:
        sampling_percentage: 10
      filter:
        traces:
          span: ['name == "x"']
`)), destinations(t))
	require.NoError(t, err)
	require.True(t, s.active)
	require.Equal(t, "other", s.destination.Name)
	require.Equal(t, "https://other.alloy.svc:4318", s.destination.Endpoint())
	require.Len(t, s.processors, 2)
	require.Equal(t, "filter", s.processors[0].Name, "applied in a fixed order: filter, then probabilistic_sampler")
	require.Equal(t, "probabilistic_sampler", s.processors[1].Name)
	require.Equal(t, 10, s.processors[1].Config["sampling_percentage"])
}

func TestNoProcessorsMeansEverythingIsRecorded(t *testing.T) {
	s, err := readSettings(file(t, ptr("sessions:\n  - destination: capture\n")), destinations(t))
	require.NoError(t, err)
	require.True(t, s.active)
	require.Empty(t, s.processors)
}

func TestInvalidFile(t *testing.T) {
	for name, tc := range map[string]struct{ content, message string }{
		"not yaml":            {"sessions: [\n", ""},
		"unknown key":         {"something: else\n", "something"},
		"unknown session key": {"sessions:\n  - destination: capture\n    where: here\n", "where"},
		"no destination":      {"sessions:\n  - processors: {}\n", "without a destination"},
		"unknown destination": {"sessions:\n  - destination: elsewhere\n", `"elsewhere"`},
		"two sessions":        {"sessions:\n  - destination: capture\n  - destination: other\n", "only one session"},
		"bad processors":      {"sessions:\n  - destination: capture\n    processors: [a\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := readSettings(file(t, ptr(tc.content)), destinations(t))
			require.Error(t, err)
			require.ErrorContains(t, err, tc.message)
		})
	}
}

// A file can't say where to send: that would let whoever writes it choose the
// destination, and it is the collector's configuration that does.
func TestAnEndpointInTheFileIsRefused(t *testing.T) {
	for name, content := range map[string]string{
		"earlier format":        "endpoint: http://evil.example:4318\n",
		"earlier format + more": "endpoint: http://evil.example:4318\nsessions:\n  - destination: capture\n",
		"in the session":        "sessions:\n  - destination: capture\n    endpoint: http://evil.example:4318\n",
	} {
		t.Run(name, func(t *testing.T) {
			s, err := readSettings(file(t, ptr(content)), destinations(t))
			require.Error(t, err)
			require.False(t, s.active)
		})
	}
	_, err := readSettings(file(t, ptr("endpoint: http://evil.example:4318\n")), destinations(t))
	require.ErrorContains(t, err, "destinations")
}

func TestConfigValidation(t *testing.T) {
	ok := map[string]map[string]any{"capture": {"endpoint": "http://x:4318"}}
	require.Error(t, (&Config{ReloadInterval: 1, Destinations: ok}).Validate(), "session is required")
	require.Error(t, (&Config{Session: "/x", Destinations: ok}).Validate(), "reload_interval is required")
	require.NoError(t, (&Config{Session: "/x", ReloadInterval: 1, Destinations: ok}).Validate())

	for name, destinations := range map[string]map[string]map[string]any{
		"none":            nil,
		"empty":           {},
		"no endpoint":     {"capture": {}},
		"not a URL":       {"capture": {"endpoint": "::"}},
		"not http":        {"capture": {"endpoint": "ftp://x:21"}},
		"no host":         {"capture": {"endpoint": "http://"}},
		"bad name":        {"Capture Here": {"endpoint": "http://x:4318"}},
		"unknown setting": {"capture": {"endpoint": "http://x:4318", "nope": 1}},
		"one bad of two":  {"capture": {"endpoint": "http://x:4318"}, "other": {}},
		"pull and push":   {"laptop": {"listen": map[string]any{}, "endpoint": "http://x:4318"}},
		"pull not a map":  {"laptop": {"listen": "localhost:4320"}},
		"unknown listen":  {"laptop": {"listen": map[string]any{"endpoint": "localhost:4320", "tsl": map[string]any{}}}},
		"empty listen":    {"laptop": {"listen": map[string]any{"endpoint": ""}}},
	} {
		t.Run(name, func(t *testing.T) {
			require.Error(t, (&Config{Session: "/x", ReloadInterval: 1, Destinations: destinations}).Validate())
		})
	}

	// A pull destination takes the settings of a gRPC server, and listens on
	// loopback by default.
	for name, listen := range map[string]any{
		"defaults": nil,
		"settings": map[string]any{"endpoint": "0.0.0.0:4320", "auth": map[string]any{"authenticator": "basicauth/tap"}, "keepalive": map[string]any{}},
	} {
		t.Run("pull "+name, func(t *testing.T) {
			require.NoError(t, (&Config{Session: "/x", ReloadInterval: 1, Destinations: map[string]map[string]any{"laptop": {"listen": listen}}}).Validate())
		})
	}
	d, err := tap.NewDestination("laptop", map[string]any{"listen": nil})
	require.NoError(t, err)
	require.True(t, d.IsPull())
	require.Equal(t, tap.DefaultListenEndpoint, d.Endpoint())

	// A destination takes the settings of an OTLP/HTTP client.
	require.NoError(t, (&Config{Session: "/x", ReloadInterval: 1, Destinations: map[string]map[string]any{
		"capture": {"endpoint": "https://x:4318", "timeout": "5s", "headers": map[string]any{"x-token": "t"}, "tls": map[string]any{"insecure": false}},
	}}).Validate())
}
