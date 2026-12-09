// Package processor implements the tap processor: a tap that sits in a
// traces pipeline, passes everything on unchanged, and, while a capture session
// is active, also copies a sample to the session's destination.
//
// Nobody writes this processor in a configuration. When the tap extension is
// in service.extensions, the capture converter adds it to every traces pipeline.
package processor

import (
	"context"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/processor"

	"github.com/grafana/alloy/extension/tap/internal/tap"
)

// Type is the component type of the processor.
var Type = component.MustNewType("tap")

// Config is the processor's configuration. It has no settings: a session says
// what to capture, when it starts.
type Config struct{}

// NewFactory creates a factory for the tap processor.
func NewFactory() processor.Factory {
	return processor.NewFactory(
		Type,
		func() component.Config { return &Config{} },
		processor.WithTraces(createTraces, component.StabilityLevelDevelopment),
	)
}

func createTraces(_ context.Context, set processor.Settings, _ component.Config, next consumer.Traces) (processor.Traces, error) {
	return &tapProcessor{id: set.ID.String(), next: next}, nil
}

type tapProcessor struct {
	id         string
	next       consumer.Traces
	unregister func()
}

func (p *tapProcessor) Start(context.Context, component.Host) error {
	p.unregister = tap.RegisterTap(p.id)
	return nil
}

func (p *tapProcessor) Shutdown(context.Context) error {
	if p.unregister != nil {
		p.unregister()
	}
	return nil
}

// Capabilities says the tap doesn't change data, so it never forces a copy of
// the batch for the other consumers of the pipeline.
func (p *tapProcessor) Capabilities() consumer.Capabilities {
	return consumer.Capabilities{MutatesData: false}
}

// ConsumeTraces passes td on unchanged, and never returns an error of its own,
// so a tap can't break the pipeline it is in.
func (p *tapProcessor) ConsumeTraces(ctx context.Context, td ptrace.Traces) error {
	tap.Offer(td)
	return p.next.ConsumeTraces(ctx, td)
}
