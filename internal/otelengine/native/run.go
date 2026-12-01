package native

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/prometheus/client_golang/prometheus"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.uber.org/zap/exp/zapslog"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
)

// serviceData stands in for the Alloy services that native components use.
func serviceData(name string) (any, error) {
	switch name {
	case lokipipelinev2.ServiceName:
		// Pipeline v2 passes batches through Consume calls, which map to the
		// collector's ConsumeLogs.
		return lokipipelinev2.New(lokipipelinev2.Options{PipelineV2: true}).Data(), nil
	case livedebugging.ServiceName:
		return livedebugging.NewLiveDebugging(), nil
	default:
		return nil, fmt.Errorf("the %s service isn't available in the OTel Engine", name)
	}
}

// dataDir holds each component's data, such as the positions file of
// loki.source.file.
//
// TODO: let users choose the directory, like `alloy run --storage.path`.
var dataDir = filepath.Join(os.TempDir(), "alloy-otel-engine")

// options returns the options to build the Alloy component with OTel ID id.
func options(tel otelcomponent.TelemetrySettings, id otelcomponent.ID, onStateChange func(component.Exports)) component.Options {
	if onStateChange == nil {
		onStateChange = func(component.Exports) {}
	}
	return component.Options{
		ID:             id.String(),
		Logger:         slog.New(zapslog.NewHandler(tel.Logger.Core())),
		DataPath:       filepath.Join(dataDir, strings.ReplaceAll(id.String(), "/", "_")),
		OnStateChange:  onStateChange,
		Registerer:     prometheus.NewRegistry(), // TODO: expose component metrics through the collector's telemetry.
		Tracer:         tel.TracerProvider,
		GetServiceData: serviceData,
		MinStability:   featuregate.StabilityGenerallyAvailable,
	}
}

// runner builds an Alloy component and runs it until it's shut down.
type runner struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (r *runner) start(reg component.Registration, opts component.Options, args component.Arguments) error {
	c, err := reg.Build(opts, args)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(context.Background())
	r.cancel, r.done = cancel, make(chan struct{})
	go func() {
		defer close(r.done)
		if err := c.Run(ctx); err != nil {
			opts.Logger.Error("component stopped with an error", "err", err)
		}
	}()
	return nil
}

func (r *runner) shutdown(ctx context.Context) error {
	if r.cancel == nil {
		return nil
	}
	r.cancel()
	select {
	case <-r.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
