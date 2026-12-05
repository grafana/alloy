package beyla

import (
	"context"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/beyla/ebpf/internal/config"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name: "beyla.config",
		// beyla.config only feeds the experimental configs argument of beyla.ebpf,
		// so it is gated at the same level.
		Stability: featuregate.StabilityExperimental,
		Args:      ConfigArguments{},
		Exports:   ConfigExports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return NewConfig(opts, args.(ConfigArguments))
		},
	})
}

// ConfigArguments are the arguments of beyla.config. They are the same as the
// ones of beyla.ebpf, except for output, configs and the deprecated top-level
// ones, which only beyla.ebpf has. The deprecated blocks fail validation.
type ConfigArguments config.Config

// Validate implements syntax.Validator.
func (args *ConfigArguments) Validate() error {
	cfg := config.Config(*args)

	return cfg.ValidateFragment()
}

// ConfigExports are the exports of beyla.config.
type ConfigExports struct {
	// Config is passed to the configs argument of beyla.ebpf.
	Config config.Fragment `alloy:"config,attr"`
}

// ConfigComponent is the beyla.config component. It holds a piece of Beyla
// configuration and exports it, so it can be merged into a beyla.ebpf.
type ConfigComponent struct {
	opts component.Options
}

var _ component.Component = (*ConfigComponent)(nil)

// NewConfig creates a beyla.config component.
func NewConfig(opts component.Options, args ConfigArguments) (*ConfigComponent, error) {
	c := &ConfigComponent{opts: opts}

	if err := c.Update(args); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component. There is nothing to run: the component
// only exports its arguments.
func (c *ConfigComponent) Run(ctx context.Context) error {
	<-ctx.Done()

	return nil
}

// Update implements component.Component.
func (c *ConfigComponent) Update(args component.Arguments) error {
	cfg := config.Config(args.(ConfigArguments))

	c.opts.OnStateChange(ConfigExports{Config: config.Fragment{Config: &cfg}})

	return nil
}
