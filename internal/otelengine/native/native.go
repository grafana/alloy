// Package native runs Alloy components in the OTel Engine (`alloy otel`).
//
// Each component in [Allowlist] becomes an OpenTelemetry Collector receiver or
// exporter, with no code written for it:
//
//   - Its type is the component's name with dots replaced by underscores, such
//     as loki_source_file.
//   - Its YAML configuration is the component's own config struct, decoded
//     from its `mapstructure` tags with the same defaults and validation as
//     Alloy syntax.
//   - Its kind comes from its wiring. A component with a forward_to argument
//     is a receiver, and a component that exports a receiver is an exporter.
//     The adapter fills in forward_to, and reads the exported receiver, so
//     that collector pipelines do the wiring.
//   - The adapter builds and runs the real component. Data passes between
//     native components as Loki batches, as in the Default Engine, and is
//     translated losslessly only for OTel components (see [unwrap] and
//     [lokiotlp.RoundTripLogs]).
//
// Alloy services are replaced by stand-ins (see [serviceData]), so features
// that need clustering, the UI or other services aren't available.
package native

import (
	"fmt"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/receiver"

	"github.com/grafana/alloy/internal/component"
)

// Allowlist lists the Alloy components that run in the OTel Engine. A
// component's settings must use `mapstructure` tags, split from its wiring
// fields as described in the package documentation.
var Allowlist = []string{
	"loki.source.file",
	"loki.write",
}

// WithFactories returns a function which adds the components in [Allowlist]
// to the factories that next returns. The OTel Engine's main function uses it.
func WithFactories(next func() (otelcol.Factories, error)) func() (otelcol.Factories, error) {
	return func() (otelcol.Factories, error) {
		factories, err := next()
		if err != nil {
			return factories, err
		}
		return addFactories(factories, Allowlist)
	}
}

func addFactories(factories otelcol.Factories, names []string) (otelcol.Factories, error) {
	if factories.Receivers == nil {
		factories.Receivers = map[otelcomponent.Type]receiver.Factory{}
	}
	if factories.Exporters == nil {
		factories.Exporters = map[otelcomponent.Type]exporter.Factory{}
	}

	for _, name := range names {
		reg, ok := component.Get(name)
		if !ok {
			return factories, fmt.Errorf("native: component %q is not registered", name)
		}
		nc, err := newNativeComponent(reg)
		if err != nil {
			return factories, err
		}

		switch nc.kind {
		case kindReceiver:
			if _, exists := factories.Receivers[nc.otelType]; exists {
				return factories, fmt.Errorf("native: a receiver named %q already exists", nc.otelType)
			}
			factories.Receivers[nc.otelType] = nc.receiverFactory()
		case kindExporter:
			if _, exists := factories.Exporters[nc.otelType]; exists {
				return factories, fmt.Errorf("native: an exporter named %q already exists", nc.otelType)
			}
			factories.Exporters[nc.otelType] = nc.exporterFactory()
		}
	}
	return factories, nil
}
