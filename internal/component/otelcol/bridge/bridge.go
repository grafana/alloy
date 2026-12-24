// Package bridge holds the input type and runtime helpers for the code
// internal/cmd/otelbridgegen generates. Generated code builds a
// mapstructure-keyed map from Alloy arguments. Decode then loads it onto the
// upstream defaults the way the collector loads its own config, so upstream
// Unmarshal hooks run.
package bridge

import (
	"fmt"

	"github.com/grafana/alloy/internal/featuregate"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/confmap"
)

// Receiver is the generator input for a receiver generated 1:1 from its
// upstream config C. Put one literal in the component package (as
// `var _ = bridge.Receiver[C]{...}`). The generator reads it from the source
// and never runs it.
//
// Arguments, registration and every method are generated. Each upstream field
// becomes an optional attribute of the same name, and upstream validation runs
// at decode.
type Receiver[C any] struct {
	// Name is the Alloy component name, such as "otelcol.receiver.netflow".
	Name string
	// Stability is a featuregate constant.
	Stability featuregate.Stability
	// Factory is the upstream NewFactory function, not called.
	Factory any
	// Signals is what the output block accepts.
	Signals Signals
	// Unexposed lists upstream fields Alloy doesn't expose, with a reason.
	Unexposed map[string]string
}

// Signals is a set of telemetry signals.
type Signals int

const (
	Logs Signals = 1 << iota
	Metrics
	Traces
)

// Decode loads m onto factory's default config.
func Decode[C any](factory interface{ CreateDefaultConfig() component.Config }, m map[string]any) (*C, error) {
	cfg := factory.CreateDefaultConfig()
	if err := confmap.NewFromStringMap(m).Unmarshal(cfg); err != nil {
		return nil, err
	}
	out, ok := cfg.(*C)
	if !ok {
		return nil, fmt.Errorf("factory default config is %T, want %T", cfg, new(C))
	}
	return out, nil
}
