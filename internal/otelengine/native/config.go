package native

import (
	"fmt"
	"reflect"
	"strings"

	"github.com/go-viper/mapstructure/v2"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"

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

// setDefaultsHook applies SetToDefault to each struct decoded from a map, and
// records it in blocks for validation.
func setDefaultsHook(blocks *[]reflect.Value) mapstructure.DecodeHookFuncValue {
	return func(from, to reflect.Value) (any, error) {
		if from.Kind() != reflect.Map || to.Kind() != reflect.Struct || !to.CanAddr() {
			return from.Interface(), nil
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
