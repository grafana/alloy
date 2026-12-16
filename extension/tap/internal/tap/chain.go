package tap

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/filterprocessor"
	"github.com/open-telemetry/opentelemetry-collector-contrib/processor/probabilisticsamplerprocessor"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/processor/processortest"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
)

// Names of the processors a user can choose.
const (
	ProcessorFilter               = "filter"
	ProcessorProbabilisticSampler = "probabilistic_sampler"
)

// Processor is one processor the tap applies to its copy of the spans: a name,
// and the settings it has in a collector configuration.
type Processor struct {
	Name   string
	Config map[string]any
}

// allowed maps each processor name a user may use to its collector factory.
// Receivers and exporters can't be chosen: the tap is always the source, and
// the stream is always the destination. Only processors that keep no state
// between batches are listed.
var allowed = map[string]func() processor.Factory{
	ProcessorFilter:               filterprocessor.NewFactory,
	ProcessorProbabilisticSampler: probabilisticsamplerprocessor.NewFactory,
}

// chain is the processors of a recording, in order, ending in a consumer that
// receives what is left.
type chain struct {
	first consumer.Traces
	procs []processor.Traces
}

// buildChain creates the real collector processors, so their behavior is the
// one the same configuration has in a pipeline, and starts them. Their own
// metrics go to mp. It rejects unknown processors and invalid settings, before
// anything records.
func buildChain(ctx context.Context, procs []Processor, sink consumer.Traces, mp *sdkmetric.MeterProvider) (*chain, error) {
	type built struct {
		factory processor.Factory
		cfg     component.Config
		id      component.ID
	}
	var steps []built
	for i, p := range procs {
		newFactory, ok := allowed[p.Name]
		if !ok {
			return nil, fmt.Errorf("processor %q is not allowed, use one of: %v", p.Name, allowedNames())
		}
		factory := newFactory()
		cfg := factory.CreateDefaultConfig()
		if len(p.Config) > 0 {
			if err := confmap.NewFromStringMap(p.Config).Unmarshal(cfg); err != nil {
				return nil, fmt.Errorf("processor %q: %w", p.Name, err)
			}
		}
		if err := confmap.Validate(cfg); err != nil {
			return nil, fmt.Errorf("processor %q: %w", p.Name, err)
		}
		steps = append(steps, built{factory: factory, cfg: cfg, id: component.NewIDWithName(factory.Type(), fmt.Sprint(i))})
	}

	c := &chain{first: sink}
	next := sink
	for _, s := range slices.Backward(steps) {
		set := processortest.NewNopSettings(s.factory.Type())
		set.ID = s.id
		set.TelemetrySettings.MeterProvider = mp
		p, err := s.factory.CreateTraces(ctx, set, s.cfg, next)
		if err != nil {
			return nil, fmt.Errorf("processor %q: %w", s.id.Type(), err)
		}
		c.procs = append(c.procs, p)
		next = p
	}
	// procs was built last to first. Start them in pipeline order.
	slices.Reverse(c.procs)
	c.first = next
	for i, p := range c.procs {
		if err := p.Start(ctx, componenttest.NewNopHost()); err != nil {
			for _, started := range c.procs[:i] {
				_ = started.Shutdown(ctx)
			}
			return nil, fmt.Errorf("start processor: %w", err)
		}
	}
	return c, nil
}

func (c *chain) shutdown(ctx context.Context) {
	for _, p := range c.procs {
		_ = p.Shutdown(ctx)
	}
}

func allowedNames() []string {
	names := make([]string, 0, len(allowed))
	for n := range allowed {
		names = append(names, n)
	}
	slices.Sort(names)
	return names
}

// ProcessorsFromMap turns the processors of a session, by name, into the order
// the tap applies them in: sorted by name, which is filter, then
// probabilistic_sampler.
func ProcessorsFromMap(m map[string]map[string]any) []Processor {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	slices.Sort(names)
	procs := make([]Processor, 0, len(names))
	for _, name := range names {
		procs = append(procs, Processor{Name: name, Config: m[name]})
	}
	return procs
}

// processorsKey tells two lists of processors apart.
func processorsKey(procs []Processor) string {
	b, _ := json.Marshal(procs) // Map keys are sorted.
	return string(b)
}
