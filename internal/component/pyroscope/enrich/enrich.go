// Package enrich provides the pyroscope.enrich component.
package enrich

import (
	"context"
	"sync"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"

	"github.com/grafana/alloy/internal/component"
	commonenrich "github.com/grafana/alloy/internal/component/common/enrich"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/component/pyroscope"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name:      "pyroscope.enrich",
		Stability: featuregate.StabilityPublicPreview,
		Args:      Arguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Arguments configures the pyroscope.enrich component.
type Arguments struct {
	// The targets to use for enrichment
	Targets []discovery.Target `alloy:"targets,attr"`

	// Map of target label -> profile label. All pairs must match the same target.
	TargetToProfileMatch map[string]string `alloy:"target_to_profile_match,attr"`

	// List of labels to copy from discovered targets to profiles. If empty, all labels will be copied.
	LabelsToCopy []string `alloy:"labels_to_copy,attr,optional"`

	// Where to forward profiles after enrichment
	ForwardTo []pyroscope.Appendable `alloy:"forward_to,attr"`
}

// Validate implements syntax.Validator.
func (a Arguments) Validate() error {
	return commonenrich.ValidateMatch("target_to_profile_match", a.TargetToProfileMatch)
}

type Exports struct {
	Receiver pyroscope.Appendable `alloy:"receiver,attr"`
}

// matchCache holds the hash-based lookup for a match strategy.
type matchCache struct {
	matcher      *commonenrich.Matcher
	labelsToCopy []string // snapshot of which target labels to copy (empty means copy all)
}

type Component struct {
	opts    component.Options
	exports Exports

	mut sync.RWMutex
	mc  *matchCache

	fanout *pyroscope.Fanout
}

func New(opts component.Options, args Arguments) (*Component, error) {
	c := &Component{
		opts:   opts,
		fanout: pyroscope.NewFanout(args.ForwardTo, opts.ID, opts.Registerer),
	}
	c.refreshCacheFromTargets(args)

	// The receiver implements both Append and AppendIngest.
	c.exports.Receiver = &enrichAppendable{component: c}
	opts.OnStateChange(c.exports)

	return c, nil
}

// enrichAppendable implements pyroscope.Appendable to handle both Append and AppendIngest
type enrichAppendable struct {
	component *Component
}

func (e *enrichAppendable) Appender() pyroscope.Appender {
	return e
}

func (e *enrichAppendable) Append(ctx context.Context, lbls labels.Labels, samples []*pyroscope.RawSample) error {
	enrichedLabels := e.component.enrichLabels(lbls)
	return e.component.fanout.Appender().Append(ctx, enrichedLabels, samples)
}

func (e *enrichAppendable) AppendIngest(ctx context.Context, profile *pyroscope.IncomingProfile) error {
	enrichedProfile := &pyroscope.IncomingProfile{
		RawBody:     profile.RawBody,
		ContentType: profile.ContentType,
		URL:         profile.URL,
		Labels:      e.component.enrichLabels(profile.Labels),
	}
	return e.component.fanout.Appender().AppendIngest(ctx, enrichedProfile)
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

func (c *Component) refreshCacheFromTargets(args Arguments) {
	mc := &matchCache{
		matcher:      commonenrich.NewMatcher(args.Targets, args.TargetToProfileMatch),
		labelsToCopy: args.LabelsToCopy,
	}

	c.mut.Lock()
	c.mc = mc
	c.mut.Unlock()
}

func (c *Component) enrichLabels(lbls labels.Labels) labels.Labels {
	c.mut.RLock()
	mc := c.mc
	c.mut.RUnlock()

	// Skip the hash work when there is nothing to match.
	if mc == nil || mc.matcher.Len() == 0 {
		return lbls
	}

	targetLabels := mc.matcher.Match(lbls.Get)
	if targetLabels == nil {
		return lbls
	}

	builder := labels.NewBuilder(lbls)
	if len(mc.labelsToCopy) == 0 {
		for k, v := range targetLabels {
			builder.Set(string(k), string(v))
		}
	} else {
		for _, name := range mc.labelsToCopy {
			if value := targetLabels[model.LabelName(name)]; value != "" {
				builder.Set(name, string(value))
			}
		}
	}
	return builder.Labels()
}

func (c *Component) Name() string {
	return "pyroscope.enrich"
}

func (c *Component) Ready() bool {
	return true
}

func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	c.fanout.UpdateChildren(newArgs.ForwardTo)
	c.refreshCacheFromTargets(newArgs)

	return nil
}

func (c *Component) Exports() component.Exports {
	return &c.exports
}
