// Package converter injects telemetry capture into the configuration, so that
// the person who runs Alloy doesn't change theirs.
//
// When the tap extension is in service.extensions, it adds a dormant tap
// processor to every traces pipeline, so the person who turns capture on only
// lists the extension. It changes the configuration in memory only. Without the
// extension, it does nothing.
package tapconverter

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"

	"github.com/grafana/alloy/extension/tap/processor"
	"github.com/grafana/alloy/extension/tap/tapextension"
)

// NewFactory creates the converter factory to add to the collector's
// ConverterFactories.
func NewFactory() confmap.ConverterFactory {
	return confmap.NewConverterFactory(func(set confmap.ConverterSettings) confmap.Converter {
		return converter{logger: set.Logger}
	})
}

type converter struct{ logger *zap.Logger }

func (c converter) Convert(_ context.Context, conf *confmap.Conf) error {
	m := conf.ToStringMap()
	if !hasTap(m) {
		return nil
	}
	patch, taps, err := plan(m)
	if err != nil {
		return fmt.Errorf("add telemetry capture: %w", err)
	}
	if len(taps) == 0 {
		c.logger.Warn("telemetry capture is on, but the configuration has no traces pipeline to tap")
		return nil
	}
	c.logger.Info("the tap extension is configured: added taps to the configuration in memory",
		zap.Strings("taps", taps))
	return conf.Merge(confmap.NewFromStringMap(patch))
}

// hasTap reports whether the tap extension is one of the extensions that run.
func hasTap(m map[string]any) bool {
	service, _ := m["service"].(map[string]any)
	exts, _ := service["extensions"].([]any)
	for _, e := range exts {
		if name, _ := e.(string); name != "" {
			if typ, _, _ := strings.Cut(name, "/"); typ == tapextension.Type.String() {
				return true
			}
		}
	}
	return false
}

// plan returns what to merge into the configuration m, and the names of the
// taps it adds. Lists in a merge replace the old ones, so the patch holds the
// complete new lists.
func plan(m map[string]any) (patch map[string]any, taps []string, err error) {
	service, _ := m["service"].(map[string]any)
	pipelines, _ := service["pipelines"].(map[string]any)

	procs := map[string]any{}
	newPipelines := map[string]any{}
	for id, raw := range pipelines {
		if typ, _, _ := strings.Cut(id, "/"); typ != "traces" {
			continue
		}
		pipeline, _ := raw.(map[string]any)
		name := processor.Type.String() + "/" + strings.ReplaceAll(id, "/", "_")
		existing, err := stringList(pipeline["processors"])
		if err != nil {
			return nil, nil, fmt.Errorf("pipeline %q: %w", id, err)
		}
		if contains(existing, name) {
			continue
		}
		procs[name] = map[string]any{}
		// Last, so the tap sees what the pipeline's exporters receive.
		// TODO(capture): also tap the input, or after a named processor, and skip
		// pipelines that share a receiver, so a span isn't copied twice.
		newPipelines[id] = map[string]any{"processors": toAny(append(slices.Clone(existing), name))}
		taps = append(taps, name)
	}
	if len(taps) == 0 {
		return nil, nil, nil
	}

	patch = map[string]any{
		"processors": procs,
		"service":    map[string]any{"pipelines": newPipelines},
	}
	return patch, taps, nil
}

func stringList(v any) ([]string, error) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected a list, got %T", v)
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("expected a name, got %T", item)
		}
		out = append(out, s)
	}
	return out, nil
}

func toAny(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

func contains(list []string, s string) bool {
	for _, item := range list {
		if item == s {
			return true
		}
	}
	return false
}
