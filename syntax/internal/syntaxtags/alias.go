package syntaxtags

import (
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
)

var (
	alloyNamesMut sync.RWMutex
	// alloyNames maps a struct type to the Alloy names of some of its fields,
	// keyed by the name in the field's tag.
	alloyNames = map[reflect.Type]map[string]string{}
)

// RegisterAlloyName gives a field of the struct type ty a different name in
// Alloy syntax. See syntax.RegisterAlloyName.
func RegisterAlloyName(ty reflect.Type, name, alloyName string) {
	if ty.Kind() != reflect.Struct {
		panic(fmt.Sprintf("syntaxtags: RegisterAlloyName requires struct kind, got %s", ty.Kind()))
	}
	alloyNamesMut.Lock()
	defer alloyNamesMut.Unlock()
	if alloyNames[ty] == nil {
		alloyNames[ty] = map[string]string{}
	}
	if _, ok := alloyNames[ty][name]; ok {
		panic(fmt.Sprintf("syntaxtags: Alloy name for %s.%s registered more than once", ty, name))
	}
	alloyNames[ty][name] = alloyName
}

// applyAlloyNames renames the fields of ty registered with
// [RegisterAlloyName] and records their original names as aliases.
func applyAlloyNames(ty reflect.Type, fields []Field) []Field {
	names := AlloyNames(ty)
	if len(names) == 0 {
		return fields
	}

	used := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		used[strings.Join(f.Name, ".")] = struct{}{}
	}

	for name, alloyName := range names {
		i := slices.IndexFunc(fields, func(f Field) bool { return strings.Join(f.Name, ".") == name })
		if i < 0 {
			panic(fmt.Sprintf("syntaxtags: %s has no field named %q to give the Alloy name %q", ty, name, alloyName))
		}
		if _, clash := used[alloyName]; clash {
			panic(fmt.Sprintf("syntaxtags: Alloy name %q for %s.%s is already used by another field", alloyName, ty, name))
		}
		used[alloyName] = struct{}{}

		f := fields[i]
		f.Aliases = append(slices.Clone(f.Aliases), f.Name)
		f.Name = strings.Split(alloyName, ".")
		fields = slices.Clone(fields)
		fields[i] = f
	}
	return fields
}

// AlloyNames returns the Alloy names registered for fields of ty, keyed by the
// name in the field's tag.
func AlloyNames(ty reflect.Type) map[string]string {
	alloyNamesMut.RLock()
	defer alloyNamesMut.RUnlock()
	return maps.Clone(alloyNames[ty])
}
