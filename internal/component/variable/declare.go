package variable

import (
	"context"
	"fmt"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name:      "variable.list",
		Stability: featuregate.StabilityExperimental,
		Args:      ListArguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return newDeclaration(KindList, opts, args.(ListArguments).arguments())
		},
	})

	component.Register(component.Registration{
		Name:      "variable.alias",
		Stability: featuregate.StabilityExperimental,
		Args:      AliasArguments{},
		Exports:   Exports{},
		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return newDeclaration(KindAlias, opts, args.(AliasArguments).arguments())
		},
	})
}

// ListArguments are the arguments of variable.list.
type ListArguments struct {
	// Type is the type that every value in the list must have.
	Type string `alloy:"type,attr,optional"`
	// Const stops variable.append from adding to the list.
	Const bool `alloy:"const,attr,optional"`
	// Value is the list to start from. variable.append adds to it.
	Value []any `alloy:"value,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (a *ListArguments) SetToDefault() { *a = ListArguments{Type: TypeAny} }

// Validate implements syntax.Validator.
func (a *ListArguments) Validate() error { return validateArguments(a.arguments()) }

func (a ListArguments) arguments() declarationArguments {
	return declarationArguments{typ: a.Type, isConst: a.Const, seed: a.Value}
}

// AliasArguments are the arguments of variable.alias.
type AliasArguments struct {
	// Type is the type that the value must have.
	Type string `alloy:"type,attr,optional"`
	// Const stops variable.set from setting the value.
	Const bool `alloy:"const,attr,optional"`
	// Value is the value to start with, until variable.set sets another.
	Value any `alloy:"value,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (a *AliasArguments) SetToDefault() { *a = AliasArguments{Type: TypeAny} }

// Validate implements syntax.Validator.
func (a *AliasArguments) Validate() error { return validateArguments(a.arguments()) }

func (a AliasArguments) arguments() declarationArguments {
	args := declarationArguments{typ: a.Type, isConst: a.Const}
	if a.Value != nil {
		args.seed = []any{a.Value}
	}
	return args
}

// declarationArguments are the arguments that variable.list and variable.alias
// have in common.
type declarationArguments struct {
	typ     string
	isConst bool
	seed    []any
}

func validateArguments(args declarationArguments) error {
	if !isValidType(args.typ) {
		return typeError(args.typ)
	}
	for _, item := range args.seed {
		if err := checkType(args.typ, item); err != nil {
			return err
		}
	}
	return nil
}

// declaration is variable.list or variable.alias.
type declaration struct {
	variable *Variable
}

var (
	_ component.Component      = (*declaration)(nil)
	_ component.DebugComponent = (*declaration)(nil)
)

func newDeclaration(kind Kind, opts component.Options, args declarationArguments) (*declaration, error) {
	d := &declaration{
		variable: newVariable(opts.ID, kind, opts.Logger, func(e Exports) { opts.OnStateChange(e) }),
	}

	if err := d.variable.configure(args.typ, args.isConst, args.seed); err != nil {
		return nil, err
	}

	return d, nil
}

// Run implements component.Component. There is nothing to run: the variable
// changes when variable.append or variable.set are evaluated.
func (d *declaration) Run(ctx context.Context) error {
	<-ctx.Done()

	return nil
}

// DebugInfo implements component.DebugComponent. It lists the values that the
// variable holds, and the components that contributed them.
func (d *declaration) DebugInfo() any { return d.variable.debugInfo() }

// Update implements component.Component.
func (d *declaration) Update(args component.Arguments) error {
	switch a := args.(type) {
	case ListArguments:
		return d.variable.configure(a.Type, a.Const, a.Value)
	case AliasArguments:
		args := a.arguments()
		return d.variable.configure(args.typ, args.isConst, args.seed)
	}
	return nil
}

func typeError(typ string) error {
	return fmt.Errorf("unknown type %q, must be one of %v", typ, validTypes)
}
