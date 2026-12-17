// Package enrich provides the loki.enrich component.
package enrich

import (
	"context"
	"fmt"
	"sync"

	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component"
	commonenrich "github.com/grafana/alloy/internal/component/common/enrich"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.enrich",
		Stability: featuregate.StabilityPublicPreview,
		Args:      Arguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Arguments configures the loki.enrich component.
type Arguments struct {
	// The targets to use for enrichment
	Targets []discovery.Target `alloy:"targets,attr"`

	// Map of target label -> log label. All pairs must match the same target.
	TargetToLogMatch map[string]string `alloy:"target_to_log_match,attr"`

	// List of labels to copy from discovered targets to logs. If empty, all labels will be copied.
	LabelsToCopy []string `alloy:"labels_to_copy,attr,optional"`

	// Where to forward logs after enrichment
	ForwardTo []loki.LogsReceiver `alloy:"forward_to,attr"`
}

// Validate implements syntax.Validator.
func (a Arguments) Validate() error {
	return commonenrich.ValidateMatch("target_to_log_match", a.TargetToLogMatch)
}

type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr,optional"`
}

var (
	_ component.Component = (*Component)(nil)
	_ loki.Consumer       = (*Component)(nil)
)

type Component struct {
	opts       component.Options
	pipelineV2 bool

	receiver loki.LogsReceiver
	fanout   *loki.Fanout
	fanoutV2 *loki.FanoutV2

	mut      sync.RWMutex
	stopped  bool
	enricher *enricher
}

func New(opts component.Options, args Arguments) (*Component, error) {
	svc, err := opts.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:       opts,
		pipelineV2: svc.(lokipipelinev2.Data).PipelineV2Enabled(),
	}

	if c.pipelineV2 {
		c.fanoutV2 = loki.NewFanoutV2(args.ForwardTo)
		c.receiver = loki.NewLogsReceiverV2(c, opts.ID)
	} else {
		c.fanout = loki.NewFanout(args.ForwardTo)
		c.receiver = loki.NewLogsReceiver(loki.WithComponentID(opts.ID))
	}

	// Export when New returns, also on failure. A failed New exports a stopped
	// receiver, so dependents retry until the component is rebuilt.
	defer opts.OnStateChange(Exports{Receiver: c.receiver})

	if err := c.Update(args); err != nil {
		c.stopped = true
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.mut.Lock()
		defer c.mut.Unlock()
		c.stopped = true
	}()

	if c.pipelineV2 {
		<-ctx.Done()
		return nil
	}

	loki.ConsumeAndProcess(ctx, c.receiver, c.fanout, func(e loki.Entry) (loki.Entry, bool) {
		c.mut.RLock()
		defer c.mut.RUnlock()

		e.Labels = c.enricher.enrich(e.Labels, true)
		return e, true
	})
	return nil
}

// Consume implements loki.Consumer.
func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	c.mut.RLock()
	stopped, mc := c.stopped, c.enricher
	c.mut.RUnlock()

	if stopped {
		return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
	}

	// FilterMapStreams passes a copy of the labels, so they can be changed in place.
	batch.FilterMapStreams(func(stream loki.Stream) (loki.Stream, bool) {
		stream.Labels = mc.enrich(stream.Labels, false)
		return stream, true
	})

	return c.fanoutV2.Consume(ctx, batch)
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	if c.pipelineV2 {
		c.fanoutV2.UpdateChildren(newArgs.ForwardTo)
	} else {
		c.fanout.UpdateChildren(newArgs.ForwardTo)
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	c.enricher = &enricher{
		matcher:      commonenrich.NewMatcher(newArgs.Targets, newArgs.TargetToLogMatch),
		labelsToCopy: newArgs.LabelsToCopy,
	}

	return nil
}

// enricher holds the state needed to enrich label sets, so Consume can enrich a
// batch without holding c.mut. It is not changed after it is created.
type enricher struct {
	matcher      *commonenrich.Matcher
	labelsToCopy []string // target labels to copy, all of them when empty
}

// enrich returns lset enriched with labels from a matching target. Set needsClone when the caller does not own lset.
func (e *enricher) enrich(lset model.LabelSet, needsClone bool) model.LabelSet {
	// Skip the hash work when there is nothing to match.
	if e.matcher.Len() == 0 {
		return lset
	}

	targetLabels := e.matcher.Match(func(name string) string {
		return string(lset[model.LabelName(name)])
	})
	if targetLabels == nil {
		return lset
	}

	if needsClone {
		lset = lset.Clone()
	}

	if len(e.labelsToCopy) == 0 {
		// If no specific labels are requested, copy all labels
		for k, v := range targetLabels {
			lset[k] = v
		}
	} else {
		// Copy only requested labels
		for _, label := range e.labelsToCopy {
			if value := targetLabels[model.LabelName(label)]; value != "" {
				lset[model.LabelName(label)] = value
			}
		}
	}
	return lset
}
