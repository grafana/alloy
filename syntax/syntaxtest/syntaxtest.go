// Package syntaxtest tests that Alloy configuration decodes into a Go type,
// such as a component's arguments, the way it should.
//
// [TestDecode] runs a list of cases and then checks that, together, the
// cases use every setting of the type, under each of its names. This catches
// settings that are renamed, dropped, or never tested, whether the type uses
// `alloy` or `mapstructure` tags.
package syntaxtest

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/ast"
	"github.com/grafana/alloy/syntax/internal/syntaxtags"
	"github.com/grafana/alloy/syntax/internal/tagcache"
	"github.com/grafana/alloy/syntax/parser"
)

// Case is an Alloy configuration and what decoding it should give.
type Case[T any] struct {
	Name   string
	Config string // Alloy syntax.

	// Expected is the decoded value. It is checked when Error and Check are
	// empty.
	Expected T
	// Check, if set, checks the decoded value instead of Expected.
	Check func(t *testing.T, actual T)
	// Error, if set, is part of the expected decoding error.
	Error string
	// SkipCoverage leaves the case out of the coverage check, for a case whose
	// result isn't checked exactly.
	SkipCoverage bool
}

// Option changes how [TestDecode] works.
type Option func(*options)

type options struct {
	ignoreTypes map[reflect.Type]struct{}
}

// IgnoreType leaves the settings of struct type T out of the coverage check,
// wherever T is used as a block or squashed into another struct. Use it for
// shared types that are tested on their own.
func IgnoreType[T any]() Option {
	return func(o *options) {
		o.ignoreTypes[reflect.TypeFor[T]()] = struct{}{}
	}
}

// TestDecode decodes each case into a T and checks the result.
//
// It then checks coverage: the cases that decode without error, other than
// those with SkipCoverage, must use every setting of T at least once. Each
// name of a setting with an alias counts separately, so both names are
// tested.
//
// Last, it checks required settings: removing a setting from one of the cases
// that decode must make decoding fail exactly when the setting's struct lists
// it in RequiredFields. See [syntax.RequiredFielder].
func TestDecode[T any](t *testing.T, cases []Case[T], opts ...Option) {
	t.Helper()

	o := options{ignoreTypes: map[reflect.Type]struct{}{}}
	for _, opt := range opts {
		opt(&o)
	}

	var valid, covering []string
	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			var actual T
			err := syntax.Unmarshal([]byte(tc.Config), &actual)
			if tc.Error != "" {
				require.ErrorContains(t, err, tc.Error)
				return
			}
			require.NoError(t, err)
			if tc.Check != nil {
				tc.Check(t, actual)
			} else {
				require.Equal(t, tc.Expected, actual)
			}
			valid = append(valid, tc.Config)
			if !tc.SkipCoverage {
				covering = append(covering, tc.Config)
			}
		})
	}

	if missing := uncovered(reflect.TypeFor[T](), covering, o); len(missing) > 0 {
		t.Errorf("no case sets these settings of %s; add a case or use IgnoreType:\n  %s",
			reflect.TypeFor[T](), strings.Join(missing, "\n  "))
	}
	checkRequired[T](t, valid, o)
}

// uncovered returns the settings of ty that none of configs sets.
func uncovered(ty reflect.Type, configs []string, o options) []string {
	used := map[string]struct{}{}
	for _, config := range configs {
		f, err := parser.ParseFile("", []byte(config))
		if err != nil {
			continue // Decoding already reported it.
		}
		markUsed(f.Body, ty, "", used)
	}

	var missing []string
	var settings []string
	walkSchema(structType(ty), "", o.ignoreTypes, map[reflect.Type]bool{}, &settings)
	for _, path := range settings {
		if _, isUsed := used[path]; !isUsed {
			missing = append(missing, path)
		}
	}
	return missing
}

// walkSchema appends the path of every setting of ty to out, in schema order,
// such as "endpoint" and "endpoint.url". A setting with an alias is listed
// once for each name.

func walkSchema(ty reflect.Type, prefix string, ignoreTypes map[reflect.Type]struct{}, visiting map[reflect.Type]bool, out *[]string) {
	if ty == nil || visiting[ty] {
		return
	}
	visiting[ty] = true
	defer delete(visiting, ty)

	for _, f := range syntaxtags.Get(ty) {
		switch {
		case f.Flags&syntaxtags.FlagLabel != 0, fromIgnoredType(ty, f, ignoreTypes):
			continue
		case f.Flags&syntaxtags.FlagEnum != 0:
			// The blocks of an enum are named after the enum, such as stage.cri.
			walkSchema(structType(fieldType(ty, f)), prefix+strings.Join(f.Name, ".")+".", ignoreTypes, visiting, out)
			continue
		}

		for _, name := range names(f) {
			*out = append(*out, prefix+name)
		}
		if f.Flags&syntaxtags.FlagBlock != 0 {
			walkSchema(structType(fieldType(ty, f)), prefix+strings.Join(f.Name, ".")+".", ignoreTypes, visiting, out)
		}
	}
}

// markUsed records the settings that body sets. Settings under an alias are
// recorded under the alias, and their children under the main name.
func markUsed(body ast.Body, ty reflect.Type, prefix string, used map[string]struct{}) {
	ty = structType(ty)
	if ty == nil {
		return
	}
	ti := tagcache.Get(ty)

	for _, stmt := range body {
		var (
			name  string
			inner ast.Body
		)
		switch stmt := stmt.(type) {
		case *ast.AttributeStmt:
			name = stmt.Name.Name
		case *ast.BlockStmt:
			name, inner = strings.Join(stmt.Name, "."), stmt.Body
		default:
			continue
		}

		main, fieldTy := name, reflect.Type(nil)
		if tf, ok := ti.TagLookup[name]; ok {
			main, fieldTy = strings.Join(tf.Name, "."), fieldType(ty, tf)
		} else if eb, ok := ti.EnumLookup[name]; ok {
			fieldTy = fieldType(structType(fieldType(ty, eb.EnumField)), eb.BlockField)
		} else {
			continue
		}
		used[prefix+name] = struct{}{}
		if inner != nil {
			markUsed(inner, fieldTy, prefix+main+".", used)
		}
	}
}

func names(f syntaxtags.Field) []string {
	out := []string{strings.Join(f.Name, ".")}
	for _, alias := range f.Aliases {
		out = append(out, strings.Join(alias, "."))
	}
	return out
}

// fromIgnoredType reports whether f is of an ignored type, or is squashed into
// ty from one.
func fromIgnoredType(ty reflect.Type, f syntaxtags.Field, ignoreTypes map[reflect.Type]struct{}) bool {
	for _, i := range f.Index {
		ty = deref(ty).Field(i).Type
		if _, ok := ignoreTypes[structType(ty)]; ok {
			return true
		}
	}
	return false
}

func fieldType(ty reflect.Type, f syntaxtags.Field) reflect.Type {
	for _, i := range f.Index {
		ty = deref(ty)
		ty = ty.Field(i).Type
	}
	return ty
}

// structType returns the struct type that a block of type ty decodes into, or
// nil if it isn't a struct.
func structType(ty reflect.Type) reflect.Type {
	for ty != nil {
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			ty = ty.Elem()
		case reflect.Struct:
			return ty
		default:
			return nil
		}
	}
	return nil
}

func deref(ty reflect.Type) reflect.Type {
	for ty.Kind() == reflect.Pointer {
		ty = ty.Elem()
	}
	return ty
}
