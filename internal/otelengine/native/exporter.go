package native

import (
	"context"
	"errors"
	"sync"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
)

func (nc *nativeComponent) exporterFactory() exporter.Factory {
	return exporter.NewFactory(
		nc.otelType,
		func() otelcomponent.Config { return newConfig(nc.configType) },
		exporter.WithLogs(nc.createLogsExporter, otelcomponent.StabilityLevelDevelopment),
	)
}

func (nc *nativeComponent) createLogsExporter(_ context.Context, set exporter.Settings, cfg otelcomponent.Config) (exporter.Logs, error) {
	return &logsExporter{nc: nc, set: set, cfg: cfg.(*Config)}, nil
}

// logsExporter runs an Alloy component that exports a Loki receiver, and
// sends the pipeline's logs to that receiver.
type logsExporter struct {
	nc  *nativeComponent
	set exporter.Settings
	cfg *Config
	run runner

	mut  sync.RWMutex
	recv loki.LogsReceiver
}

var (
	_ exporter.Logs  = (*logsExporter)(nil)
	_ nativeConsumer = (*logsExporter)(nil)
)

// Start implements component.Component.
func (e *logsExporter) Start(context.Context, otelcomponent.Host) error {
	onStateChange := func(exports component.Exports) {
		e.mut.Lock()
		defer e.mut.Unlock()
		e.recv = e.nc.exportedReceiver(exports)
	}
	return e.run.start(e.nc.reg, options(e.set.TelemetrySettings, e.set.ID, onStateChange), e.nc.arguments(e.cfg, nil))
}

// Shutdown implements component.Component.
func (e *logsExporter) Shutdown(ctx context.Context) error {
	return e.run.shutdown(ctx)
}

// Capabilities implements consumer.Logs.
func (e *logsExporter) Capabilities() consumer.Capabilities {
	return consumer.Capabilities{MutatesData: false}
}

// ConsumeLogs implements consumer.Logs. It sends each log record to the
// component's receiver as a Loki entry.
func (e *logsExporter) ConsumeLogs(ctx context.Context, ld plog.Logs) error {
	var (
		batch = loki.NewBatch()
		errs  []error
	)
	lokiotlp.RoundTripEntries.FromLogs(ld, func(entry loki.Entry, err error) {
		if err != nil {
			errs = append(errs, err)
			return
		}
		batch.Add(loki.NewStream(entry.Labels, entry.Entry))
	})
	errs = append(errs, e.Consume(ctx, batch))
	return errors.Join(errs...)
}

// Consume implements loki.Consumer. A native receiver connected to this
// exporter calls it directly, with no translation (see [unwrap]).
func (e *logsExporter) Consume(ctx context.Context, batch loki.Batch) error {
	e.mut.RLock()
	recv := e.recv
	e.mut.RUnlock()
	if recv == nil {
		return errors.New("the component hasn't exported a receiver yet")
	}

	// The OTel Engine runs components with Loki pipeline v2, where receivers
	// take batches through Consume.
	c, ok := recv.(loki.Consumer)
	if !ok {
		return errors.New("the component's receiver doesn't support Loki pipeline v2")
	}
	return c.Consume(ctx, batch)
}
