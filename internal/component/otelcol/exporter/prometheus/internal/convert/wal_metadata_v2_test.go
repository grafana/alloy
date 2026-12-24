package convert_test

import (
	"context"

	"github.com/prometheus/prometheus/storage"

	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
	"github.com/grafana/alloy/internal/static/metrics/wal"
)

type walAppendableV2 struct{ s *wal.Storage }

func (a walAppendableV2) AppenderV2(ctx context.Context) storage.AppenderV2 {
	return adapter.AppenderV1AsV2(a.s.Appender(ctx))
}

func walAppendable(s *wal.Storage) storage.AppendableV2 { return walAppendableV2{s} }
