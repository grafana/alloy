package otelcolconvert

import (
	"fmt"
	"strings"

	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/syntax/token/builder"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/pipeline"
)

// ComponentConverter represents a converter which converts an OpenTelemetry
// Collector component into an Alloy component.
type ComponentConverter interface {
	// Factory should return the factory for the OpenTelemetry Collector
	// component.
	Factory() component.Factory

	// InputComponentName should return the name of the Alloy component where
	// other Alloy components forward OpenTelemetry data to.
	//
	// For example, a converter which emits a chain of components
	// (otelcol.receiver.prometheus -> prometheus.remote_write) should return
	// "otelcol.receiver.prometheus", which is the first component that receives
	// OpenTelemetry data in the chain.
	//
	// Converters which emit components that do not receive data from other
	// components must return an empty string.
	InputComponentName() string

	// ConvertAndAppend should convert the provided OpenTelemetry Collector
	// component configuration into Alloy configuration and append the result to
	// [state.Body]. Implementations are expected to append configuration where
	// all required arguments are set and all optional arguments are set to the
	// values from the input configuration or the Alloy default.
	//
	// ConvertAndAppend may be called more than once with the same component used
	// in different pipelines. Use [state.AlloyComponentLabel] to get a guaranteed
	// unique Alloy component label for the current state.
	ConvertAndAppend(state *State, id componentstatus.InstanceID, cfg component.Config) diag.Diagnostics
}

// List of component converters. This slice is appended to by init functions in
// other files.
var converters []ComponentConverter

// State represents the State of the conversion. The State tracks:
//
//   - The OpenTelemetry Collector config being converted.
//   - The current OpenTelemetry Collector pipelines being converted.
//   - The current OpenTelemetry Collector component being converted.
type State struct {
	plan  *pipelinePlan  // Input config and pipeline groups.
	file  *builder.File  // Output file.
	group *pipelineGroup // Current pipeline group being converted.

	// Only processors that would introduce a cycle have per-signal labels.
	splitProcessors map[groupedInstanceID]map[pipeline.Signal]string
	processorSignal pipeline.Signal

	// extensionLookup maps OTel extensions to Alloy component IDs.
	extensionLookup map[component.ID]componentID

	componentID     componentstatus.InstanceID // ID of the current component being converted.
	componentConfig component.Config           // Config of the current component being converted.
}

type converterKey struct {
	Kind component.Kind
	Type component.Type
}

type groupedInstanceID struct {
	componentstatus.InstanceID        // ID of the Otel component.
	groupName                  string // Name of the Otel pipeline where the component is referenced.
}

func (state *State) appendComponent(conv ComponentConverter) diag.Diagnostics {
	labels := state.splitProcessors[groupedInstanceID{state.componentID, state.group.Name}]
	if labels == nil {
		return conv.ConvertAndAppend(state, state.componentID, state.componentConfig)
	}

	var diags diag.Diagnostics
	for _, signal := range pipelineSignals {
		if _, ok := labels[signal]; ok {
			instance := *state
			instance.processorSignal = signal
			diags.AddAll(conv.ConvertAndAppend(&instance, state.componentID, state.componentConfig))
		}
	}
	return diags
}

// Body returns the body of the file being generated. Implementations of
// [componentConverter] should use this to append components.
func (state *State) Body() *builder.Body { return state.file.Body() }

// AlloyComponentLabel returns the unique Alloy label for the OpenTelemetry
// Component component being converted. It is safe to use this label to create
// multiple Alloy components in a chain.
func (state *State) AlloyComponentLabel() string {
	return state.alloyLabelForComponent(groupedInstanceID{
		InstanceID: state.componentID,
		groupName:  state.group.Name,
	}, state.processorSignal)
}

// alloyLabelForComponent returns the unique Alloy label for the given
// OpenTelemetry Collector component.
func (state *State) alloyLabelForComponent(c groupedInstanceID, signal pipeline.Signal) string {
	if label, ok := state.splitProcessors[c][signal]; ok {
		return label
	}
	if c.Kind() == component.KindConnector || c.Kind() == component.KindExporter {
		if label, ok := state.plan.connectorLabels[c.ComponentID()]; ok {
			return label
		}
	}
	return c.label(state.plan.labelPrefix)
}

func (c groupedInstanceID) label(prefix string) string {
	const defaultLabel = "default"

	var (
		groupName     = c.groupName
		componentName = c.ComponentID().Name()
	)

	// We want to make the component label as idiomatic as possible. If both the
	// group and component name are empty, we'll name it "default," aligning
	// with standard Alloy naming conventions.
	//
	// Otherwise, we'll replace empty group and component names with "default"
	// and concatenate them with an underscore.
	unsanitizedLabel := prefix
	if unsanitizedLabel != "" {
		unsanitizedLabel += "_"
	}
	switch {
	case groupName == "" && componentName == "":
		unsanitizedLabel += defaultLabel

	default:
		if groupName == "" {
			groupName = defaultLabel
		}
		if componentName == "" {
			componentName = defaultLabel
		}
		unsanitizedLabel += fmt.Sprintf("%s_%s", groupName, componentName)
	}

	return common.SanitizeIdentifierPanics(unsanitizedLabel)
}

func (plan *pipelinePlan) connectorInstance(id component.ID) groupedInstanceID {
	return groupedInstanceID{*componentstatus.NewInstanceID(id, component.KindConnector), plan.receiverGroups[id]}
}

// A label is local to its Alloy component type. Reserve all natural labels
// before adding suffixes so an explicit name such as foo_2 stays unchanged.
func (plan *pipelinePlan) assignConnectorLabels(active []component.ID) map[component.ID]string {
	labels := make(map[component.ID]string, len(active))
	used := make(map[string]labelSet)
	var collisions []component.ID
	for _, id := range active {
		name := plan.converterLookup[converterKey{component.KindConnector, id.Type()}].InputComponentName()
		if used[name] == nil {
			used[name] = make(labelSet)
		}
		label := plan.connectorInstance(id).label(plan.labelPrefix)
		if used[name][label] {
			collisions = append(collisions, id)
		}
		used[name][label] = true
		labels[id] = label
	}
	for _, id := range collisions {
		name := plan.converterLookup[converterKey{component.KindConnector, id.Type()}].InputComponentName()
		labels[id] = used[name].unique(labels[id])
	}
	return labels
}

type labelSet map[string]bool

func (used labelSet) unique(base string) string {
	label := base
	for i := 1; used[label]; i++ {
		label = common.LabelWithIndex(i, base)
	}
	used[label] = true
	return label
}

// Next returns the set of Alloy component IDs for a given data type that the
// current component being converted should forward data to.
func (state *State) Next(c componentstatus.InstanceID, signal pipeline.Signal) []componentID {
	// A split processor must only forward its own signal.
	if state.processorSignal != (pipeline.Signal{}) && state.processorSignal != signal {
		return nil
	}
	instances := state.nextInstances(c, signal)

	var ids []componentID

	for _, instance := range instances {
		key := converterKey{
			Kind: instance.Kind(),
			Type: instance.ComponentID().Type(),
		}

		// Look up the converter associated with the instance and retrieve the name
		// of the Alloy component expected to receive data.
		converter, found := state.plan.converterLookup[key]
		if !found {
			panic(fmt.Sprintf("otelcolconvert: no component name found for converter key %v", key))
		}
		componentName := converter.InputComponentName()
		if componentName == "" {
			panic(fmt.Sprintf("otelcolconvert: converter %T returned empty component name", converter))
		}

		componentLabel := state.alloyLabelForComponent(instance, signal)

		ids = append(ids, componentID{
			Name:  strings.Split(componentName, "."),
			Label: componentLabel,
		})
	}

	if len(ids) == 0 {
		return nil
	}
	return ids
}

func (state *State) nextInstances(c componentstatus.InstanceID, signal pipeline.Signal) []groupedInstanceID {
	ids := []groupedInstanceID{}

	// Shared receivers and connectors feed every pipeline that lists them.
	groups := state.plan.groups
	if c.Kind() != component.KindReceiver && c.Kind() != component.KindConnector {
		groups = []pipelineGroup{*state.group}
	}

	for _, g := range groups {
		for _, id := range nextInPipeline(g.pipeline(signal), c) {
			ids = append(ids, groupedInstanceID{
				InstanceID: id,
				groupName:  g.Name,
			})
		}
	}

	return ids
}

func (state *State) LookupExtension(id component.ID) componentID {
	cid, ok := state.TryLookupExtension(id)
	if !ok {
		panic(fmt.Sprintf("no component name found for extension %q", id.Name()))
	}
	return cid
}

// TryLookupExtension is like LookupExtension, but reports whether the
// extension exists instead of panicking.
func (state *State) TryLookupExtension(id component.ID) (componentID, bool) {
	cid, ok := state.extensionLookup[id]
	return cid, ok
}

type componentID struct {
	Name  []string
	Label string
}

func (id componentID) String() string {
	return strings.Join([]string{
		strings.Join(id.Name, "."),
		id.Label,
	}, ".")
}
