package native

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/syntax"
)

// Config is the YAML configuration of a native component. It holds the
// component's own config struct.
type Config struct {
	value   reflect.Value // A pointer to the config struct.
	decoded bool
}

var (
	_ confmap.Unmarshaler  = (*Config)(nil)
	_ otelcomponent.Config = (*Config)(nil)
)

func newConfig(ty reflect.Type) *Config {
	v := reflect.New(ty)
	if d, ok := v.Interface().(syntax.Defaulter); ok {
		d.SetToDefault()
	}
	return &Config{value: v}
}

// DecodeConfig decodes conf the way the OTel Engine decodes the YAML
// configuration of the Alloy component name, and returns the config struct.
// Tests use it with [ConfigOf] to check that YAML and Alloy syntax agree.
func DecodeConfig(name string, conf map[string]any) (any, error) {
	nc, err := lookup(name)
	if err != nil {
		return nil, err
	}
	cfg := newConfig(nc.configType)
	if err := cfg.Unmarshal(confmap.NewFromStringMap(conf)); err != nil {
		return nil, err
	}
	return cfg.value.Elem().Interface(), nil
}

// ConfigOf returns the part of args, the arguments of the Alloy component
// name, that the OTel Engine decodes from YAML: args without its wiring
// fields, such as forward_to.
func ConfigOf(name string, args any) (any, error) {
	nc, err := lookup(name)
	if err != nil {
		return nil, err
	}
	if nc.configPath == nil {
		return args, nil
	}
	return reflect.ValueOf(args).FieldByIndex(nc.configPath).Interface(), nil
}

func lookup(name string) (*nativeComponent, error) {
	reg, ok := component.Get(name)
	if !ok {
		return nil, fmt.Errorf("native: component %q is not registered", name)
	}
	return newNativeComponent(reg)
}

// Unmarshal implements confmap.Unmarshaler.
func (c *Config) Unmarshal(conf *confmap.Conf) error {
	c.decoded = true
	return decode(conf.ToStringMap(), c.value)
}

// Validate implements xconfmap.Validator. Unmarshal already validates the
// config, so this only matters for a config that wasn't unmarshaled.
func (c *Config) Validate() error {
	if c.decoded {
		return nil
	}
	return decode(nil, c.value)
}

// decode decodes input into the struct that out points to, the way Alloy
// syntax decodes the same settings: each struct decoded from a map, which is
// a block in Alloy syntax, gets its SetToDefault before it's decoded and its
// Validate after, inner blocks first. Structs that input doesn't set are
// neither reset nor validated.
func decode(input map[string]any, out reflect.Value) error {
	if input == nil {
		input = map[string]any{}
	}

	var blocks []reflect.Value
	dec, err := mapstructure.NewDecoder(&mapstructure.DecoderConfig{
		Result:      out.Interface(),
		ErrorUnused: true,
		DecodeHook: mapstructure.ComposeDecodeHookFunc(
			targetHook,
			setDefaultsHook(&blocks),
			mapstructure.StringToTimeDurationHookFunc(),
			mapstructure.TextUnmarshallerHookFunc(),
		),
	})
	if err != nil {
		return err
	}
	if err := dec.Decode(input); err != nil {
		return err
	}
	clearEmptySquashedPointers(out)

	for i := len(blocks) - 1; i >= 0; i-- {
		if v, ok := blocks[i].Interface().(syntax.Validator); ok {
			if err := v.Validate(); err != nil {
				return err
			}
		}
	}
	return nil
}

// clearEmptySquashedPointers sets squashed struct pointers that no setting
// filled back to nil. mapstructure allocates them whenever it decodes their
// parent, while Alloy syntax allocates them only when one of their settings
// is set.
func clearEmptySquashedPointers(v reflect.Value) {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			clearEmptySquashedPointers(v.Elem())
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			clearEmptySquashedPointers(v.Index(i))
		}
	case reflect.Struct:
		for i := range v.NumField() {
			f, field := v.Type().Field(i), v.Field(i)
			if !f.IsExported() {
				continue
			}
			if f.Type.Kind() == reflect.Pointer && strings.Contains(f.Tag.Get("mapstructure"), ",squash") &&
				!field.IsNil() && field.Elem().IsZero() {
				field.SetZero()
				continue
			}
			clearEmptySquashedPointers(field)
		}
	}
}

// setDefaultsHook checks the required settings of each struct decoded from a
// map, applies its SetToDefault, and records it in blocks for validation.
func setDefaultsHook(blocks *[]reflect.Value) mapstructure.DecodeHookFuncValue {
	return func(from, to reflect.Value) (any, error) {
		if from.Kind() != reflect.Map || to.Kind() != reflect.Struct || !to.CanAddr() {
			return from.Interface(), nil
		}
		if err := checkRequired(to.Type(), from); err != nil {
			return nil, err
		}
		ptr := to.Addr()
		_, isDefaulter := ptr.Interface().(syntax.Defaulter)
		_, isValidator := ptr.Interface().(syntax.Validator)
		if isDefaulter {
			ptr.Interface().(syntax.Defaulter).SetToDefault()
		}
		if isDefaulter || isValidator {
			*blocks = append(*blocks, ptr)
		}
		return from.Interface(), nil
	}
}

// checkRequired returns an error if m, the settings of a struct of type ty,
// lacks a setting that ty or a struct squashed into it lists in its
// RequiredFields, as Alloy syntax does when decoding the same block.
func checkRequired(ty reflect.Type, m reflect.Value) error {
	if rf, ok := reflect.New(ty).Interface().(syntax.RequiredFielder); ok {
		for _, name := range rf.RequiredFields() {
			if !m.MapIndex(reflect.ValueOf(name)).IsValid() {
				return fmt.Errorf("missing required setting %q", name)
			}
		}
	}
	for f := range ty.Fields() {
		if !strings.Contains(f.Tag.Get("mapstructure"), ",squash") {
			continue
		}
		inner := f.Type
		if inner.Kind() == reflect.Pointer {
			inner = inner.Elem()
		}
		if inner.Kind() == reflect.Struct {
			if err := checkRequired(inner, m); err != nil {
				return err
			}
		}
	}
	return nil
}

// targetHook decodes a map of labels into a discovery.Target.
func targetHook(_ reflect.Type, to reflect.Type, data any) (any, error) {
	if to != reflect.TypeFor[discovery.Target]() {
		return data, nil
	}
	m, ok := data.(map[string]any)
	if !ok {
		return data, nil
	}
	labels := make(map[string]string, len(m))
	for k, v := range m {
		s, ok := v.(string)
		if !ok {
			return nil, fmt.Errorf("target label %q must be a string, got %T", k, v)
		}
		labels[k] = s
	}
	return discovery.NewTargetFromMap(labels), nil
}
