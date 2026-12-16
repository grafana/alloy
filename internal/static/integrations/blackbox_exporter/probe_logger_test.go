package blackbox_exporter

import (
	"bytes"
	"log/slog"
	"testing"

	"github.com/prometheus/common/promslog"
	"github.com/stretchr/testify/require"
)

func TestProbeLoggerConfig_ForwardsToLogger(t *testing.T) {
	var out bytes.Buffer
	l := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelInfo}))

	cfg := ProbeLoggerConfig(l)
	probeLogger := promslog.New(cfg).With("module", "http_2xx", "target", "example.com")
	probeLogger.Info("Beginning probe", "probe", "http")
	probeLogger.Debug("hidden by logger level")
	probeLogger.Error("probe failed", "err", "boom")

	got := out.String()
	require.Contains(t, got, "level=INFO")
	require.Contains(t, got, `msg="Beginning probe"`)
	require.Contains(t, got, "module=http_2xx")
	require.Contains(t, got, "target=example.com")
	require.Contains(t, got, "probe=http")
	require.Contains(t, got, "level=ERROR")
	require.Contains(t, got, `msg="probe failed"`)
	require.NotContains(t, got, "hidden by logger level")
}
