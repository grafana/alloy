package syntaxtags

import (
	"encoding"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"

	"github.com/grafana/alloy/syntax/scanner"
)

// mapstructureTypes records struct types which must be interpreted using
// `mapstructure` rules rather than `alloy` tags. Types are added when they are
// reached from a mapstructure struct. Struct types that have their own
// `alloy` tags are never added, so every Alloy-owned type keeps following its
// own tags no matter where it is used. In practice the registry matters for
// upstream types, which may have no tags at all.
var mapstructureTypes sync.Map // map[reflect.Type]struct{}

var (
	goTextUnmarshaler = reflect.TypeFor[encoding.TextUnmarshaler]()
	goCapsule         = reflect.TypeFor[interface{ AlloyCapsule() }]()
)

// usesOnlyMapstructureTags reports whether ty has at least one field with a
// `mapstructure` tag and none with an `alloy` tag. Such structs are
// interpreted using `mapstructure` tags without any opt-in.
func usesOnlyMapstructureTags(ty reflect.Type) bool {
	return !hasTag(ty, "alloy") && hasTag(ty, "mapstructure")
}

// hasTag reports whether any field of the struct type ty has a tag named key.
func hasTag(ty reflect.Type, key string) bool {
	for field := range ty.Fields() {
		if _, ok := field.Tag.Lookup(key); ok {
			return true
		}
	}
	return false
}

// registerMapstructureType records that ty follows mapstructure rules, unless
// ty has its own `alloy` tags.
func registerMapstructureType(ty reflect.Type) {
	if !hasTag(ty, "alloy") {
		mapstructureTypes.Store(ty, struct{}{})
	}
}

func isMapstructureType(ty reflect.Type) bool {
	_, ok := mapstructureTypes.Load(ty)
	return ok
}

// GetMapstructure returns the list of fields for a struct type ty, deriving
// them from `mapstructure` tags in the same way the OpenTelemetry Collector's
// confmap package does. GetMapstructure panics if ty is not a struct type.
//
// The rules are:
//
//   - The field name is the name in the `mapstructure` tag, or the Go field
//     name when the tag has no name. Fields tagged `mapstructure:"-"` and
//     unexported fields are skipped.
//   - Fields tagged `mapstructure:",squash"` expose their inner fields as
//     outer fields.
//   - Types implementing encoding.TextUnmarshaler are attributes.
//   - Structs and pointers to structs are blocks.
//   - Slices and arrays of structs are repeated blocks.
//   - Everything else is an attribute.
//   - Every field is optional, unless ty implements [RequiredFielder] and
//     lists the field's name. Upstream structs don't implement it: their
//     required fields are enforced by their own validation.
//
// Every struct type used by a block is registered so that later calls to
// [Get] for that type also use these rules, unless the type has its own
// `alloy` tags.
func GetMapstructure(ty reflect.Type) []Field {
	if k := ty.Kind(); k != reflect.Struct {
		panic(fmt.Sprintf("syntaxtags: GetMapstructure requires struct kind, got %s", k))
	}
	mapstructureTypes.Store(ty, struct{}{})

	var (
		fields    []Field
		usedNames = make(map[string][]int)
	)

	for field := range ty.Fields() {
		name, opts, _ := strings.Cut(field.Tag.Get("mapstructure"), ",")
		if name == "-" {
			continue
		}

		// Embedded structs may be squashed even when their type is unexported,
		// since their exported fields are still promoted.
		squash := slices.Contains(strings.Split(opts, ","), "squash")
		if !field.IsExported() && !(squash && field.Anonymous) {
			continue
		}

		if squash {
			innerType := deferenceType(field.Type)
			if !isStructType(innerType) {
				panic(fmt.Sprintf("syntaxtags: mapstructure squash field requires struct, got %s at %s", innerType, printPathToField(ty, field.Index)))
			}
			// A squashed struct with its own `alloy` tags keeps its own rules.
			registerMapstructureType(innerType)
			for _, inner := range Get(innerType) {
				inner.Index = slices.Concat(field.Index, inner.Index)
				fields = appendUnique(fields, usedNames, ty, inner)
			}
			continue
		}

		if name == "" {
			name = field.Name
		}
		// Dotted names are only meaningful for blocks, where they become
		// nested block names such as `a.b { ... }`.
		nameParts := strings.Split(name, ".")
		for _, part := range nameParts {
			if !scanner.IsValidIdentifier(part) {
				panic(fmt.Sprintf("syntaxtags: mapstructure name %q at %s is not a valid identifier", name, printPathToField(ty, field.Index)))
			}
		}

		f := Field{
			Name:  nameParts,
			Index: field.Index,
			Flags: FlagOptional,
		}
		if blockType, ok := mapstructureBlockType(field.Type); ok {
			f.Flags |= FlagBlock
			registerMapstructureType(blockType)
		} else {
			if len(nameParts) > 1 {
				panic(fmt.Sprintf("syntaxtags: mapstructure name %q at %s: dotted names are only supported for blocks", name, printPathToField(ty, field.Index)))
			}
			f.Flags |= FlagAttr
			registerAttrStructs(field.Type)
		}
		fields = appendUnique(fields, usedNames, ty, f)
	}

	return applyAlloyNames(ty, applyRequired(ty, fields))
}

// RequiredFielder is implemented by mapstructure structs with required
// settings. See syntax.RequiredFielder.
type RequiredFielder interface {
	RequiredFields() []string
}

// applyRequired makes the fields that ty lists in its RequiredFields method
// required. It panics if a name isn't one of fields.
func applyRequired(ty reflect.Type, fields []Field) []Field {
	rf, ok := reflect.New(ty).Interface().(RequiredFielder)
	if !ok {
		return fields
	}
	for _, name := range rf.RequiredFields() {
		i := slices.IndexFunc(fields, func(f Field) bool { return strings.Join(f.Name, ".") == name })
		if i < 0 {
			panic(fmt.Sprintf("syntaxtags: %s lists %q in RequiredFields, but has no field with that name", ty, name))
		}
		fields[i].Flags &^= FlagOptional
	}
	return fields
}

// mapstructureBlockType reports whether a field of type ty should be treated
// as a block, and returns the struct type the block decodes into.
func mapstructureBlockType(ty reflect.Type) (reflect.Type, bool) {
	if isTextUnmarshaler(ty) || isCapsule(ty) {
		return nil, false
	}
	base := deferenceType(ty)
	switch base.Kind() {
	case reflect.Struct:
		return base, true
	case reflect.Slice, reflect.Array:
		elem := base.Elem()
		if isTextUnmarshaler(elem) || isCapsule(elem) {
			return nil, false
		}
		if elem = deferenceType(elem); elem.Kind() == reflect.Struct {
			return elem, true
		}
	}
	return nil, false
}

// registerAttrStructs registers struct types nested inside an attribute's type
// (such as the values of a map[string]SomeStruct) so that they decode as
// objects instead of capsules.
func registerAttrStructs(ty reflect.Type) {
	for {
		if isTextUnmarshaler(ty) || isCapsule(ty) {
			return
		}
		switch ty.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array:
			ty = ty.Elem()
		case reflect.Map:
			ty = ty.Elem()
		case reflect.Struct:
			registerMapstructureType(ty)
			return
		default:
			return
		}
	}
}

// isCapsule reports whether ty is an Alloy capsule: a Go struct, such as a
// secret, which Alloy treats as an opaque value instead of an object.
func isCapsule(ty reflect.Type) bool {
	return ty.Implements(goCapsule) || reflect.PointerTo(ty).Implements(goCapsule)
}

func isTextUnmarshaler(ty reflect.Type) bool {
	return ty.Implements(goTextUnmarshaler) || reflect.PointerTo(ty).Implements(goTextUnmarshaler)
}

func appendUnique(fields []Field, usedNames map[string][]int, ty reflect.Type, f Field) []Field {
	fullName := strings.Join(f.Name, ".")
	if first, used := usedNames[fullName]; used {
		panic(fmt.Sprintf("syntaxtags: field name %s already used by %s", fullName, printPathToField(ty, first)))
	}
	usedNames[fullName] = f.Index
	return append(fields, f)
}
