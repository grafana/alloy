package native

import (
	"context"
	"errors"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/receiver"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
)

func (nc *nativeComponent) receiverFactory() receiver.Factory {
	return receiver.NewFactory(
		nc.otelType,
		func() otelcomponent.Config { return newConfig(nc.configType) },
		receiver.WithLogs(nc.createLogsReceiver, otelcomponent.StabilityLevelDevelopment),
	)
}

func (nc *nativeComponent) createLogsReceiver(_ context.Context, set receiver.Settings, cfg otelcomponent.Config, next consumer.Logs) (receiver.Logs, error) {
	return &logsReceiver{nc: nc, set: set, cfg: cfg.(*Config), next: next}, nil
}

// logsReceiver runs an Alloy component whose forward_to sends Loki logs to the
// next consumers in the pipeline.
type logsReceiver struct {
	nc   *nativeComponent
	set  receiver.Settings
	cfg  *Config
	next consumer.Logs
	run  runner

	// Set by Start. Native consumers take Loki batches as they are; the
	// others get them translated to OTLP.
	native *loki.FanoutV2
	otel   []consumer.Logs
}

var (
	_ receiver.Logs = (*logsReceiver)(nil)
	_ loki.Consumer = (*logsReceiver)(nil)
)

// Start implements component.Component.
func (r *logsReceiver) Start(context.Context, otelcomponent.Host) error {
	native, otel := unwrap(r.next)
	if len(native) > 0 {
		receivers := make([]loki.LogsReceiver, 0, len(native))
		for _, n := range native {
			receivers = append(receivers, loki.NewLogsReceiverV2(n, r.set.ID.String()))
		}
		r.native = loki.NewFanoutV2(receivers)
	}
	r.otel = otel

	forwardTo := []loki.LogsReceiver{loki.NewLogsReceiverV2(r, r.set.ID.String())}
	return r.run.start(r.nc.reg, options(r.set.TelemetrySettings, r.set.ID, nil), r.nc.arguments(r.cfg, forwardTo))
}

// Shutdown implements component.Component.
func (r *logsReceiver) Shutdown(ctx context.Context) error {
	return r.run.shutdown(ctx)
}

// Consume implements loki.Consumer. The component calls it for each batch.
func (r *logsReceiver) Consume(ctx context.Context, batch loki.Batch) error {
	var errs []error
	// Translate first, because native consumers may change the batch.
	if len(r.otel) > 0 {
		errs = append(errs, fanoutLogs(ctx, r.otel, lokiotlp.RoundTripLogs.BatchToLogs(batch)))
	}
	if r.native != nil {
		errs = append(errs, r.native.Consume(ctx, batch))
	}
	return errors.Join(errs...)
}
