package blackbox_exporter

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sort"

	"github.com/prometheus/common/promslog"
)

// ProbeLoggerConfig returns the promslog configuration used by
// blackbox_exporter's per-probe scrape logger. Upstream writes probe logs to a
// writer, so the writer is bridged to l: every probe log line is re-emitted on
// l, which decides what to keep based on its own level. The "debug" URL
// parameter output is produced upstream from the same config and is unaffected.
func ProbeLoggerConfig(l *slog.Logger) *promslog.Config {
	level := promslog.NewLevel()
	// Let every record through; l applies the configured Alloy log level.
	_ = level.Set("debug")
	format := promslog.NewFormat()
	_ = format.Set("json")

	return &promslog.Config{
		Level:  level,
		Format: format,
		Writer: &slogWriter{l: l},
	}
}

// slogWriter parses JSON log lines produced by promslog and re-logs them on l.
type slogWriter struct {
	l *slog.Logger
}

func (w *slogWriter) Write(p []byte) (int, error) {
	for line := range bytes.SplitSeq(p, []byte("\n")) {
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal(line, &rec); err != nil {
			w.l.Debug(string(line))
			continue
		}

		var level slog.Level
		if s, ok := rec[slog.LevelKey].(string); ok {
			_ = level.UnmarshalText([]byte(s))
		}
		msg, _ := rec[slog.MessageKey].(string)

		delete(rec, slog.LevelKey)
		delete(rec, slog.MessageKey)
		delete(rec, slog.TimeKey)
		delete(rec, slog.SourceKey)

		keys := make([]string, 0, len(rec))
		for k := range rec {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		args := make([]any, 0, len(keys)*2)
		for _, k := range keys {
			args = append(args, k, rec[k])
		}
		w.l.Log(context.Background(), level, msg, args...)
	}
	return len(p), nil
}
