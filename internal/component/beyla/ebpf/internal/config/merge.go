package config

import (
	"fmt"
	"reflect"
	"slices"
)

// Effective returns the configuration beyla.ebpf runs with. The configs are
// merged in order, then the configuration set inline in beyla.ebpf is merged
// last, so a later value overrides an earlier one. The merged result is
// validated as a whole. Without configs, it returns the arguments unchanged.
func (args Arguments) Effective() (Arguments, error) {
	if len(args.Configs) == 0 {
		return args, nil
	}

	var merged Config

	for i, fragment := range args.Configs {
		if fragment.Config == nil {
			return Arguments{}, fmt.Errorf("configs[%d] is empty", i)
		}

		if err := Merge(&merged, *fragment.Config); err != nil {
			return Arguments{}, fmt.Errorf("merging configs[%d]: %w", i, err)
		}
	}

	if err := Merge(&merged, args.Config); err != nil {
		return Arguments{}, fmt.Errorf("merging the inline configuration: %w", err)
	}

	effective := args
	effective.Config = merged
	effective.Configs = nil

	if err := effective.validate(true); err != nil {
		return Arguments{}, err
	}

	return effective, nil
}

// Merge overlays src onto dst. The rules, by kind of value:
//
//   - Scalars: a non-zero value in src replaces the one in dst. A zero value
//     can't be told apart from an unset one, except for pointers, where nil
//     means unset.
//   - Blocks: merged field by field.
//   - Lists of blocks: appended.
//   - Lists of strings: appended, skipping entries that are already there.
//   - Lists of other values, such as histogram buckets: replaced.
//   - Maps: merged by key, and the value in src wins.
//   - Selections: merged by section, combining the include and exclude lists.
func Merge(dst *Config, src Config) error {
	return mergeValue(reflect.ValueOf(dst).Elem(), reflect.ValueOf(src))
}

var selectionsType = reflect.TypeFor[Selections]()

func mergeValue(dst, src reflect.Value) error {
	switch dst.Kind() {
	case reflect.Struct:
		return mergeStruct(dst, src)

	case reflect.Pointer:
		return mergePointer(dst, src)

	case reflect.Slice:
		return mergeSlice(dst, src)

	case reflect.Map:
		mergeMap(dst, src)

		return nil

	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String:
		if !src.IsZero() {
			dst.Set(src)
		}

		return nil

	default:
		return fmt.Errorf("can't merge a value of type %s", dst.Type())
	}
}

func mergeStruct(dst, src reflect.Value) error {
	for i := range dst.NumField() {
		field := dst.Type().Field(i)

		if !field.IsExported() {
			continue
		}

		if err := mergeValue(dst.Field(i), src.Field(i)); err != nil {
			return fmt.Errorf("%s: %w", field.Name, err)
		}
	}

	return nil
}

func mergePointer(dst, src reflect.Value) error {
	if src.IsNil() {
		return nil
	}

	if dst.Type().Elem().Kind() == reflect.Struct {
		if dst.IsNil() {
			dst.Set(reflect.New(dst.Type().Elem()))
		}

		return mergeValue(dst.Elem(), src.Elem())
	}

	// A set pointer to a scalar always wins, even when it points to a zero value.
	copied := reflect.New(dst.Type().Elem())
	copied.Elem().Set(src.Elem())
	dst.Set(copied)

	return nil
}

func mergeSlice(dst, src reflect.Value) error {
	if src.Len() == 0 {
		return nil
	}

	if dst.Type() == selectionsType {
		mergeSelections(dst, src)

		return nil
	}

	switch dst.Type().Elem().Kind() {
	case reflect.Struct:
		// Copy through a merge into a zero value, so nothing is shared with src.
		for i := range src.Len() {
			item := reflect.New(dst.Type().Elem()).Elem()

			if err := mergeValue(item, src.Index(i)); err != nil {
				return err
			}

			dst.Set(reflect.Append(dst, item))
		}

	case reflect.String:
		for i := range src.Len() {
			if !containsValue(dst, src.Index(i)) {
				dst.Set(reflect.Append(dst, src.Index(i)))
			}
		}

	default:
		dst.Set(reflect.AppendSlice(reflect.MakeSlice(dst.Type(), 0, src.Len()), src))
	}

	return nil
}

func mergeMap(dst, src reflect.Value) {
	if src.Len() == 0 {
		return
	}

	if dst.IsNil() {
		dst.Set(reflect.MakeMapWithSize(dst.Type(), src.Len()))
	}

	for _, key := range src.MapKeys() {
		value := src.MapIndex(key)

		if value.Kind() == reflect.Slice {
			value = reflect.AppendSlice(reflect.MakeSlice(value.Type(), 0, value.Len()), value)
		}

		dst.SetMapIndex(key, value)
	}
}

func mergeSelections(dst, src reflect.Value) {
	merged := slices.Clone(dst.Interface().(Selections))

	for _, selection := range src.Interface().(Selections) {
		index := slices.IndexFunc(merged, func(s Selection) bool { return s.Section == selection.Section })

		if index < 0 {
			merged = append(merged, Selection{
				Section: selection.Section,
				Include: slices.Clone(selection.Include),
				Exclude: slices.Clone(selection.Exclude),
			})

			continue
		}

		// Copy before appending, so a shared backing array isn't written to.
		merged[index].Include = appendMissing(slices.Clone(merged[index].Include), selection.Include)
		merged[index].Exclude = appendMissing(slices.Clone(merged[index].Exclude), selection.Exclude)
	}

	dst.Set(reflect.ValueOf(merged))
}

func appendMissing(dst, src []string) []string {
	for _, item := range src {
		if !slices.Contains(dst, item) {
			dst = append(dst, item)
		}
	}

	return dst
}

func containsValue(list, item reflect.Value) bool {
	for i := range list.Len() {
		if list.Index(i).Equal(item) {
			return true
		}
	}

	return false
}
