//go:build linux

package process

import (
	"context"
	"fmt"
	"time"

	gopsutil "github.com/shirou/gopsutil/v3/process"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

func init() {
	gopsutil.EnableBootTimeCache(true)

	component.Register(component.Registration{
		Name:      "discovery.process",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   discovery.Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

func New(opts component.Options, args Arguments) (*Component, error) {
	debugDataPublisher, err := opts.GetServiceData(livedebugging.ServiceName)
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:               opts,
		procRoot:           "/proc",
		onStateChange:      opts.OnStateChange,
		argsUpdates:        make(chan Arguments),
		args:               args,
		joinTargets:        indexJoinTargets(args.Join),
		debugDataPublisher: debugDataPublisher.(livedebugging.DebugDataPublisher),
	}

	return c, nil
}

type Component struct {
	opts          component.Options
	procRoot      string
	onStateChange func(e component.Exports)
	processes     []discovery.Target
	argsUpdates   chan Arguments
	args          Arguments
	joinTargets   joinTargets

	debugDataPublisher livedebugging.DebugDataPublisher
}

var _ component.Component = (*Component)(nil)
var _ component.LiveDebugging = (*Component)(nil)

func (c *Component) Run(ctx context.Context) error {
	doDiscover := func() error {
		var containers map[string]discovery.Target
		if c.args.JoinOnly {
			containers = c.joinTargets.byID
		}
		processes, err := discover(c.opts.Logger, c.procRoot, &c.args.DiscoverConfig, containers)
		if err != nil {
			return err
		}
		c.processes = convertProcesses(processes)
		c.changed()

		componentID := livedebugging.ComponentID(c.opts.ID)
		c.debugDataPublisher.PublishIfActive(livedebugging.NewData(
			componentID,
			livedebugging.Target,
			uint64(len(c.processes)),
			func() string { return fmt.Sprintf("%s", c.processes) },
		))

		return nil
	}
	if err := doDiscover(); err != nil {
		return err
	}

	t := time.NewTicker(c.args.RefreshInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		case a := <-c.argsUpdates:
			targets := indexJoinTargets(a.Join)
			rescan := a.JoinOnly != c.args.JoinOnly ||
				(a.JoinOnly && (a.DiscoverConfig != c.args.DiscoverConfig || targets.hasNewIDs(c.joinTargets)))
			c.args, c.joinTargets = a, targets
			if !rescan {
				c.changed()
				continue
			}
		}

		if err := doDiscover(); err != nil {
			return err
		}
		t.Reset(c.args.RefreshInterval)
	}
}

func (c *Component) Update(args component.Arguments) error {
	a := args.(Arguments)
	c.argsUpdates <- a
	return nil
}

func (c *Component) changed() {
	c.onStateChange(discovery.Exports{
		Targets: c.joinTargets.join(c.processes, c.args.JoinOnly),
	})
}

func (c *Component) LiveDebugging() {}
