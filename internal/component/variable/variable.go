// Package variable implements components that share values between parts of a
// configuration that can't reference each other directly.
//
// variable.list and variable.alias declare a variable. variable.append and
// variable.set contribute values to it from anywhere that can reference the
// variable. The variable exports the combined result.
package variable

import (
	"fmt"
	"log/slog"
	"reflect"
	"sort"
	"sync"
)

// Kind is the kind of a variable.
type Kind string

const (
	// KindList is a variable that holds the values appended to it.
	KindList Kind = "list"
	// KindAlias is a variable that holds one value.
	KindAlias Kind = "alias"
)

// The types a variable accepts. TypeAny turns checking off.
const (
	TypeAny     = "any"
	TypeString  = "string"
	TypeNumber  = "number"
	TypeBool    = "bool"
	TypeArray   = "array"
	TypeObject  = "object"
	TypeCapsule = "capsule"
)

var validTypes = []string{TypeAny, TypeString, TypeNumber, TypeBool, TypeArray, TypeObject, TypeCapsule}

// Exports are the exports of variable.list and variable.alias.
type Exports struct {
	// Value is the current value: an array for a list, the value for an alias,
	// or null for an alias that hasn't been set.
	Value any `alloy:"value,attr"`
	// Ref is how variable.append and variable.set find the variable.
	Ref Ref `alloy:"ref,attr"`
}

// Ref refers to a Variable. It holds an interface, which holds a pointer,
// because Alloy copies the values of a capsule when it passes them to another
// component, and a copy of a Variable would be a different variable.
type Ref struct{ Handle Handle }

// Handle is what variable.append and variable.set can do to a variable. It is
// implemented by *Variable.
type Handle interface {
	Append(owner string, order int, value any) error
	Set(owner string, order int, value any) error
	Remove(owner string)
}

// AlloyCapsule marks Ref as a capsule type.
func (Ref) AlloyCapsule() {}

// Variable holds the values contributed to a variable.list or variable.alias.
// It is safe for concurrent use.
type Variable struct {
	id     string // The ID of the component that declares the variable, for error messages.
	kind   Kind
	logger *slog.Logger

	mut           sync.Mutex
	typ           string
	isConst       bool
	seed          []any // The value argument of the variable; for an alias, at most one item.
	contributions map[string]contribution
	published     *Exports
	onChange      func(Exports)
}

type contribution struct {
	order int
	value any
}

func newVariable(id string, kind Kind, logger *slog.Logger, onChange func(Exports)) *Variable {
	return &Variable{
		id:            id,
		kind:          kind,
		logger:        logger,
		typ:           TypeAny,
		contributions: make(map[string]contribution),
		onChange:      onChange,
	}
}

// configure applies the arguments of the variable component. It fails, and
// keeps the previous settings, if the values it holds don't match the type.
func (v *Variable) configure(typ string, isConst bool, seed []any) error {
	if !isValidType(typ) {
		return typeError(typ)
	}

	v.mut.Lock()
	for _, item := range seed {
		if err := checkType(typ, item); err != nil {
			v.mut.Unlock()
			return fmt.Errorf("value: %w", err)
		}
	}
	for owner, c := range v.contributions {
		if err := checkType(typ, c.value); err != nil {
			v.mut.Unlock()
			return fmt.Errorf("the value contributed by %s no longer matches the type: %w", owner, err)
		}
	}

	v.typ, v.isConst, v.seed = typ, isConst, seed
	v.mut.Unlock()

	v.publish()

	return nil
}

// Append adds a value to a list on behalf of owner. Appending again with the
// same owner replaces the value it appended before.
func (v *Variable) Append(owner string, order int, value any) error {
	if v.kind != KindList {
		return v.reject(owner, fmt.Errorf("it is a variable.%s, use variable.set", v.kind))
	}

	return v.reject(owner, v.contribute(owner, order, value))
}

// Set sets the value of an alias on behalf of owner. Setting again with the
// same owner replaces the value it set before.
func (v *Variable) Set(owner string, order int, value any) error {
	if v.kind != KindAlias {
		return v.reject(owner, fmt.Errorf("it is a variable.%s, use variable.append", v.kind))
	}

	return v.reject(owner, v.contribute(owner, order, value))
}

// reject adds to an error who contributed to which variable.
func (v *Variable) reject(owner string, err error) error {
	if err == nil {
		return nil
	}

	return fmt.Errorf("%s can't contribute to %s: %w", owner, v.id, err)
}

func (v *Variable) contribute(owner string, order int, value any) error {
	v.mut.Lock()

	if v.isConst {
		v.mut.Unlock()
		return fmt.Errorf("the variable is const")
	}
	if err := checkType(v.typ, value); err != nil {
		v.mut.Unlock()
		return err
	}

	// Setting the value it already has is common, because contributors are
	// evaluated again whenever the variable changes. Don't publish again then.
	if old, ok := v.contributions[owner]; ok && old.order == order && sameValue(old.value, value) {
		v.mut.Unlock()
		return nil
	}

	v.contributions[owner] = contribution{order: order, value: value}
	v.mut.Unlock()

	v.publish()

	return nil
}

// Remove drops what owner contributed. It does nothing if owner contributed
// nothing.
func (v *Variable) Remove(owner string) {
	v.mut.Lock()
	if _, ok := v.contributions[owner]; !ok {
		v.mut.Unlock()
		return
	}
	delete(v.contributions, owner)
	v.mut.Unlock()

	v.publish()
}

// publish exports the current value if it changed since the last time.
func (v *Variable) publish() {
	v.mut.Lock()
	exports := Exports{Value: v.valueLocked(), Ref: Ref{Handle: v}}
	if v.published != nil && sameValue(v.published.Value, exports.Value) {
		v.mut.Unlock()
		return
	}
	v.published = &exports
	v.mut.Unlock()

	v.onChange(exports)
}

// DebugInfo describes a variable for the UI: the settings, and which component
// contributed which value.
type DebugInfo struct {
	Kind  string `alloy:"kind,attr"`
	Type  string `alloy:"type,attr"`
	Const bool   `alloy:"const,attr"`
	// Initial is the value argument of the variable. It is null if not set.
	Initial any `alloy:"initial_value,attr"`
	// Contributions are in the order they are applied.
	Contributions []ContributionInfo `alloy:"contribution,block,optional"`
}

// ContributionInfo is one value contributed to a variable.
type ContributionInfo struct {
	// Component is the ID of the component that contributed the value. The UI
	// links it to the page of that component.
	Component string `alloy:"component,attr"`
	Order     int    `alloy:"order,attr"`
	Value     any    `alloy:"value,attr"`
}

func (v *Variable) debugInfo() DebugInfo {
	v.mut.Lock()
	defer v.mut.Unlock()

	info := DebugInfo{Kind: string(v.kind), Type: v.typ, Const: v.isConst}
	switch {
	case v.kind == KindList && len(v.seed) > 0:
		info.Initial = v.seed
	case v.kind == KindAlias && len(v.seed) > 0:
		info.Initial = v.seed[0]
	}

	for _, owner := range v.ownersLocked() {
		c := v.contributions[owner]
		info.Contributions = append(info.Contributions, ContributionInfo{Component: owner, Order: c.order, Value: c.value})
	}

	return info
}

// ownersLocked returns the contributors in the order their values apply. The
// caller must hold v.mut.
//
// Contributions go in order and then by the ID of the contributor, so the
// result doesn't depend on which one was evaluated first.
func (v *Variable) ownersLocked() []string {
	owners := make([]string, 0, len(v.contributions))
	for owner := range v.contributions {
		owners = append(owners, owner)
	}
	sort.Slice(owners, func(i, j int) bool {
		a, b := v.contributions[owners[i]], v.contributions[owners[j]]
		if a.order != b.order {
			return a.order < b.order
		}
		return owners[i] < owners[j]
	})

	return owners
}

// valueLocked combines the values. The caller must hold v.mut.
//
// For a list, the contributions come after the value of the variable itself.
// For an alias, the last one wins.
func (v *Variable) valueLocked() any {
	owners := v.ownersLocked()

	if v.kind == KindList {
		list := make([]any, 0, len(v.seed)+len(owners))
		list = append(list, v.seed...)
		for _, owner := range owners {
			list = append(list, v.contributions[owner].value)
		}
		return list
	}

	if len(owners) > 1 {
		v.logger.Warn("more than one variable.set sets this variable, the last one wins",
			"setters", owners, "winner", owners[len(owners)-1])
	}
	if len(owners) > 0 {
		return v.contributions[owners[len(owners)-1]].value
	}
	if len(v.seed) > 0 {
		return v.seed[0]
	}
	return nil
}

func isValidType(typ string) bool {
	for _, t := range validTypes {
		if t == typ {
			return true
		}
	}
	return false
}

// checkType reports whether value is of the type.
func checkType(typ string, value any) error {
	if typ == TypeAny {
		return nil
	}
	if got := typeOf(value); got != typ {
		return fmt.Errorf("expected a value of type %s, got %s", typ, got)
	}
	return nil
}

// typeOf returns the type of a decoded value, the way Alloy describes it.
func typeOf(value any) string {
	if value == nil {
		return "null"
	}
	if _, ok := value.(interface{ AlloyCapsule() }); ok {
		return TypeCapsule
	}

	switch reflect.ValueOf(value).Kind() {
	case reflect.String:
		return TypeString
	case reflect.Bool:
		return TypeBool
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
		return TypeNumber
	case reflect.Slice, reflect.Array:
		return TypeArray
	case reflect.Map:
		return TypeObject
	default:
		return TypeCapsule
	}
}

// sameValue reports whether a and b are the same value. Unlike reflect.DeepEqual
// it treats two identical pointers as equal even when what they point to holds
// functions, which DeepEqual never considers equal.
func sameValue(a, b any) bool {
	if as, ok := a.([]any); ok {
		bs, ok := b.([]any)
		if !ok || len(as) != len(bs) {
			return false
		}
		for i := range as {
			if !sameValue(as[i], bs[i]) {
				return false
			}
		}
		return true
	}

	ra, rb := reflect.ValueOf(a), reflect.ValueOf(b)
	if ra.IsValid() && rb.IsValid() && ra.Kind() == reflect.Pointer && rb.Kind() == reflect.Pointer &&
		ra.Type() == rb.Type() && ra.Pointer() == rb.Pointer() {

		return true
	}

	return reflect.DeepEqual(a, b)
}
