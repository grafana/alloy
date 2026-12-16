package blackbox_exporter_v2

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

	integrations_v2 "github.com/grafana/alloy/internal/static/integrations/v2"
	"github.com/grafana/alloy/internal/util"
)

const testModuleYAML = `
modules:
  http_2xx:
    prober: http
    timeout: 5s
    http:
      preferred_ip_protocol: ip4
`

// probeThroughHandler runs a real http_2xx probe against a local test server
// through the v2 integration's HTTP handler, logging at the given level.
func probeThroughHandler(t *testing.T, level slog.Level, status int) string {
	t.Helper()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
	}))
	defer target.Close()

	var out bytes.Buffer
	l := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: level}))

	cfg := DefaultConfig
	cfg.BlackboxConfig = util.RawYAML(testModuleYAML)
	integration, err := cfg.NewIntegration(l, integrations_v2.Globals{})
	require.NoError(t, err)

	h, err := integration.(integrations_v2.HTTPIntegration).Handler("/")
	require.NoError(t, err)

	q := url.Values{"target": {target.URL}, "module": {"http_2xx"}}
	req := httptest.NewRequest(http.MethodGet, "/metrics?"+q.Encode(), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	want := "probe_success 1"
	if status != http.StatusOK {
		want = "probe_success 0"
	}
	require.Contains(t, rec.Body.String(), want)
	return out.String()
}

func TestHandler_ProbeLogsFollowLogLevel(t *testing.T) {
	t.Run("successful probe logs only at debug level", func(t *testing.T) {
		// A successful probe emits only debug lines upstream.
		require.Empty(t, probeThroughHandler(t, slog.LevelInfo, http.StatusOK))

		got := probeThroughHandler(t, slog.LevelDebug, http.StatusOK)
		require.Contains(t, got, "level=DEBUG")
		require.Contains(t, got, `msg="Beginning probe"`)
		require.Contains(t, got, `msg="Probe succeeded"`)
		require.Contains(t, got, "module=http_2xx")
	})

	t.Run("failed probe logs errors at every level", func(t *testing.T) {
		got := probeThroughHandler(t, slog.LevelInfo, http.StatusInternalServerError)
		require.Contains(t, got, "level=ERROR")
		require.Contains(t, got, "module=http_2xx")
		require.NotContains(t, got, "level=DEBUG")

		got = probeThroughHandler(t, slog.LevelDebug, http.StatusInternalServerError)
		require.Contains(t, got, "level=ERROR")
		require.Contains(t, got, "level=DEBUG")
	})
}
