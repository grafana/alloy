package otelcolconvert

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"strings"

	_ "github.com/grafana/alloy/internal/component/all" // Register all components
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/internal/converter/internal/otelcolconvert/envprovider"
	"github.com/grafana/alloy/syntax/token/builder"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/provider/yamlprovider"
	"go.opentelemetry.io/collector/connector"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/extension"
	"go.opentelemetry.io/collector/otelcol"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/processor"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/service/telemetry/otelconftelemetry"
)

// This package is split into a set of [componentConverter] implementations
// which convert a single OpenTelemetry Collector component into one or more
// Alloy components.
//
// To support converting a new OpenTelmetry Component, follow these steps and
// replace COMPONENT with the name of the component being converted:
//
//   1. Create a file named "converter_COMPONENT.go".
//
//   2. Create a struct named "converterCOMPONENT" which implements the
// 		  [componentConverter] interface.
//
//   3. Add the following init function to the top of the file:
//
//      func init() {
//   	    addConverter(converterCOMPONENT{})
//      }

// envvarRegexp matches envvar-like strings in the form of ${env:ENV_NAME} or ${env:ENV_NAME:-DEFAULT_VALUE}.
//
// See: https://opentelemetry.io/docs/specs/otel/configuration/data-model/#environment-variable-substitution
var envvarRegexp *regexp.Regexp = regexp.MustCompile(
	`"\$\{(?:env:)?(?<ENV_NAME>[a-zA-Z_][a-zA-Z0-9_]*)(:-(?<DEFAULT_VALUE>[^\n]*))?\}"`,
)

// Convert implements an Opentelemetry Collector config converter.
//
// For compatibility with other converters, the extraArgs paramater is defined
// but unused, and a critical error diagnostic is returned if extraArgs is
// non-empty.
func Convert(in []byte, extraArgs []string) ([]byte, diag.Diagnostics) {
	var diags diag.Diagnostics

	if len(extraArgs) > 0 {
		diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("extra arguments are not supported for the otelcol converter: %s", extraArgs))
		return nil, diags
	}

	cfg, err := readOpentelemetryConfig(in)
	if err != nil {
		diags.Add(diag.SeverityLevelCritical, err.Error())
		return nil, diags
	}
	// Report unpaired connectors even if there are no ordinary exporters.
	plan, diags := planPipelines(cfg, "", nil)
	if diags.HasSeverityLevel(diag.SeverityLevelCritical) {
		return nil, diags
	}
	if err := cfg.Validate(); err != nil {
		diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("failed to validate config: %s", err))
		return nil, diags
	}

	f := builder.NewFile()

	diags.AddAll(plan.appendConfig(f, true))
	diags.AddAll(common.ValidateNodes(f))

	var buf bytes.Buffer
	if _, err := f.WriteTo(&buf); err != nil {
		diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("failed to render Alloy config: %s", err.Error()))
		return nil, diags
	}

	if len(buf.Bytes()) == 0 {
		return nil, diags
	}

	converted := convertEnvvars(buf.String())

	prettyByte, newDiags := common.PrettyPrint([]byte(converted))
	diags.AddAll(newDiags)
	return prettyByte, diags
}

// convertEnvvars converts envvar-like strings into alloy sys.env() calls.
func convertEnvvars(str string) string {
	// TODO: we can identify certain types of odd configs WRT envvars. Warnings should be emitted to
	// the console to convey them.
	return envvarRegexp.ReplaceAllString(
		str,
		`coalesce(sys.env("$ENV_NAME"), "$DEFAULT_VALUE")`,
	)
}

// readOpentelemetryConfig reads an OpenTelemetry config from a byte slice and returns an in-memory
// representation of it.
//
// To extend the functionality of this parser, additional factories can be defined in the
// ProviderFactories slice. These each handle one particular value "scheme" (e.g. "env", "yaml",
// "file", etc).
func readOpentelemetryConfig(in []byte) (*otelcol.Config, error) {
	factories, err := getFactories()
	if err != nil {
		return nil, fmt.Errorf("failed to build otelcol factories: %w", err)
	}

	configProvider, err := otelcol.NewConfigProvider(otelcol.ConfigProviderSettings{
		ResolverSettings: confmap.ResolverSettings{
			URIs: []string{"yaml:" + string(in)},
			ProviderFactories: []confmap.ProviderFactory{
				yamlprovider.NewFactory(),
				envprovider.NewFactory(),
			},
			// Treat all scheme-less values as having a scheme of envprovider.SchemeName
			DefaultScheme: envprovider.SchemeName,
		},
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create otelcol config provider: %w", err)
	}

	cfg, err := configProvider.Get(context.Background(), factories)
	if err != nil {
		// TODO(rfratto): users may pass unknown components in YAML here. Can we
		// improve the errors? Can we ignore the errors?
		return nil, fmt.Errorf("failed to get otelcol config: %w", err)
	}

	return cfg, nil
}

func getFactories() (otelcol.Factories, error) {
	var (
		receiverFactories  []receiver.Factory
		processorFactories []processor.Factory
		exporterFactories  []exporter.Factory
		extensionFactories []extension.Factory
		connectorFactories []connector.Factory
	)

	for _, converter := range converters {
		fact := converter.Factory()

		switch fact := fact.(type) {
		case receiver.Factory:
			receiverFactories = append(receiverFactories, fact)
		case processor.Factory:
			processorFactories = append(processorFactories, fact)
		case exporter.Factory:
			exporterFactories = append(exporterFactories, fact)
		case extension.Factory:
			extensionFactories = append(extensionFactories, fact)
		case connector.Factory:
			connectorFactories = append(connectorFactories, fact)

		default:
			panic(fmt.Sprintf("unknown component factory type %T", fact))
		}
	}

	receivers, err := otelcol.MakeFactoryMap(receiverFactories...)
	if err != nil {
		return otelcol.Factories{}, err
	}

	processors, err := otelcol.MakeFactoryMap(processorFactories...)
	if err != nil {
		return otelcol.Factories{}, err
	}

	exporters, err := otelcol.MakeFactoryMap(exporterFactories...)
	if err != nil {
		return otelcol.Factories{}, err
	}

	extensions, err := otelcol.MakeFactoryMap(extensionFactories...)
	if err != nil {
		return otelcol.Factories{}, err
	}

	connectors, err := otelcol.MakeFactoryMap(connectorFactories...)
	if err != nil {
		return otelcol.Factories{}, err
	}

	return otelcol.Factories{
		Receivers:  receivers,
		Processors: processors,
		Exporters:  exporters,
		Extensions: extensions,
		Connectors: connectors,
		Telemetry:  otelconftelemetry.NewFactory(),
	}, nil
}

// AppendConfig converts the provided OpenTelemetry config into an equivalent
// Alloy config and appends the result to the provided file.
func AppendConfig(file *builder.File, cfg *otelcol.Config, labelPrefix string, extraConverters []ComponentConverter, convertServiceAttrs bool) diag.Diagnostics {
	plan, diags := planPipelines(cfg, labelPrefix, extraConverters)
	if diags.HasSeverityLevel(diag.SeverityLevelCritical) {
		return diags
	}
	return plan.appendConfig(file, convertServiceAttrs)
}

type pipelinePlan struct {
	cfg             *otelcol.Config
	groups          []pipelineGroup
	receiverGroups  map[component.ID]string
	converterLookup map[converterKey]ComponentConverter
	labelPrefix     string
	connectorLabels map[component.ID]string
}

func planPipelines(cfg *otelcol.Config, labelPrefix string, extraConverters []ComponentConverter) (*pipelinePlan, diag.Diagnostics) {
	var diags diag.Diagnostics

	groups, err := createPipelineGroups(cfg.Service.Pipelines)
	if err != nil {
		diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("failed to interpret config: %s", err))
		return nil, diags
	}

	plan := &pipelinePlan{
		cfg:             cfg,
		groups:          groups,
		receiverGroups:  make(map[component.ID]string),
		converterLookup: buildConverterTable(extraConverters),
		labelPrefix:     labelPrefix,
	}

	// Groups are sorted by name. A shared receiver or connector belongs to
	// the first group that receives from it, including the unnamed group.
	uses := make(map[component.ID]*connectorPipelines)
	var active []component.ID
	usage := func(id component.ID) *connectorPipelines {
		if _, ok := cfg.Connectors[id]; !ok {
			return nil
		}
		if uses[id] == nil {
			active = append(active, id)
			uses[id] = &connectorPipelines{
				senders:   make(map[pipeline.Signal][]pipeline.ID),
				receivers: make(map[pipeline.Signal][]pipeline.ID),
			}
		}
		return uses[id]
	}
	for _, group := range groups {
		for _, signal := range pipelineSignals {
			pid := pipeline.NewIDWithName(signal, group.Name)
			p := group.pipeline(signal)
			for _, id := range p.Receivers {
				if _, seen := plan.receiverGroups[id]; !seen {
					plan.receiverGroups[id] = group.Name
				}
				if c := usage(id); c != nil {
					c.receivers[signal] = append(c.receivers[signal], pid)
				}
			}
			for _, id := range p.Exporters {
				if c := usage(id); c != nil {
					c.senders[signal] = append(c.senders[signal], pid)
				}
			}
		}
	}

	for _, id := range active {
		conv, ok := plan.converterLookup[converterKey{component.KindConnector, id.Type()}]
		if !ok {
			diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("no converter for connector %q", id))
			continue
		}
		diags.AddAll(uses[id].validate(id, conv.Factory().(connector.Factory)))
	}
	if diags.HasSeverityLevel(diag.SeverityLevelCritical) {
		return nil, diags
	}
	plan.connectorLabels = plan.assignConnectorLabels(active)
	return plan, nil
}

type connectorPipelines struct {
	senders, receivers map[pipeline.Signal][]pipeline.ID
}

func (c *connectorPipelines) validate(id component.ID, f connector.Factory) diag.Diagnostics {
	// As in the Collector service graph, each signal needs a supported
	// counterpart. A connector need not support every combination.
	sends := make(map[pipeline.Signal]bool)
	receives := make(map[pipeline.Signal]bool)
	for _, pair := range []struct {
		from, to  pipeline.Signal
		stability component.StabilityLevel
	}{
		{pipeline.SignalTraces, pipeline.SignalTraces, f.TracesToTracesStability()},
		{pipeline.SignalTraces, pipeline.SignalMetrics, f.TracesToMetricsStability()},
		{pipeline.SignalTraces, pipeline.SignalLogs, f.TracesToLogsStability()},
		{pipeline.SignalMetrics, pipeline.SignalTraces, f.MetricsToTracesStability()},
		{pipeline.SignalMetrics, pipeline.SignalMetrics, f.MetricsToMetricsStability()},
		{pipeline.SignalMetrics, pipeline.SignalLogs, f.MetricsToLogsStability()},
		{pipeline.SignalLogs, pipeline.SignalTraces, f.LogsToTracesStability()},
		{pipeline.SignalLogs, pipeline.SignalMetrics, f.LogsToMetricsStability()},
		{pipeline.SignalLogs, pipeline.SignalLogs, f.LogsToLogsStability()},
	} {
		if pair.stability != component.StabilityLevelUndefined && len(c.senders[pair.from]) > 0 && len(c.receivers[pair.to]) > 0 {
			sends[pair.from] = true
			receives[pair.to] = true
		}
	}

	var diags diag.Diagnostics
	reason := "no compatible pipeline receives from it"
	if len(c.receivers) == 0 {
		reason = "no pipeline receives from it"
	}
	for _, signal := range pipelineSignals {
		if sends[signal] {
			continue
		}
		for _, sender := range c.senders[signal] {
			diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("pipeline %q exports to connector %q but %s", sender, id, reason))
		}
	}
	for _, signal := range pipelineSignals {
		if receives[signal] {
			continue
		}
		for _, receiver := range c.receivers[signal] {
			diags.Add(diag.SeverityLevelCritical, fmt.Sprintf("pipeline %q receives from connector %q but no compatible pipeline exports to it", receiver, id))
		}
	}
	return diags
}

func (plan *pipelinePlan) appendConfig(file *builder.File, convertServiceAttrs bool) diag.Diagnostics {
	var diags diag.Diagnostics
	cfg := plan.cfg
	splitProcessors := plan.splitCyclicProcessors()

	if convertServiceAttrs {
		diags.AddAll(convertTelemetry(file, cfg.Service.Telemetry.(*otelconftelemetry.Config)))
	}

	// We build the list of extensions 'activated' (defined in the service) as
	// Alloy components and keep a mapping of their OTel IDs to the blocks we've
	// built.
	// Since there's no concept of multiple extensions per group or telemetry
	// signal, we can build them before iterating over the groups.
	extensionTable := make(map[component.ID]componentID, len(cfg.Service.Extensions))

	for _, ext := range cfg.Service.Extensions {
		cidPtr := componentstatus.NewInstanceID(ext, component.KindExtension)
		cid := *cidPtr

		state := &State{
			plan: plan,
			file: file,
			// We pass an empty pipelineGroup to make calls to
			// AlloyComponentLabel valid for both the converter authors and the
			// extension table mapping.
			group: &pipelineGroup{},

			componentConfig: cfg.Extensions,
			componentID:     cid,
		}

		key := converterKey{Kind: component.KindExtension, Type: ext.Type()}
		conv, ok := plan.converterLookup[key]
		if !ok {
			panic(fmt.Sprintf("otelcolconvert: no converter found for key %v", key))
		}

		diags.AddAll(conv.ConvertAndAppend(state, cid, cfg.Extensions[ext]))

		extensionTable[ext] = componentID{
			Name:  strings.Split(conv.InputComponentName(), "."),
			Label: state.AlloyComponentLabel(),
		}
	}

	for _, group := range plan.groups {
		var receiverIDs, connectorIDs, exporterIDs []component.ID
		for _, id := range group.Receivers() {
			if plan.receiverGroups[id] != group.Name {
				continue
			}
			if _, ok := cfg.Connectors[id]; ok {
				connectorIDs = append(connectorIDs, id)
			} else {
				receiverIDs = append(receiverIDs, id)
			}
		}
		for _, id := range group.Exporters() {
			if _, ok := cfg.Connectors[id]; !ok {
				exporterIDs = append(exporterIDs, id)
			}
		}

		componentSets := []struct {
			kind         component.Kind
			ids          []component.ID
			configLookup map[component.ID]component.Config
		}{
			{component.KindReceiver, receiverIDs, cfg.Receivers},
			{component.KindProcessor, group.Processors(), cfg.Processors},
			{component.KindExporter, exporterIDs, cfg.Exporters},
			{component.KindConnector, connectorIDs, cfg.Connectors},
		}

		for _, componentSet := range componentSets {
			for _, id := range componentSet.ids {
				componentIDPtr := componentstatus.NewInstanceID(id, componentSet.kind)
				componentID := *componentIDPtr

				state := &State{
					plan:  plan,
					file:  file,
					group: &group,

					splitProcessors: splitProcessors,
					extensionLookup: extensionTable,

					componentConfig: componentSet.configLookup[id],
					componentID:     componentID,
				}

				key := converterKey{Kind: componentSet.kind, Type: id.Type()}
				conv, ok := plan.converterLookup[key]
				if !ok {
					panic(fmt.Sprintf("otelcolconvert: no converter found for key %v", key))
				}

				diags.AddAll(state.appendComponent(conv))
			}
		}
	}

	return diags
}

func buildConverterTable(extraConverters []ComponentConverter) map[converterKey]ComponentConverter {
	table := make(map[converterKey]ComponentConverter)

	// Ordering is critical here because conflicting converters are resolved with
	// the first one in the list winning.
	allConverters := append(extraConverters, converters...)

	for _, conv := range allConverters {
		fact := conv.Factory()
		var kinds []component.Kind
		switch fact.(type) {
		case receiver.Factory:
			kinds = append(kinds, component.KindReceiver)
		case processor.Factory:
			kinds = append(kinds, component.KindProcessor)
		case exporter.Factory:
			kinds = append(kinds, component.KindExporter)
		case connector.Factory:
			kinds = append(kinds, component.KindConnector)
			// We need this so the connector is available as a destination for state.Next
			kinds = append(kinds, component.KindExporter)
			// Technically, this isn't required to be here since the entry
			// won't be required to look up a destination for state.Next, but
			// adding to reinforce the idea of how connectors are used.
			kinds = append(kinds, component.KindReceiver)
		case extension.Factory:
			kinds = append(kinds, component.KindExtension)
		}

		type Alias interface {
			DeprecatedAlias() component.Type
		}

		for _, kind := range kinds {
			// If a converter for this kind and type already exists, skip it.
			if _, ok := table[converterKey{Kind: kind, Type: fact.Type()}]; ok {
				continue
			}
			table[converterKey{Kind: kind, Type: fact.Type()}] = conv

			// Also register deprecated aliases so legacy component types (for example,
			// exporter "otlp") can be converted using the same converter.
			if aliasHolder, ok := fact.(Alias); ok {
				alias := aliasHolder.DeprecatedAlias()
				if alias.String() != "" {
					if _, exists := table[converterKey{Kind: kind, Type: alias}]; !exists {
						table[converterKey{Kind: kind, Type: alias}] = conv
					}
				}
			}
		}
	}

	return table
}
