package bridge

import (
	"fmt"
	"reflect"
	"sort"
	"sync"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/pipeline"
	otelprocessor "go.opentelemetry.io/collector/processor"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/processor"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/syntax"
)

// ProcessorArguments are the arguments of a bridged processor component. T is
// the upstream configuration struct, such as batchprocessor.Config.
//
// The fields of T are exposed as top-level attributes and blocks named after
// their `mapstructure` tags, next to the Alloy-only output and debug_metrics
// blocks.
type ProcessorArguments[T any] struct {
	Config T `alloy:",squash"`

	// Output configures where to send processed data. Required.
	Output *otelcol.ConsumerArguments `alloy:"output,block"`

	// DebugMetrics configures component internal metrics. Optional.
	DebugMetrics otelcolCfg.DebugMetricsArguments `alloy:"debug_metrics,block,optional"`
}

// RequiredFields implements syntax.RequiredFielder.
func (ProcessorArguments[T]) RequiredFields() []string { return []string{"output"} }

var (
	_ processor.Arguments = ProcessorArguments[struct{}]{}
	_ syntax.Defaulter    = (*ProcessorArguments[struct{}])(nil)
	_ syntax.Unmarshaler  = (*ProcessorArguments[struct{}])(nil)
)

// processorArgumentsPlain has the same fields as ProcessorArguments but none
// of its methods, so it can be decoded without recursing into UnmarshalAlloy.
type processorArgumentsPlain[T any] ProcessorArguments[T]

func (args *processorArgumentsPlain[T]) SetToDefault() {
	(*ProcessorArguments[T])(args).SetToDefault()
}

// SetToDefault implements syntax.Defaulter.
func (args *ProcessorArguments[T]) SetToDefault() {
	*args = ProcessorArguments[T]{Config: *defaultConfig[T]()}
	args.DebugMetrics.SetToDefault()
}

// UnmarshalAlloy implements syntax.Unmarshaler.
//
// The body is evaluated twice. The first pass decodes into the arguments, so
// Alloy reports unknown names, blocks used as attributes, and values of the
// wrong type with source positions. The second pass decodes the same body into
// a BlockMap, which records exactly the settings the user wrote. Those
// settings, without the Alloy-only blocks, are then decoded on top of the
// default configuration with confmap and validated, so the result is what the
// Collector would produce from the equivalent YAML.
func (args *ProcessorArguments[T]) UnmarshalAlloy(f func(any) error) error {
	var typed processorArgumentsPlain[T]
	if err := f(&typed); err != nil {
		return err
	}

	var raw syntax.BlockMap
	if err := f(&raw); err != nil {
		return err
	}
	delete(raw, "output")
	delete(raw, "debug_metrics")
	settings, err := normalize(map[string]any(raw), reflect.TypeFor[T]())
	if err != nil {
		return err
	}

	cfg := defaultConfig[T]()
	if err := confmap.NewFromStringMap(settings.(map[string]any)).Unmarshal(cfg); err != nil {
		return err
	}
	if err := confmap.Validate(cfg); err != nil {
		return err
	}

	typed.Config = *cfg
	*args = ProcessorArguments[T](typed)
	return nil
}

// Convert implements processor.Arguments.
func (args ProcessorArguments[T]) Convert() (otelcomponent.Config, error) {
	cfg := args.Config
	return &cfg, nil
}

// Extensions implements processor.Arguments.
func (args ProcessorArguments[T]) Extensions() map[otelcomponent.ID]otelcomponent.Component {
	return nil
}

// Exporters implements processor.Arguments.
func (args ProcessorArguments[T]) Exporters() map[pipeline.Signal]map[otelcomponent.ID]otelcomponent.Component {
	return nil
}

// NextConsumers implements processor.Arguments.
func (args ProcessorArguments[T]) NextConsumers() *otelcol.ConsumerArguments {
	return args.Output
}

// DebugMetricsConfig implements processor.Arguments.
func (args ProcessorArguments[T]) DebugMetricsConfig() otelcolCfg.DebugMetricsArguments {
	return args.DebugMetrics
}

// ProcessorOptions customizes how an upstream processor is exposed in Alloy.
type ProcessorOptions[T any] struct {
	// Name of the Alloy component. Defaults to "otelcol.processor.<type>",
	// where <type> is the upstream factory type.
	Name string

	// Stability of the Alloy component. Required.
	Stability featuregate.Stability

	// Defaults optionally overrides upstream defaults. Use it only to keep
	// backwards compatibility with defaults Alloy already documents.
	Defaults func(cfg *T)

	// AlloyNames maps upstream `mapstructure` names of top-level fields of T to
	// the names Alloy has always used for them. Both names are accepted, and
	// Alloy prints its own name. Use it only to keep backwards compatibility.
	AlloyNames map[string]string
}

// Processor describes a bridged processor.
type Processor struct {
	// Name of the Alloy component.
	Name string

	// Factory is the upstream processor factory.
	Factory otelprocessor.Factory

	// NewArguments returns the Alloy arguments for an upstream configuration.
	// cfg must have been created by Factory.
	NewArguments func(cfg otelcomponent.Config, output *otelcol.ConsumerArguments) processor.Arguments

	// defaults applies the Alloy-specific overrides of the upstream defaults.
	defaults func(cfg any)
}

// processors maps the upstream configuration type of each bridged processor
// to the processor.
var processors sync.Map // map[reflect.Type]Processor

// defaultConfig returns the default configuration for T: the upstream
// factory's defaults, followed by any Alloy-specific overrides.
func defaultConfig[T any]() *T {
	v, ok := processors.Load(reflect.TypeFor[T]())
	if !ok {
		panic(fmt.Sprintf("bridge: configuration type %s is not registered", reflect.TypeFor[T]()))
	}
	p := v.(Processor)

	cfg := p.Factory.CreateDefaultConfig().(*T)
	if p.defaults != nil {
		p.defaults(cfg)
	}
	return cfg
}

// RegisterProcessor registers an upstream processor as an Alloy component.
// The Alloy schema, defaults and validation all come from the upstream
// configuration type T.
func RegisterProcessor[T any](factory otelprocessor.Factory, opts ProcessorOptions[T]) {
	name := opts.Name
	if name == "" {
		name = "otelcol.processor." + factory.Type().String()
	}

	if _, ok := factory.CreateDefaultConfig().(*T); !ok {
		panic(fmt.Sprintf("bridge: factory %q creates %T, not *%s", factory.Type(), factory.CreateDefaultConfig(), reflect.TypeFor[T]()))
	}
	for name, alloyName := range opts.AlloyNames {
		syntax.RegisterAlloyName[T](name, alloyName)
	}

	component.Register(component.Registration{
		Name:      name,
		Stability: opts.Stability,
		Args:      ProcessorArguments[T]{},
		Exports:   otelcol.ConsumerExports{},

		Build: func(o component.Options, args component.Arguments) (component.Component, error) {
			return processor.New(o, factory, args.(ProcessorArguments[T]))
		},
	})

	p := Processor{
		Name:    name,
		Factory: factory,
		NewArguments: func(cfg otelcomponent.Config, output *otelcol.ConsumerArguments) processor.Arguments {
			var args ProcessorArguments[T]
			args.SetToDefault()
			args.Config = *cfg.(*T)
			args.Output = output
			return &args
		},
	}
	if opts.Defaults != nil {
		p.defaults = func(cfg any) { opts.Defaults(cfg.(*T)) }
	}
	if _, loaded := processors.LoadOrStore(reflect.TypeFor[T](), p); loaded {
		panic(fmt.Sprintf("bridge: configuration type %s registered more than once", reflect.TypeFor[T]()))
	}
}

// Processors returns every bridged processor, sorted by name.
func Processors() []Processor {
	var out []Processor
	processors.Range(func(_, v any) bool {
		out = append(out, v.(Processor))
		return true
	})
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
