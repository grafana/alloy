package database_observability

import (
	"time"

	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/lib/database_observability"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/loki/pkg/push"
)

func BuildLokiEntryWithTimestamp(level logging.Level, op, line string, timestamp int64) loki.Entry {
	r := database_observability.Record{Op: op, Level: database_observability.Level(level), Line: line, Timestamp: time.Unix(0, timestamp)}
	return loki.NewEntry(
		model.LabelSet{"op": model.LabelValue(r.Op)},
		push.Entry{
			Timestamp: r.Timestamp,
			Line:      r.Body(),
		},
	)
}

func BuildLokiEntry(level logging.Level, op, line string) loki.Entry {
	return BuildLokiEntryWithTimestamp(level, op, line, time.Now().UnixNano())
}
