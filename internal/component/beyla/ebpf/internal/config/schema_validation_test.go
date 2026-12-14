//go:build (linux && arm64) || (linux && amd64)

package config

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/xeipuuv/gojsonschema"
)

// allowlist covers real Beyla keys the published schema doesn't export.
var allowlist = map[string]bool{
	"injector/disable_auto_restart": true,
}

// TestEmittedConfigMatchesSchema builds a maximal config and asserts every emitted
// key exists in Beyla's published schema, so a typo'd or misplaced key — which Beyla
// would silently ignore at runtime — fails here instead. denyUnknownKeys makes the
// schema reject undeclared keys (it sets additionalProperties nowhere). This is a
// key-existence check: the maximal config uses placeholder values, so type and enum
// mismatches are expected and ignored.
func TestEmittedConfigMatchesSchema(t *testing.T) {
	args := populatedArguments()
	cfg := buildYAML(t, args, Runtime{Port: 12345})

	schema := loadBeylaSchema(t)
	denyUnknownKeys(schema)
	stripPatterns(schema)

	result, err := gojsonschema.Validate(gojsonschema.NewGoLoader(schema), gojsonschema.NewGoLoader(cfg))
	require.NoError(t, err)

	for _, e := range result.Errors() {
		if e.Type() != "additional_property_not_allowed" {
			continue
		}
		path := fmt.Sprint(e.Details()["property"])
		if field := e.Field(); field != "(root)" {
			path = field + "/" + path
		}
		if !allowlist[path] {
			t.Errorf("emitted key absent from Beyla schema (typo or drift): %s", path)
		}
	}
}

func loadBeylaSchema(t *testing.T) map[string]any {
	t.Helper()
	schemaBytes, err := os.ReadFile("gen/beyla/schema.json")
	require.NoError(t, err)
	var schema map[string]any
	require.NoError(t, json.Unmarshal(schemaBytes, &schema))
	return schema
}

func TestSupportedSectionsCoverSchema(t *testing.T) {
	args := populatedArguments()
	cfg := buildYAML(t, args, Runtime{Port: 12345})
	defs := loadBeylaSchema(t)["$defs"].(map[string]any)

	tests := []struct {
		definition string
		path       []string
	}{
		{"Attributes", []string{"attributes"}},
		{"BeylaDiscoveryConfig", []string{"discovery"}},
		{"SDKInject", []string{"injector"}},
		{"NodeJSConfig", []string{"nodejs"}},
		{"InternalMetricsConfig", []string{"internal_metrics"}},
		{"AttributesConfig", []string{"filter"}},
		{"PrometheusConfig", []string{"prometheus_export"}},
		{"EBPFTracer", []string{"ebpf"}},
		{"Buckets", []string{"prometheus_export", "buckets"}},
		{"CloudMetadataConfig", []string{"cloud_metadata"}},
		{"Route53MetadataConfig", []string{"cloud_metadata", "route53"}},
		{"DotnetRuntimeMetricsConfig", []string{"dotnet_runtime_metrics"}},
		{"NameResolverConfig", []string{"name_resolver"}},
		{"GCENameResolverConfig", []string{"name_resolver", "gce"}},
		{"AzureNameResolverConfig", []string{"name_resolver", "azure"}},
		{"PeerMetadataConfig", []string{"peer_metadata"}},
		{"MetadataCentralConfig", []string{"peer_metadata", "central"}},
		{"PeerMetadataTLSConfig", []string{"peer_metadata", "tls"}},
		{"RustConfig", []string{"rust"}},
	}
	for _, tt := range tests {
		t.Run(tt.definition, func(t *testing.T) {
			emitted := cfg
			for _, key := range tt.path {
				require.Contains(t, emitted, key)
				emitted = emitted[key].(map[string]any)
			}
			definition, ok := defs[tt.definition].(map[string]any)
			require.True(t, ok, "Beyla schema no longer defines %s; update this test and the Alloy translation", tt.definition)
			assertSchemaCoverage(t, defs, tt.definition, definition, emitted, strings.Join(tt.path, "."))
		})
	}
}

// These properties are intentionally unsupported, managed by Alloy, or redundant upstream aliases.
var omittedSchemaProperties = map[string]bool{
	"BeylaDiscoveryConfig.infer_service_namespace": true, // Go namespace inference is not exposed by Alloy.
	"EBPFTracer.log_enricher":                      true, // Log enrichment is not ready for Alloy.
	"PrometheusConfig.path":                        true,
	"InternalMetricsConfig.prometheus":             true,
	"RegexSelector.exe_path_regexp":                true, // exe_path accepts the same regexp.
}

func assertSchemaCoverage(t *testing.T, defs map[string]any, name string, definition map[string]any, emitted any, path string) {
	t.Helper()
	if ref, ok := definition["$ref"].(string); ok {
		name = strings.TrimPrefix(ref, "#/$defs/")
		definition = defs[name].(map[string]any)
	}
	// These types marshal as strings, despite the schema describing their Go fields.
	if name == "IntEnum" || name == "InstrumentableType" {
		return
	}
	if items, ok := definition["items"].(map[string]any); ok {
		values := emitted.([]any)
		require.NotEmpty(t, values)
		assertSchemaCoverage(t, defs, name, items, values[0], path)
	}
	if properties, ok := definition["properties"].(map[string]any); ok && len(properties) > 0 {
		values, ok := emitted.(map[string]any)
		require.True(t, ok, "%s must emit a mapping", name)
		for key, child := range properties {
			if omittedSchemaProperties[name+"."+key] {
				continue
			}
			// Beyla's shared selector schema exposes identity fields in injector
			// rules, but its configuration validation explicitly rejects them.
			if strings.HasPrefix(path, "injector.") &&
				(key == "service_name" || key == "service_namespace") {

				continue
			}
			require.Contains(t, values, key, "Beyla option missing from Alloy: %s.%s", name, key)
			assertSchemaCoverage(t, defs, name+"."+key, child.(map[string]any), values[key], path+"."+key)
		}
	}
}

func TestInstrumentationsCoverSchema(t *testing.T) {
	defs := loadBeylaSchema(t)["$defs"].(map[string]any)
	for _, name := range []string{"MetricsConfig", "PrometheusConfig", "TracesConfig"} {
		properties := defs[name].(map[string]any)["properties"].(map[string]any)
		items := properties["instrumentations"].(map[string]any)["items"].(map[string]any)
		var values []string
		for _, value := range items["enum"].([]any) {
			values = append(values, value.(string))
		}
		require.ElementsMatch(t, values, instrumentationValues, name)
	}
}

func TestMetricFeaturesCoverSchema(t *testing.T) {
	defs := loadBeylaSchema(t)["$defs"].(map[string]any)
	items := defs["Features"].(map[string]any)["items"].(map[string]any)
	var schemaValues []string
	for _, alternative := range items["oneOf"].([]any) {
		for _, value := range alternative.(map[string]any)["enum"].([]any) {
			feature := value.(string)
			schemaValues = append(schemaValues, feature)
			require.True(t, validMetricFeature(feature), "Beyla metric feature missing from Alloy: %s", feature)
		}
	}
	// application_jvm remains accepted by Alloy for backwards compatibility.
	require.ElementsMatch(t, append(schemaValues, "application_jvm"), metricFeatureValues)
}

func TestNameResolverSourcesMatchSchema(t *testing.T) {
	defs := loadBeylaSchema(t)["$defs"].(map[string]any)
	properties := defs["NameResolverConfig"].(map[string]any)["properties"].(map[string]any)
	items := properties["sources"].(map[string]any)["items"].(map[string]any)
	var values []string
	for _, value := range items["enum"].([]any) {
		values = append(values, value.(string))
	}
	require.ElementsMatch(t, values, nameResolverSourceValues)
}

// denyUnknownKeys sets additionalProperties:false on every object node that declares
// properties, so gojsonschema rejects keys the schema doesn't declare.
func denyUnknownKeys(v any) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	if props, ok := m["properties"].(map[string]any); ok {
		if _, set := m["additionalProperties"]; !set {
			m["additionalProperties"] = false
		}
		for _, child := range props {
			denyUnknownKeys(child)
		}
	}
	for _, child := range m {
		denyUnknownKeys(child)
	}
}

// stripPatterns removes the "pattern" keyword from every schema node. Some of
// Beyla's upstream patterns use
// \uXXXX escapes, which are valid PCRE/JS regex syntax but not the RE2 syntax
// Go's regexp package implements. gojsonschema compiles every "pattern" while
// loading the schema, so one such pattern fails schema loading outright rather
// than just a later match. Dropping "pattern" is safe here: this test only
// checks key existence (see the doc comment above), and pattern mismatches are
// already filtered out of the reported errors.
func stripPatterns(v any) {
	m, ok := v.(map[string]any)
	if !ok {
		return
	}
	delete(m, "pattern")
	for _, child := range m {
		stripPatterns(child)
	}
}
