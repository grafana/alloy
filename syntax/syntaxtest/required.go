package syntaxtest

import (
	"bytes"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/ast"
	"github.com/grafana/alloy/syntax/internal/syntaxtags"
	"github.com/grafana/alloy/syntax/internal/tagcache"
	"github.com/grafana/alloy/syntax/parser"
	"github.com/grafana/alloy/syntax/printer"
)

// checkRequired reports settings whose required-ness differs between what
// decoding does and what the types declare. See [requiredProblems].
func checkRequired[T any](t *testing.T, configs []string, o options) {
	t.Helper()
	problems, err := requiredProblems[T](configs, o)
	if err != nil {
		t.Errorf("checking required settings: %v", err)
		return
	}
	if len(problems) > 0 {
		t.Errorf("required settings of %s differ from what decoding does:\n  %s",
			reflect.TypeFor[T](), strings.Join(problems, "\n  "))
	}
}

// requiredProblems compares two sets of settings of T:
//
//   - the settings that decoding requires: those whose removal from one of
//     configs makes decoding fail because they're missing, and
//   - the settings that T's types list in RequiredFields, from
//     [syntax.RequiredFielder].
//
// `alloy` tags without ",optional" don't count as a declaration. So before a
// type moves from `alloy` to `mapstructure` tags, while decoding still follows
// the `alloy` tags, every required setting must already be listed. The lists
// then keep decoding the same after the move, when `mapstructure` tags have
// no other way to mark a setting required.
//
// Only types in Alloy's own packages are checked: upstream types enforce their
// required settings with their own validation.
func requiredProblems[T any](configs []string, o options) ([]string, error) {
	actual, err := RequiredSettings[T](configs)
	if err != nil {
		return nil, err
	}

	used := map[string]struct{}{}
	for _, config := range configs {
		f, err := parser.ParseFile("", []byte(config))
		if err != nil {
			return nil, err
		}
		markUsed(f.Body, reflect.TypeFor[T](), "", used)
	}

	var (
		problems []string
		fixes    = map[reflect.Type][]string{} // The RequiredFields each type needs.
		wrong    = map[reflect.Type]bool{}     // Types whose RequiredFields is wrong.
	)
	walkRequired(structType(reflect.TypeFor[T]()), "", o.ignoreTypes, map[reflect.Type]bool{}, func(path string, owner reflect.Type, name string, declared bool) {
		if _, isUsed := used[path]; !isUsed {
			return // No case sets it, so removing it can't be tried.
		}
		if actual[path] {
			fixes[owner] = append(fixes[owner], name)
		}
		switch {
		case actual[path] && !declared:
			wrong[owner] = true
			problems = append(problems, fmt.Sprintf("%s is required, but %s doesn't list it in RequiredFields", path, owner))
		case !actual[path] && declared:
			wrong[owner] = true
			problems = append(problems, fmt.Sprintf("%s is listed in %s.RequiredFields, but decoding succeeds without it", path, owner))
		}
	})
	if len(problems) == 0 {
		return nil, nil
	}

	var types []reflect.Type
	for ty := range wrong {
		types = append(types, ty)
	}
	sort.Slice(types, func(i, j int) bool { return types[i].String() < types[j].String() })
	problems = append(problems, "If decoding is right, the methods are:")
	for _, ty := range types {
		names := slices.Compact(slices.Sorted(slices.Values(fixes[ty])))
		if len(names) == 0 {
			problems = append(problems, fmt.Sprintf("  %s needs no RequiredFields method", ty.Name()))
			continue
		}
		problems = append(problems, fmt.Sprintf("  func (%s) RequiredFields() []string { return []string{\"%s\"} }",
			ty.Name(), strings.Join(names, `", "`)))
	}
	return problems, nil
}

// walkRequired calls fn for every setting of ty, except labels and enums, with
// the struct type that owns its field, its name there, and whether that type
// lists it in RequiredFields. Settings owned by types outside Alloy's packages are
// skipped, but their blocks are still walked.
func walkRequired(ty reflect.Type, prefix string, ignoreTypes map[reflect.Type]struct{}, visiting map[reflect.Type]bool, fn func(path string, owner reflect.Type, name string, declared bool)) {
	if ty == nil || visiting[ty] {
		return
	}
	visiting[ty] = true
	defer delete(visiting, ty)

	for _, f := range syntaxtags.Get(ty) {
		if f.Flags&(syntaxtags.FlagLabel|syntaxtags.FlagEnum) != 0 || fromIgnoredType(ty, f, ignoreTypes) {
			continue
		}
		path := prefix + strings.Join(f.Name, ".")
		owner := ownerType(ty, f)
		if isAlloyType(owner) {
			name := strings.Join(f.Name, ".")
			if len(f.Aliases) > 0 {
				name = strings.Join(f.Aliases[0], ".") // The name in the field's tag.
			}
			fn(path, owner, name, declaresRequired(owner, name))
		}
		if f.Flags&syntaxtags.FlagBlock != 0 {
			walkRequired(structType(fieldType(ty, f)), path+".", ignoreTypes, visiting, fn)
		}
	}
}

// declaresRequired reports whether owner lists name in its RequiredFields.
func declaresRequired(owner reflect.Type, name string) bool {
	rf, ok := reflect.New(owner).Interface().(syntax.RequiredFielder)
	return ok && slices.Contains(rf.RequiredFields(), name)
}

// ownerType returns the struct type that directly holds the field f of ty,
// which differs from ty when f is squashed in from an embedded struct.
func ownerType(ty reflect.Type, f syntaxtags.Field) reflect.Type {
	ty = deref(ty)
	for _, i := range f.Index[:len(f.Index)-1] {
		ty = deref(ty.Field(i).Type)
	}
	return ty
}

func isAlloyType(ty reflect.Type) bool {
	return strings.HasPrefix(ty.PkgPath(), "github.com/grafana/alloy/")
}

// RequiredSettings tries removing each setting from each of configs, which
// must decode into a T. It returns the path of every setting it tried, such as
// "client.endpoint", and whether it's required: whether removing it made
// decoding fail because it's missing. A failure from another rule, such as a
// Validate method that needs at least one of two settings, doesn't make a
// setting required.
func RequiredSettings[T any](configs []string) (map[string]bool, error) {
	required := map[string]bool{}
	for _, config := range configs {
		f, err := parser.ParseFile("", []byte(config))
		if err != nil {
			return nil, err
		}

		var walk func(body *ast.Body, ty reflect.Type, prefix string) error
		walk = func(body *ast.Body, ty reflect.Type, prefix string) error {
			if ty = structType(ty); ty == nil {
				return nil
			}
			ti := tagcache.Get(ty)
			orig := *body
			for i, stmt := range orig {
				var name string
				switch stmt := stmt.(type) {
				case *ast.AttributeStmt:
					name = stmt.Name.Name
				case *ast.BlockStmt:
					name = strings.Join(stmt.Name, ".")
				}
				tf, ok := ti.TagLookup[name]
				if !ok {
					continue
				}
				path := prefix + strings.Join(tf.Name, ".")

				*body = slices.Delete(slices.Clone(orig), i, i+1)
				decodeErr, err := decodes[T](f)
				*body = orig
				if err != nil {
					return err
				}
				required[path] = required[path] || isMissing(decodeErr, name)

				if block, isBlock := stmt.(*ast.BlockStmt); isBlock {
					if err := walk(&block.Body, fieldType(ty, tf), path+"."); err != nil {
						return err
					}
				}
			}
			return nil
		}
		if err := walk(&f.Body, reflect.TypeFor[T](), ""); err != nil {
			return nil, err
		}
	}
	return required, nil
}

// decodes returns the error from decoding f into a T, if any. The second error
// is from printing f.
func decodes[T any](f *ast.File) (error, error) {
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, f); err != nil {
		return nil, err
	}
	var v T
	return syntax.Unmarshal(buf.Bytes(), &v), nil
}

// isMissing reports whether err says that the setting name is missing.
func isMissing(err error, name string) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, fmt.Sprintf("missing required attribute %q", name)) ||
		strings.Contains(msg, fmt.Sprintf("missing required block %q", name))
}
