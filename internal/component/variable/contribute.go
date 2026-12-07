package variable

import (
	"context"
	"fmt"
	"sync"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name:      "variable.append",
		Stability: featuregate.StabilityExperimental,
		Args:      AppendArguments{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			a := args.(AppendArguments)
			return newContributor(opts, KindList, a.Variable, a.Order, a.Value)
		},
	})

	component.Register(component.Registration{
		Name:      "variable.set",
		Stability: featuregate.StabilityExperimental,
		Args:      SetArguments{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			a := args.(SetArguments)
			return newContributor(opts, KindAlias, a.Variable, a.Order, a.Value)
		},
	})
}

// AppendArguments are the arguments of variable.append.
type AppendArguments struct {
	// Variable is the variable.list to append to, for example variable.list.configs.
	Variable Exports `alloy:"variable,attr"`
	// Value is what to append.
	Value any `alloy:"value,attr"`
	// Order places the value in the list. Values with a lower order come first,
	// and values with the same order are sorted by the ID of the component.
	Order int `alloy:"order,attr,optional"`
}

// SetArguments are the arguments of variable.set.
type SetArguments struct {
	// Variable is the variable.alias to set, for example variable.alias.destination.
	Variable Exports `alloy:"variable,attr"`
	// Value is what to set it to.
	Value any `alloy:"value,attr"`
	// Order decides which variable.set wins when more than one sets the same
	// variable. The highest order wins, and then the highest component ID.
	Order int `alloy:"order,attr,optional"`
}

// contributor is variable.append or variable.set.
type contributor struct {
	id   string
	kind Kind

	mut     sync.Mutex
	current Handle // The variable that holds the contribution of this component.
}

var _ component.Component = (*contributor)(nil)

func newContributor(opts component.Options, kind Kind, variable Exports, order int, value any) (*contributor, error) {
	c := &contributor{id: opts.ID, kind: kind}

	if err := c.contribute(variable, order, value); err != nil {
		return nil, err
	}

	return c, nil
}

// Run implements component.Component. It takes back the contribution when the
// component is removed, for example because its pipeline was disabled.
func (c *contributor) Run(ctx context.Context) error {
	<-ctx.Done()

	c.mut.Lock()
	defer c.mut.Unlock()

	if c.current != nil {
		c.current.Remove(c.id)
		c.current = nil
	}

	return nil
}

// Update implements component.Component.
func (c *contributor) Update(args component.Arguments) error {
	switch a := args.(type) {
	case AppendArguments:
		return c.contribute(a.Variable, a.Order, a.Value)
	case SetArguments:
		return c.contribute(a.Variable, a.Order, a.Value)
	}
	return nil
}

// contribute passes the value to the variable. When it fails, the value from
// before stays, like a component that keeps running when it gets bad arguments.
func (c *contributor) contribute(ref Exports, order int, value any) error {
	if ref.Ref.Handle == nil {
		return fmt.Errorf("variable must be a variable.%s", c.kind)
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	// The variable was replaced by another one: leave the old one.
	if c.current != nil && c.current != ref.Ref.Handle {
		c.current.Remove(c.id)
		c.current = nil
	}

	var err error
	if c.kind == KindList {
		err = ref.Ref.Handle.Append(c.id, order, value)
	} else {
		err = ref.Ref.Handle.Set(c.id, order, value)
	}
	if err != nil {
		return err
	}

	c.current = ref.Ref.Handle

	return nil
}
