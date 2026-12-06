package blackbox_exporter

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"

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
// through the static integration's metrics handler, logging at the given level.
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
	integration, err := New(l, &cfg)
	require.NoError(t, err)

	h, err := integration.MetricsHandler()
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

func TestMetricsHandler_ProbeLogsFollowLogLevel(t *testing.T) {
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

// Since blackbox_exporter v0.30.0 a target URL that has a host is no longer
// URL-decoded a second time, so escapes reach the probed server as written.
func TestMetricsHandler_TargetURLNotDecodedTwice(t *testing.T) {
	var gotRequestURI string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRequestURI = r.RequestURI
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	cfg := DefaultConfig
	cfg.BlackboxConfig = util.RawYAML(testModuleYAML)
	integration, err := New(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), &cfg)
	require.NoError(t, err)
	h, err := integration.MetricsHandler()
	require.NoError(t, err)

	rawTarget := server.URL + "/a%2Fb%2Bc+d?x=1%26y%2B2&q=a+b"
	q := url.Values{"target": {rawTarget}, "module": {"http_2xx"}}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics?"+q.Encode(), nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Body.String(), "probe_success 1")
	require.Equal(t, "/a%2Fb%2Bc+d?x=1%26y%2B2&q=a+b", gotRequestURI)
}
