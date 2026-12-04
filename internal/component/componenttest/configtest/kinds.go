package configtest

import (
	"fmt"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"

)

// Upstream is the kind of an Alloy component that wraps an OpenTelemetry
// Collector component, such as otelcol.exporter.otlphttp. The OTel Engine runs
// the upstream component, so the otel side is decoded by factory, and compared
// with the upstream config that the alloy side's Convert method returns.
//
// Every setting of upstream's config must be set in some otel section, unless
// it's [NotInAlloy]. Upstream's settings are found by marshaling the decoded
// otel sections, so a setting a new upstream version adds fails the test until
// a file sets it.
func Upstream[T any](factory otelcomponent.Factory) Kind[T] {
	return Kind[T]{
		decodeOTel: func(conf map[string]any) (any, error) {
			cfg := factory.CreateDefaultConfig()
			if err := confmap.NewFromStringMap(conf).Unmarshal(cfg); err != nil {
				return nil, err
			}
			if err := confmap.Validate(cfg); err != nil {
				return nil, err
			}
			return cfg, nil
		},
		fromAlloy: func(args T) (any, error) {
			type converter interface {
				Convert() (otelcomponent.Config, error)
			}
			c, ok := any(args).(converter)
			if !ok {
				c, ok = any(&args).(converter)
			}
			if !ok {
				return nil, fmt.Errorf("%T has no Convert method", args)
			}
			return c.Convert()
		},
		marshalOTel: func(cfg any) (map[string]any, error) {
			conf := confmap.New()
			if err := conf.Marshal(cfg); err != nil {
				return nil, err
			}
			return conf.ToStringMap(), nil
		},
	}
}
