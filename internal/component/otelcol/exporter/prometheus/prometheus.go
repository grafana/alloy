// Package prometheus provides an otelcol.exporter.prometheus component.
package prometheus

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/prometheus/prometheus/storage"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/exporter/prometheus/internal/convert"
	"github.com/grafana/alloy/internal/component/otelcol/internal/lazyconsumer"
	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/service/labelstore"
)

func init() {
	component.Register(component.Registration{
		Name:      "otelcol.exporter.prometheus",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   otelcol.ConsumerExports{},

		Build: func(o component.Options, a component.Arguments) (component.Component, error) {
			return New(o, a.(Arguments))
		},
	})
}

// Arguments configures the otelcol.exporter.prometheus component.
type Arguments struct {
	IncludeTargetInfo                 bool                   `alloy:"include_target_info,attr,optional"`
	IncludeScopeInfo                  bool                   `alloy:"include_scope_info,attr,optional"`
	IncludeScopeLabels                bool                   `alloy:"include_scope_labels,attr,optional"`
	GCFrequency                       time.Duration          `alloy:"gc_frequency,attr,optional"`
	ForwardTo                         []storage.AppendableV2 `alloy:"forward_to,attr"`
	AddMetricSuffixes                 bool                   `alloy:"add_metric_suffixes,attr,optional"`
	ResourceToTelemetryConversion     bool                   `alloy:"resource_to_telemetry_conversion,attr,optional"`
	HonorMetadata                     bool                   `alloy:"honor_metadata,attr,optional"`
	ConvertClassicHistogramsToNHCB    bool                   `alloy:"convert_classic_histograms_to_nhcb,attr,optional"`
	KeepIdentifyingResourceAttributes bool                   `alloy:"keep_identifying_resource_attributes,attr,optional"`
	StartTimestampZeroIngestion       bool                   `alloy:"start_timestamp_zero_ingestion,attr,optional"`
}

// DefaultArguments holds defaults values.
var DefaultArguments = Arguments{
	IncludeTargetInfo:                 true,
	IncludeScopeInfo:                  false,
	IncludeScopeLabels:                true,
	GCFrequency:                       5 * time.Minute,
	AddMetricSuffixes:                 true,
	ResourceToTelemetryConversion:     false,
	HonorMetadata:                     false,
	KeepIdentifyingResourceAttributes: false,
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = DefaultArguments
}

// Validate implements syntax.Validator.
func (args *Arguments) Validate() error {
	if args.GCFrequency == 0 {
		return fmt.Errorf("gc_frequency must be greater than 0")
	}

	return nil
}

// Component is the otelcol.exporter.prometheus component.
type Component struct {
	opts component.Options

	fanout    *prometheus.Fanout
	converter *convert.Converter

	mut sync.RWMutex
	cfg Arguments
}

var _ component.Component = (*Component)(nil)

// New creates a new otelcol.exporter.prometheus component.
func New(o component.Options, c Arguments) (*Component, error) {
	if err := validateStabilityLevel(o, c); err != nil {
		return nil, err
	}

	service, err := o.GetServiceData(labelstore.ServiceName)
	if err != nil {
		return nil, err
	}
	ls := service.(labelstore.LabelStore)
	fanout := prometheus.NewFanout(nil, o.ID, o.Registerer, ls)

	converter := convert.New(o.Logger, fanout, convertArgumentsToConvertOptions(c))

	res := &Component{
		opts: o,

		fanout:    fanout,
		converter: converter,
	}
	if err := res.Update(c); err != nil {
		return nil, err
	}

	// Construct a consumer based on our converter and export it. This will
	// remain the same throughout the component's lifetime, so we do this during
	// component construction.
	export := lazyconsumer.New(context.Background(), o.ID, o.Logger)
	export.SetConsumers(nil, converter, nil)
	o.OnStateChange(otelcol.ConsumerExports{Input: export})

	return res, nil
}

// Run implements Component.
func (c *Component) Run(ctx context.Context) error {
	defer c.fanout.Clear()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(c.nextGC()):
			// TODO(rfratto): we may want to consider making this an option in the
			// future, but hard-coding to 5 minutes is a reasonable default to start
			// with.
			c.converter.GC(5 * time.Minute)
		}
	}
}

func (c *Component) nextGC() time.Duration {
	c.mut.RLock()
	defer c.mut.RUnlock()
	return c.cfg.GCFrequency
}

// Update implements Component.
func (c *Component) Update(newConfig component.Arguments) error {
	c.mut.Lock()
	defer c.mut.Unlock()

	cfg := newConfig.(Arguments)
	if err := validateStabilityLevel(c.opts, cfg); err != nil {
		return err
	}
	c.cfg = cfg

	c.fanout.UpdateChildren(cfg.ForwardTo)
	c.converter.UpdateOptions(convertArgumentsToConvertOptions(cfg))

	// If our forward_to argument changed, we need to flush the metadata cache to
	// ensure the new children have all the metadata they need.
	//
	// For now, we always flush whenever we update, but we could do something
	// more intelligent here in the future.
	c.converter.FlushMetadata()
	return nil
}

func validateStabilityLevel(o component.Options, args Arguments) error {
	if args.ConvertClassicHistogramsToNHCB && !o.MinStability.Permits(featuregate.StabilityExperimental) {
		return fmt.Errorf("convert_classic_histograms_to_nhcb is experimental and requires setting the stability.level flag to experimental")
	}
	if args.StartTimestampZeroIngestion && !o.MinStability.Permits(featuregate.StabilityExperimental) {
		return fmt.Errorf("start_timestamp_zero_ingestion is experimental and requires setting the stability.level flag to experimental")
	}
	return nil
}

func convertArgumentsToConvertOptions(args Arguments) convert.Options {
	return convert.Options{
		IncludeTargetInfo:                 args.IncludeTargetInfo,
		IncludeScopeInfo:                  args.IncludeScopeInfo,
		IncludeScopeLabels:                args.IncludeScopeLabels,
		AddMetricSuffixes:                 args.AddMetricSuffixes,
		ResourceToTelemetryConversion:     args.ResourceToTelemetryConversion,
		HonorMetadata:                     args.HonorMetadata,
		ConvertClassicHistogramsToNHCB:    args.ConvertClassicHistogramsToNHCB,
		KeepIdentifyingResourceAttributes: args.KeepIdentifyingResourceAttributes,
		EnableStartTimestampZeroIngestion: args.StartTimestampZeroIngestion,
	}
}
