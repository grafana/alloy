package otelcolconvert

import (
	"cmp"
	"fmt"
	"slices"

	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/internal/dag"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/pipeline"
)

func (id groupedInstanceID) NodeID() string {
	return fmt.Sprintf("%q/%s", id.groupName, StringifyInstanceID(id.InstanceID))
}

// Build the graph with processors shared within a group and connectors
// shared across groups. Ordinary receivers and exporters cannot form cycles.
func (plan *pipelinePlan) processorGraph() (*dag.Graph, map[groupedInstanceID][]pipeline.Signal) {
	var graph dag.Graph
	signals := make(map[groupedInstanceID][]pipeline.Signal)
	addEdges := func(from []dag.Node, to dag.Node) {
		graph.Add(to)
		for _, src := range from {
			graph.AddEdge(dag.Edge{From: src, To: to})
		}
	}

	for _, group := range plan.groups {
		for _, signal := range pipelineSignals {
			p := group.pipeline(signal)
			var prev []dag.Node
			for _, id := range p.Receivers {
				if _, ok := plan.cfg.Connectors[id]; ok {
					node := plan.connectorInstance(id)
					graph.Add(node)
					prev = append(prev, node)
				}
			}
			for _, id := range p.Processors {
				node := groupedInstanceID{*componentstatus.NewInstanceID(id, component.KindProcessor), group.Name}
				signals[node] = append(signals[node], signal)
				addEdges(prev, node)
				prev = []dag.Node{node}
			}
			for _, id := range p.Exporters {
				if _, ok := plan.cfg.Connectors[id]; ok {
					addEdges(prev, plan.connectorInstance(id))
				}
			}
		}
	}
	return &graph, signals
}

// The Collector creates a processor per pipeline. Sharing one Alloy block
// across signals can introduce a cycle, e.g. batch -> spanmetrics -> batch.
// Only shared processors in a cycle need separate blocks and references.
func (plan *pipelinePlan) splitCyclicProcessors() map[groupedInstanceID]map[pipeline.Signal]string {
	graph, signals := plan.processorGraph()
	var cyclic []groupedInstanceID
	for _, cycle := range dag.StronglyConnectedComponents(graph) {
		if len(cycle) < 2 {
			continue
		}
		for _, node := range cycle {
			id := node.(groupedInstanceID)
			if len(signals[id]) > 1 {
				cyclic = append(cyclic, id)
			}
		}
	}
	if len(cyclic) == 0 {
		return nil
	}

	// Reserve existing labels first so a signal suffix never shadows an
	// explicitly named processor, including one in a different group.
	used := make(map[component.Type]labelSet)
	for id := range signals {
		typ := id.ComponentID().Type()
		if used[typ] == nil {
			used[typ] = make(labelSet)
		}
		used[typ][id.label(plan.labelPrefix)] = true
	}

	// Graph traversal order is unspecified. Assign suffixes deterministically
	// when different component names sanitize to the same label.
	slices.SortFunc(cyclic, func(a, b groupedInstanceID) int {
		return cmp.Compare(a.NodeID(), b.NodeID())
	})
	split := make(map[groupedInstanceID]map[pipeline.Signal]string, len(cyclic))
	for _, id := range cyclic {
		split[id] = make(map[pipeline.Signal]string)
		labels := used[id.ComponentID().Type()]
		base := id.label(plan.labelPrefix)
		for _, signal := range signals[id] {
			split[id][signal] = labels.unique(common.LabelForParts(base, signal))
		}
	}
	return split
}
