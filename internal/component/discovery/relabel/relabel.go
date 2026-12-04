package relabel

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"github.com/grafana/alloy/internal/component"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

func init() {
	component.Register(component.Registration{
		Name:      "discovery.relabel",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Arguments holds values which are used to configure the discovery.relabel component.
type Arguments struct {
	// Targets contains the input 'targets' passed by a service discovery component.
	Targets []discovery.Target `alloy:"targets,attr"`

	// The relabelling rules to apply to each target's label set.
	RelabelConfigs []*alloy_relabel.Config `alloy:"rule,block,optional"`
}

// Exports holds values which are exported by the discovery.relabel component.
type Exports struct {
	Output []discovery.Target  `alloy:"output,attr"`
	Rules  alloy_relabel.Rules `alloy:"rules,attr"`
}

// Component implements the discovery.relabel component.
type Component struct {
	opts component.Options

	mut   sync.RWMutex
	rules alloy_relabel.Rules
	cache map[uint64]cachedTarget

	debugDataPublisher livedebugging.DebugDataPublisher
}

type cachedTarget struct {
	input  discovery.Target
	output discovery.Target
	keep   bool
}

var _ component.Component = (*Component)(nil)
var _ component.LiveDebugging = (*Component)(nil)

// New creates a new discovery.relabel component.
func New(o component.Options, args Arguments) (*Component, error) {
	debugDataPublisher, err := o.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}
	c := &Component{
		opts:               o,
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
	}

	// Call to Update() to set the output once at the start
	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	newArgs := args.(Arguments)

	componentID := livedebugging.ComponentID(c.opts.ID)
	debugActive := c.debugDataPublisher.IsActive(componentID)
	if len(newArgs.RelabelConfigs) == 0 {
		c.cache = nil
		c.rules = nil
		targets := newArgs.Targets
		copied := false
		for i, target := range newArgs.Targets {
			// The target builder removes empty-valued labels even with no rules.
			if !target.ForEachLabel(func(_, value string) bool { return value != "" }) {
				if !copied {
					targets = slices.Clone(targets)
					copied = true
				}
				targets[i] = discovery.NewTargetBuilderFrom(target).Target()
			}
			if debugActive {
				c.publishDebugTarget(componentID, target, targets[i])
			}
		}
		if targets == nil {
			targets = []discovery.Target{}
		}
		c.opts.OnStateChange(Exports{Output: targets, Rules: newArgs.RelabelConfigs})
		return nil
	}

	if !reflect.DeepEqual(c.rules, alloy_relabel.Rules(newArgs.RelabelConfigs)) {
		c.cache = nil
		c.rules = make(alloy_relabel.Rules, len(newArgs.RelabelConfigs))
		for i, rule := range newArgs.RelabelConfigs {
			cloned := *rule
			cloned.SourceLabels = slices.Clone(rule.SourceLabels)
			c.rules[i] = &cloned
		}
	}
	nextCache := make(map[uint64]cachedTarget, len(newArgs.Targets))
	targets := make([]discovery.Target, 0, len(newArgs.Targets))

	for _, target := range newArgs.Targets {
		hash := target.HashLabelsWithPredicate(func(string) bool { return true })
		entry, ok := c.cache[hash]
		// A collision can cost a cache hit, but it cannot change the output.
		if !ok || !target.HasSameLabelSets(entry.input) {
			builder := discovery.NewTargetBuilderFrom(target)
			entry = cachedTarget{keep: alloy_relabel.ProcessBuilder(builder, newArgs.RelabelConfigs...)}
			if entry.keep {
				entry.output = builder.Target()
			}
		}
		entry.input = target
		nextCache[hash] = entry
		if entry.keep {
			targets = append(targets, entry.output)
		}
		if debugActive {
			c.publishDebugTarget(componentID, target, entry.output)
		}
	}

	c.cache = nextCache
	c.opts.OnStateChange(Exports{
		Output: targets,
		Rules:  newArgs.RelabelConfigs,
	})

	return nil
}

func (c *Component) publishDebugTarget(componentID livedebugging.ComponentID, input, output discovery.Target) {
	c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
		componentID,
		livedebugging.Target,
		1,
		func() string { return fmt.Sprintf("%s => %s", input, output) },
	))
}

func (c *Component) LiveDebugging() {}
