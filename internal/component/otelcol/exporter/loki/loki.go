// Package loki provides an otelcol.exporter.loki component.
package loki

import (
	"context"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/exporter/loki/internal/convert"
	"github.com/grafana/alloy/internal/component/otelcol/internal/lazyconsumer"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name:      "otelcol.exporter.loki",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   otelcol.ConsumerExports{},

		Build: func(o component.Options, a component.Arguments) (component.Component, error) {
			return New(o, a.(Arguments))
		},
	})
}

// Arguments configures the otelcol.exporter.loki component.
type Arguments struct {
	ForwardTo []loki.LogsReceiver `alloy:"forward_to,attr"`

	// DefaultLabelsEnabled says which default labels to add.
	DefaultLabelsEnabled DefaultLabelsEnabled `alloy:"default_labels_enabled,block,optional"`

	// StructuredMetadata sends attributes that aren't labels as structured
	// metadata, and the log body as the line, instead of encoding the
	// attributes into the line.
	StructuredMetadata bool `alloy:"structured_metadata,attr,optional"`
}

// RequiredFields implements syntax.RequiredFielder.
func (Arguments) RequiredFields() []string { return []string{"forward_to"} }

// DefaultLabelsEnabled turns each default label on or off. The names match the
// default_labels_enabled setting of the deprecated upstream Loki exporter.
type DefaultLabelsEnabled struct {
	Exporter bool `alloy:"exporter,attr,optional"`
	Job      bool `alloy:"job,attr,optional"`
	Instance bool `alloy:"instance,attr,optional"`
	Level    bool `alloy:"level,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = Arguments{
		DefaultLabelsEnabled: DefaultLabelsEnabled{Exporter: true, Job: true, Instance: true, Level: true},
	}
}

func (args Arguments) entryOptions() lokiotlp.EntryOptions {
	return lokiotlp.EntryOptions{
		DefaultLabelsEnabled: map[string]bool{
			lokiotlp.DefaultLabelExporter: args.DefaultLabelsEnabled.Exporter,
			lokiotlp.DefaultLabelJob:      args.DefaultLabelsEnabled.Job,
			lokiotlp.DefaultLabelInstance: args.DefaultLabelsEnabled.Instance,
			lokiotlp.DefaultLabelLevel:    args.DefaultLabelsEnabled.Level,
		},
		StructuredMetadata: args.StructuredMetadata,
	}
}

// Component is the otelcol.exporter.loki component.
type Component struct {
	opts component.Options

	converter *convert.Converter
}

var _ component.Component = (*Component)(nil)

// New creates a new otelcol.exporter.loki component.
func New(o component.Options, c Arguments) (*Component, error) {
	converter := convert.New(o.Logger, o.Registerer, c.ForwardTo)

	res := &Component{
		opts: o,

		converter: converter,
	}
	if err := res.Update(c); err != nil {
		return nil, err
	}

	// Construct a consumer based on our converter and export it. This will
	// remain the same throughout the component's lifetime, so we do this
	// during component construction.
	export := lazyconsumer.New(context.Background(), o.ID)
	export.SetConsumers(nil, nil, converter)
	o.OnStateChange(otelcol.ConsumerExports{Input: export})

	return res, nil
}

// Run implements Component.
func (c *Component) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Update implements Component.
func (c *Component) Update(newConfig component.Arguments) error {
	cfg := newConfig.(Arguments)
	c.converter.UpdateOptions(cfg.entryOptions())
	c.converter.UpdateFanout(cfg.ForwardTo)
	return nil
}
