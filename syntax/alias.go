package syntax

import (
	"reflect"

	"github.com/grafana/alloy/syntax/internal/syntaxtags"
)

// RegisterAlloyName gives the field of struct type T named name (the name in
// its tag) the name alloyName in Alloy syntax. The original name keeps working
// as an alias: a configuration may use either name, but not both. Marshal
// prints alloyName.
//
// Use it when Alloy has always called a setting something different from the
// upstream struct it now decodes into. For example, Alloy's
// otelcol.processor.interval has always had a "passthrough" block, while
// upstream calls it "pass_through":
//
//	syntax.RegisterAlloyName[intervalprocessor.Config]("pass_through", "passthrough")
//
// RegisterAlloyName must be called before T is first decoded or encoded,
// typically from an init function.
func RegisterAlloyName[T any](name, alloyName string) {
	syntaxtags.RegisterAlloyName(reflect.TypeFor[T](), name, alloyName)
}

// AlloyNames returns the Alloy names registered with [RegisterAlloyName] for
// the fields of the struct type ty, keyed by the name in the field's tag.
func AlloyNames(ty reflect.Type) map[string]string {
	return syntaxtags.AlloyNames(ty)
}
