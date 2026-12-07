// Package loki provides an otelcol.receiver.loki component.
package loki

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/grafana/loki/pkg/push"
	loki_translator "github.com/open-telemetry/opentelemetry-collector-contrib/pkg/translator/loki"
	"github.com/prometheus/common/model"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/internal/fanoutconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/interceptconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/livedebuggingpublisher"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
	"github.com/grafana/alloy/syntax"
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

const hintAttributes = "loki.attribute.labels"

// Arguments configures the otelcol.receiver.loki component.
type Arguments struct {
	// LabelsAsResourceAttributes maps stream labels to resource attributes instead of log attributes.
	LabelsAsResourceAttributes bool `alloy:"labels_as_resource_attributes,attr,optional"`

	// Output configures where to send received data. Required.
	Output *otelcol.ConsumerArguments `alloy:"output,block"`

	// ConsumerRetry configures retries when the downstream consumer returns an error.
	ConsumerRetry otelcol.ConsumerRetryArguments `alloy:"retry_on_failure,block,optional"`
}

var _ syntax.Defaulter = (*Arguments)(nil)

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = Arguments{}
	args.ConsumerRetry.SetToDefault()
}

// Exports holds the receiver that is used to send log entries to the
// loki.write component.
type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr"`
}

// Component is the otelcol.receiver.loki component.
type Component struct {
	opts       component.Options
	pipelineV2 bool

	// stopCtx is cancelled when the component stops.
	stopCtx context.Context
	stop    context.CancelFunc

	mut              sync.RWMutex
	receiver         loki.LogsReceiver
	logsSink         consumer.Logs
	retry            otelcol.ConsumerRetryArguments
	labelsAsResource bool

	debugDataPublisher livedebugging.DebugDataPublisher
}

var (
	_ component.Component     = (*Component)(nil)
	_ component.LiveDebugging = (*Component)(nil)
	_ loki.Consumer           = (*Component)(nil)
)

// New creates a new otelcol.receiver.loki component.
func New(o component.Options, args Arguments) (*Component, error) {
	debugDataPublisher, err := o.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}

	lokiSvc, err := o.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	// TODO(@tpaschalis) Create a metrics struct to count
	// total/successful/errored log entries?
	c := &Component{
		opts:               o,
		pipelineV2:         lokiSvc.(lokipipelinev2.Data).PipelineV2Enabled(),
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
	}

	c.stopCtx, c.stop = context.WithCancel(context.Background())
	if c.pipelineV2 {
		c.receiver = loki.NewLogsReceiverV2(c, o.ID)
	} else {
		c.receiver = loki.NewLogsReceiver(loki.WithComponentID(o.ID))
	}

	// Export when New returns, also on failure. A failed New exports a stopped
	// receiver, so dependents retry until the component is rebuilt.
	defer o.OnStateChange(Exports{Receiver: c.receiver})

	if err := c.Update(args); err != nil {
		c.stop()
		return nil, err
	}

	return c, nil
}

// Run implements Component.
func (c *Component) Run(ctx context.Context) error {
	defer c.stop()

	if c.pipelineV2 {
		<-ctx.Done()
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case entry := <-c.receiver.Chan():
			c.mut.RLock()
			sink, labelsAsResource := c.logsSink, c.labelsAsResource
			c.mut.RUnlock()

			if err := sink.ConsumeLogs(ctx, convertLokiEntryToPlog(entry, labelsAsResource)); err != nil {
				c.opts.Logger.Error("failed to consume log entries", "err", err)
			}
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

	if newArgs.ConsumerRetry.Enabled && !c.pipelineV2 {
		c.opts.Logger.Warn("retry_on_failure has no effect unless loki pipeline v2 is enabled")
	}
	c.retry = newArgs.ConsumerRetry
	c.logsSink = interceptconsumer.Logs(
		fanout,
		func(ctx context.Context, ld plog.Logs) error {
			livedebuggingpublisher.PublishLogsIfActive(c.debugDataPublisher, c.opts.ID, ld, componentMetadata)
			return fanout.ConsumeLogs(ctx, ld)
		},
	)
	c.labelsAsResource = newArgs.LabelsAsResourceAttributes
	return nil
}

// Consume implements loki.Consumer.
func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	if batch.EntryLen() == 0 {
		return nil
	}

	c.mut.RLock()
	labelsAsResource := c.labelsAsResource
	c.mut.RUnlock()

	logs := plog.NewLogs()
	for _, stream := range batch.Streams() {
		appendLogs(logs, stream.Labels, labelsAsResource, stream.Entries...)
	}

	return c.consumeLogs(ctx, logs)
}

// consumeLogs forwards logs downstream for the v2 pipeline. With retry_on_failure enabled, non-permanent
// errors are retried with backoff until max_elapsed_time, a permanent error, or ctx is done.
func (c *Component) consumeLogs(ctx context.Context, logs plog.Logs) error {
	var (
		bo       *backoff.Backoff
		deadline time.Time
	)
	for {
		if c.stopCtx.Err() != nil {
			return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
		}

		c.mut.RLock()
		sink, retry := c.logsSink, c.retry
		c.mut.RUnlock()

		err := sink.ConsumeLogs(ctx, logs)
		if err == nil || !retry.Enabled || consumererror.IsPermanent(err) {
			return err
		}

		if bo == nil {
			bo = backoff.New(ctx, backoff.Config{MinBackoff: retry.InitialInterval, MaxBackoff: retry.MaxInterval})
			if retry.MaxElapsedTime > 0 {
				deadline = time.Now().Add(retry.MaxElapsedTime)
			}
		}

		delay := bo.NextDelay()
		if !deadline.IsZero() && time.Now().Add(delay).After(deadline) {
			c.opts.Logger.Error("max elapsed time expired, dropping logs", "err", err, "dropped_items", logs.LogRecordCount())
			return fmt.Errorf("giving up after retry_on_failure.max_elapsed_time: %w", err)
		}

		c.opts.Logger.Debug("failed to consume log entries, retrying", "delay", delay, "err", err)
		select {
		case <-ctx.Done():
			return fmt.Errorf("context is cancelled or timed out: %w", err)
		case <-c.stopCtx.Done():
			return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
		case <-time.After(delay):
		}
	}
}

func (c *Component) String() string {
	return c.opts.ID + ".receiver"
}

// Create a new Otlp Logs entry from a loki.Entry
func convertLokiEntryToPlog(entry loki.Entry, labelsAsResource bool) plog.Logs {
	logs := plog.NewLogs()
	appendLogs(logs, entry.Labels, labelsAsResource, entry.Entry)
	return logs
}

// appendLogs converts each entry in entries, which all have the labels lset, into a LogRecord in logs.
func appendLogs(logs plog.Logs, lset model.LabelSet, labelsAsResource bool, entries ...push.Entry) {
	var (
		logRecords   plog.LogRecordSlice
		recordLabels = lset
		hint         string
	)

	if labelsAsResource {
		// Each set of labels gets its own ResourceLogs since the labels become the resource.
		rl := logs.ResourceLogs().AppendEmpty()
		putResourceAttributes(rl.Resource().Attributes(), lset)
		logRecords = rl.ScopeLogs().AppendEmpty().LogRecords()
		recordLabels = nil
	} else {
		// Every LogRecord shares one ResourceLogs when labels stay on the log record.
		if logs.ResourceLogs().Len() == 0 {
			logs.ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty()
		}
		logRecords = logs.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords()

		lbls := make([]string, 0, len(lset))
		for key := range lset {
			lbls = append(lbls, string(key))
		}
		slices.Sort(lbls)
		hint = strings.Join(lbls, ",")
	}
	logRecords.EnsureCapacity(logRecords.Len() + len(entries))

	filename, hasFilename := recordLabels["filename"]

	for _, entry := range entries {
		lr := logRecords.AppendEmpty()

		if hasFilename {
			filenameStr := string(filename)
			// The `lokireceiver` from the opentelemetry-collector-contrib
			// repo adds these two labels based on these "semantic conventions
			// for log media".
			// https://opentelemetry.io/docs/reference/specification/logs/semantic_conventions/media/
			// We're keeping them as well, but we're also adding the `filename`
			// attribute so that it can be used from the
			// `loki.attribute.labels` hint for when the opposite OTel -> Loki
			// transformation happens.
			lr.Attributes().PutStr("log.file.path", filenameStr)
			lr.Attributes().PutStr("log.file.name", path.Base(filenameStr))
			// TODO(@tpaschalis) Remove the addition of "log.file.path" and "log.file.name",
			// because the Collector doesn't do it and we would be more in line with it.
		}

		if hint != "" {
			// This hint is defined in the pkg/translator/loki package and the
			// opentelemetry-collector-contrib repo, but is not exported so we
			// re-define it.
			// It is used to detect which attributes should be promoted to labels
			// when transforming back from OTel -> Loki.
			lr.Attributes().PutStr(hintAttributes, hint)
		}

		loki_translator.ConvertEntryToLogRecord(&entry, &lr, recordLabels, true)
	}
}

// putResourceAttributes puts lset into attrs, dropping internal labels like loki.write does.
func putResourceAttributes(attrs pcommon.Map, lset model.LabelSet) {
	attrs.EnsureCapacity(len(lset))
	for name, value := range lset {
		if strings.HasPrefix(string(name), model.ReservedLabelPrefix) {
			continue
		}
		attrs.PutStr(string(name), string(value))
	}
}

func (c *Component) LiveDebugging() {}
