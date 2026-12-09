package tapconverter

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/confmap"
	"go.uber.org/zap"
)

func userConfig() map[string]any {
	return map[string]any{
		"receivers": map[string]any{"otlp": map[string]any{}},
		"exporters": map[string]any{"debug": map[string]any{}},
		"extensions": map[string]any{
			"health_check": map[string]any{},
			"tap":          map[string]any{"endpoint": "0.0.0.0:12399"},
		},
		"service": map[string]any{
			"extensions": []any{"health_check", "tap"},
			"pipelines": map[string]any{
				"traces": map[string]any{
					"receivers": []any{"otlp"}, "processors": []any{"batch"}, "exporters": []any{"debug"},
				},
				"traces/other": map[string]any{"receivers": []any{"otlp"}, "exporters": []any{"debug"}},
				"metrics":      map[string]any{"receivers": []any{"otlp"}, "exporters": []any{"debug"}},
			},
		},
	}
}

func convert(t *testing.T, in map[string]any) map[string]any {
	t.Helper()
	conf := confmap.NewFromStringMap(in)
	c := NewFactory().Create(confmap.ConverterSettings{Logger: zap.NewNop()})
	require.NoError(t, c.Convert(context.Background(), conf))
	return conf.ToStringMap()
}

func TestWithoutTheExtensionNothingChanges(t *testing.T) {
	in := userConfig()
	svc := in["service"].(map[string]any)
	svc["extensions"] = []any{"health_check"}
	delete(in["extensions"].(map[string]any), "tap")
	require.Equal(t, in, convert(t, in))
	// An extension that is configured but doesn't run doesn't count.
	in = userConfig()
	in["service"].(map[string]any)["extensions"] = []any{"health_check"}
	require.Equal(t, in, convert(t, in))
}

func TestANamedTapExtensionCounts(t *testing.T) {
	in := userConfig()
	in["service"].(map[string]any)["extensions"] = []any{"tap/capture"}
	got := convert(t, in)
	require.Contains(t, got["processors"], "tap/traces")
}

func TestTheExtensionAddsTapsLast(t *testing.T) {
	got := convert(t, userConfig())

	pipelines := got["service"].(map[string]any)["pipelines"].(map[string]any)
	traces := pipelines["traces"].(map[string]any)
	require.Equal(t, []any{"batch", "tap/traces"}, traces["processors"], "the tap is last, after the user's processors")
	require.Equal(t, []any{"otlp"}, traces["receivers"])
	require.Equal(t, []any{"debug"}, traces["exporters"])
	require.Equal(t, []any{"tap/traces_other"}, pipelines["traces/other"].(map[string]any)["processors"])
	require.NotContains(t, pipelines["metrics"], "processors", "other signals are left alone")

	require.Contains(t, got["processors"], "tap/traces")
	require.Contains(t, got["processors"], "tap/traces_other")

	// The extensions are the user's, untouched.
	require.Equal(t, []any{"health_check", "tap"}, got["service"].(map[string]any)["extensions"])
}

func TestRunningTwiceAddsOnce(t *testing.T) {
	got := convert(t, convert(t, userConfig()))
	traces := got["service"].(map[string]any)["pipelines"].(map[string]any)["traces"].(map[string]any)
	require.Equal(t, []any{"batch", "tap/traces"}, traces["processors"])
}

func TestNoTracesPipelineChangesNothing(t *testing.T) {
	in := userConfig()
	delete(in["service"].(map[string]any)["pipelines"].(map[string]any), "traces")
	delete(in["service"].(map[string]any)["pipelines"].(map[string]any), "traces/other")
	require.Equal(t, in, convert(t, in))
}

func TestMalformedConfigIsAnError(t *testing.T) {
	_, _, err := plan(map[string]any{"service": map[string]any{"pipelines": map[string]any{
		"traces": map[string]any{"processors": "batch"},
	}}})
	require.ErrorContains(t, err, `pipeline "traces"`)
}
