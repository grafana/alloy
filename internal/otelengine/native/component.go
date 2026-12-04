package native

import (
	"fmt"
	"reflect"
	"strings"

	otelcomponent "go.opentelemetry.io/collector/component"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
)

type kind int

const (
	kindReceiver kind = iota + 1
	kindExporter
)

var (
	lokiReceiversType = reflect.TypeFor[[]loki.LogsReceiver]()
	lokiReceiverType  = reflect.TypeFor[loki.LogsReceiver]()
)

// nativeComponent describes how an Alloy component maps to an OTel component.
type nativeComponent struct {
	reg      component.Registration
	otelType otelcomponent.Type
	kind     kind

	argsType   reflect.Type
	configType reflect.Type // The struct decoded from YAML.
	configPath []int        // Index of the config in the arguments, or nil if it's the whole arguments.
	forwardTo  []int        // Index of forward_to in the arguments, for receivers.
	receiver   []int        // Index of the exported receiver in the exports, for exporters.
}

// newNativeComponent works out how reg maps to an OTel component.
//
// Its arguments are either a struct with only `mapstructure` tags, which is
// then the whole config, or a struct which squashes such a config and adds
// wiring fields with `alloy` tags:
//
//	type Arguments struct {
//		Config    `alloy:",squash"`
//		ForwardTo []loki.LogsReceiver `alloy:"forward_to,attr"`
//	}
func newNativeComponent(reg component.Registration) (*nativeComponent, error) {
	otelType, err := otelcomponent.NewType(strings.ReplaceAll(reg.Name, ".", "_"))
	if err != nil {
		return nil, fmt.Errorf("native: %s: %w", reg.Name, err)
	}
	nc := &nativeComponent{reg: reg, otelType: otelType, argsType: reflect.TypeOf(reg.Args)}
	if nc.argsType.Kind() != reflect.Struct {
		return nil, fmt.Errorf("native: %s: arguments must be a struct", reg.Name)
	}

	hasWiring := false
	for _, f := range reflect.VisibleFields(nc.argsType) {
		if len(f.Index) > 1 {
			continue // Promoted from the config.
		}
		tag, hasTag := f.Tag.Lookup("alloy")
		if !hasTag {
			continue
		}
		name := strings.Split(tag, ",")[0]
		switch {
		case f.Anonymous && tag == ",squash":
			nc.configType, nc.configPath = f.Type, f.Index
		case name == "forward_to" && f.Type == lokiReceiversType:
			nc.forwardTo, hasWiring = f.Index, true
		default:
			return nil, fmt.Errorf("native: %s: argument %q isn't supported in the OTel Engine", reg.Name, name)
		}
	}
	if nc.configType == nil {
		if hasWiring {
			return nil, fmt.Errorf("native: %s: arguments with wiring must squash a config struct", reg.Name)
		}
		nc.configType = nc.argsType
	}

	if reg.Exports != nil {
		for _, f := range reflect.VisibleFields(reflect.TypeOf(reg.Exports)) {
			if f.Type == lokiReceiverType {
				nc.receiver = f.Index
			}
		}
	}

	switch {
	case nc.forwardTo != nil && nc.receiver != nil:
		return nil, fmt.Errorf("native: %s: processors aren't supported yet", reg.Name)
	case nc.forwardTo != nil:
		nc.kind = kindReceiver
	case nc.receiver != nil:
		nc.kind = kindExporter
	default:
		return nil, fmt.Errorf("native: %s: has neither forward_to nor an exported receiver", reg.Name)
	}
	return nc, nil
}

// arguments returns the component's arguments for cfg, with forwardTo as its
// forward_to argument.
func (nc *nativeComponent) arguments(cfg *Config, forwardTo []loki.LogsReceiver) component.Arguments {
	args := reflect.New(nc.argsType).Elem()
	if nc.configPath == nil {
		args.Set(cfg.value.Elem())
	} else {
		args.FieldByIndex(nc.configPath).Set(cfg.value.Elem())
	}
	if nc.forwardTo != nil {
		args.FieldByIndex(nc.forwardTo).Set(reflect.ValueOf(forwardTo))
	}
	return args.Interface()
}

// exportedReceiver returns the receiver in exports.
func (nc *nativeComponent) exportedReceiver(exports component.Exports) loki.LogsReceiver {
	recv, _ := reflect.ValueOf(exports).FieldByIndex(nc.receiver).Interface().(loki.LogsReceiver)
	return recv
}
