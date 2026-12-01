// Package loki provides an otelcol.receiver.loki component.
package loki

import (
	"context"
	"sync"

	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/internal/fanoutconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/interceptconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/livedebuggingpublisher"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

func init() {
	component.Register(component.Registration{
		Name:      "otelcol.receiver.loki",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(o component.Options, a component.Arguments) (component.Component, error) {
			return New(o, a.(Arguments))
		},
	})
}

// Arguments configures the otelcol.receiver.loki component.
type Arguments struct {
	// LabelsAsResourceAttributes puts each stream's labels in resource
	// attributes instead of log attributes.
	LabelsAsResourceAttributes bool `alloy:"labels_as_resource_attributes,attr,optional"`

	// LogFileAttributes adds log.file.path and log.file.name attributes to
	// entries with a filename label.
	LogFileAttributes bool `alloy:"log_file_attributes,attr,optional"`

	// Output configures where to send received data. Required.
	Output *otelcol.ConsumerArguments `alloy:"output,block"`
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = Arguments{LogFileAttributes: true}
}

// Exports holds the receiver that is used to send log entries to the
// loki.write component.
type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr"`
}

// Component is the otelcol.receiver.loki component.
type Component struct {
	opts component.Options

	mut      sync.RWMutex
	stopped  bool
	receiver loki.LogsReceiver
	logsSink consumer.Logs
	convert  lokiotlp.LogsOptions

	debugDataPublisher livedebugging.DebugDataPublisher
}

var (
	_ component.Component     = (*Component)(nil)
	_ loki.Consumer           = (*Component)(nil)
	_ component.LiveDebugging = (*Component)(nil)
)

// New creates a new otelcol.receiver.loki component.
func New(o component.Options, c Arguments) (*Component, error) {
	debugDataPublisher, err := o.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}

	// TODO(@tpaschalis) Create a metrics struct to count
	// total/successful/errored log entries?
	res := &Component{
		opts:               o,
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
	}

	// Create and immediately export the receiver which remains the same for
	// the component's lifetime.
	res.receiver = loki.NewLogsReceiver(loki.WithComponentID(o.ID))
	o.OnStateChange(Exports{Receiver: res.receiver})

	if err := res.Update(c); err != nil {
		return nil, err
	}
	return res, nil
}

// Run implements Component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.mut.Lock()
		defer c.mut.Unlock()
		c.stopped = true
	}()

	for {
		select {
		case <-ctx.Done():
			return nil
		case entry := <-c.receiver.Chan():
			c.mut.RLock()
			if err := c.logsSink.ConsumeLogs(ctx, c.convert.EntryToLogs(entry.Labels, entry.Entry)); err != nil {
				c.opts.Logger.Error("failed to consume log entries", "err", err)
			}
			c.mut.RUnlock()
		}
	}
}

// Update implements Component.
func (c *Component) Update(args component.Arguments) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	var (
		newArgs           = args.(Arguments)
		fanout            = fanoutconsumer.Logs(newArgs.Output.Logs)
		componentMetadata = otelcol.GetComponentMetadata(newArgs.Output.Logs)
	)

	c.convert = lokiotlp.LogsOptions{
		LabelsAsResourceAttributes: newArgs.LabelsAsResourceAttributes,
		LogFileAttributes:          newArgs.LogFileAttributes,
	}
	c.logsSink = interceptconsumer.Logs(
		fanout,
		func(ctx context.Context, ld plog.Logs) error {
			livedebuggingpublisher.PublishLogsIfActive(c.debugDataPublisher, c.opts.ID, ld, componentMetadata)
			return fanout.ConsumeLogs(ctx, ld)
		},
	)
	return nil
}

// Consume implements loki.Consumer.
func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	c.mut.RLock()
	defer c.mut.RUnlock()

	if c.stopped {
		return loki.ErrConsumerStopped
	}

	if batch.EntryLen() == 0 {
		return nil
	}

	return c.logsSink.ConsumeLogs(ctx, c.convert.BatchToLogs(batch))
}

func (c *Component) String() string {
	return c.opts.ID + ".receiver"
}

func (c *Component) LiveDebugging() {}
