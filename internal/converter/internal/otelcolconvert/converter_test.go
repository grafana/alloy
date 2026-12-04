package otelcolconvert

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/receiver"
	"gopkg.in/yaml.v3"

	"github.com/grafana/alloy/internal/component"
	_ "github.com/grafana/alloy/internal/component/all" // Registers the components.
	"github.com/grafana/alloy/internal/component/componenttest/configtest"
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/ast"
	"github.com/grafana/alloy/syntax/parser"
	"github.com/grafana/alloy/syntax/printer"
)

// converterGaps lists, for each component, the upstream settings its converter
// doesn't carry over yet, and why. Remove an entry once the converter handles it.
var converterGaps = map[string]map[string]string{
	"otelcol.exporter.otlphttp": {
		"TracesEndpoint":                           "TODO: the converter drops traces_endpoint",
		"MetricsEndpoint":                          "TODO: the converter drops metrics_endpoint",
		"LogsEndpoint":                             "TODO: the converter drops logs_endpoint",
		"ClientConfig.CompressionParams":           "TODO: the converter drops compression_params",
		"ClientConfig.Cookies":                     "TODO: the converter drops cookies",
		"ClientConfig.TLS.Config.CurvePreferences": "TODO: the converter drops tls.curve_preferences",
		"ClientConfig.TLS.Config.TPMConfig":        "TODO: the converter drops tls.tpm",
		"QueueConfig.value.WaitForResult":          "TODO: the converter drops sending_queue.wait_for_result",
		"ClientConfig.Keepalive":                   "TODO: the converter writes keepalive as the deprecated settings",
		"ClientConfig.IdleConnTimeout":             "TODO: the converter writes keepalive as the deprecated settings",
		"ClientConfig.MaxIdleConns":                "TODO: the converter writes keepalive as the deprecated settings",
		"ClientConfig.MaxIdleConnsPerHost":         "TODO: the converter writes keepalive as the deprecated settings",
	},
	"otelcol.receiver.otlp": {
		"Protocols.GRPC.value.TLS.value.Config.CurvePreferences":              "TODO: the converter drops tls.curve_preferences",
		"Protocols.GRPC.value.TLS.value.Config.TPMConfig":                     "TODO: the converter drops tls.tpm",
		"Protocols.HTTP.value.ServerConfig.TLS.value.Config.CurvePreferences": "TODO: the converter drops tls.curve_preferences",
		"Protocols.HTTP.value.ServerConfig.TLS.value.Config.TPMConfig":        "TODO: the converter drops tls.tpm",
		"Protocols.HTTP.value.ServerConfig.Keepalive":                         "TODO: the converter writes keepalive as the deprecated settings",
		"Protocols.HTTP.value.ServerConfig.IdleTimeout":                       "TODO: the converter writes keepalive as the deprecated settings",
	},
}

// TestConfigFiles converts the otel section of each configtest file of a
// component to Alloy syntax, the way alloy convert does, and checks that the
// result means the same as the file's alloy section.
func TestConfigFiles(t *testing.T) {
	var tested int
	for _, conv := range converters {
		name := alloyComponentName(conv)
		reg, ok := component.Get(name)
		if name == "" || !ok {
			continue
		}
		dir := filepath.Join(packageDir(t, reflect.TypeOf(reg.Args).PkgPath()), "testdata")
		if paths, _ := filepath.Glob(filepath.Join(dir, "*.txtar")); len(paths) == 0 {
			continue
		}

		tested++
		t.Run(name, func(t *testing.T) {
			for _, f := range configtest.Files(t, dir) {
				if f.Alloy == nil || f.OTel == nil || f.AlloyError != "" || f.OTelError != "" {
					continue
				}
				t.Run(f.Name, func(t *testing.T) {
					converted := convertComponent(t, conv, name, *f.OTel)
					expected := upstreamConfig(t, reg, *f.Alloy)
					actual := upstreamConfig(t, reg, converted)
					if diff := configtest.Diff(expected, actual, converterGaps[name]); diff != "" {
						t.Errorf("alloy convert gives a different result from the alloy section (-alloy +converted):\n%s\nConverted:\n%s", diff, converted)
					}
				})
			}
		})
	}
	require.NotZero(t, tested, "no component with a converter has configtest files")
}

// alloyComponentName returns the name of the Alloy component that conv
// converts a receiver or an exporter to, such as otelcol.receiver.otlp, or ""
// for other kinds of components. Receivers don't report an input component,
// so their name comes from the factory's type.
func alloyComponentName(conv ComponentConverter) string {
	switch conv.Factory().(type) {
	case receiver.Factory:
		return "otelcol.receiver." + conv.Factory().Type().String()
	case exporter.Factory:
		return conv.InputComponentName()
	}
	return ""
}

// convertComponent converts otel, the YAML of conv's component, in a minimal
// pipeline, and returns the body of the Alloy block for the component name,
// with any output block emptied.
func convertComponent(t *testing.T, conv ComponentConverter, name, otel string) string {
	t.Helper()

	var cfg map[string]any
	require.NoError(t, yaml.Unmarshal([]byte(otel), &cfg))
	id := conv.Factory().Type().String()
	collector := map[string]any{
		"receivers": map[string]any{"otlp": map[string]any{"protocols": map[string]any{"grpc": nil}}},
		"exporters": map[string]any{"otlp": map[string]any{"endpoint": "localhost:4317"}},
		"service": map[string]any{"pipelines": map[string]any{"traces": map[string]any{
			"receivers": []string{"otlp"}, "exporters": []string{"otlp"},
		}}},
	}
	switch conv.Factory().(type) {
	case receiver.Factory:
		collector["receivers"] = map[string]any{id: cfg}
		collector["service"] = map[string]any{"pipelines": map[string]any{"traces": map[string]any{
			"receivers": []string{id}, "exporters": []string{"otlp"},
		}}}
	case exporter.Factory:
		collector["exporters"] = map[string]any{id: cfg}
		collector["service"] = map[string]any{"pipelines": map[string]any{"traces": map[string]any{
			"receivers": []string{"otlp"}, "exporters": []string{id},
		}}}
	default:
		t.Fatalf("%s: only receivers and exporters are supported", name)
	}
	in, err := yaml.Marshal(collector)
	require.NoError(t, err)

	out, diags := Convert(in, nil)
	for _, d := range diags {
		require.Less(t, d.Severity, diag.SeverityLevelError, "converting:\n%s\n%s", in, diags.Error())
	}

	f, err := parser.ParseFile("", out)
	require.NoError(t, err)
	for _, stmt := range f.Body {
		block, ok := stmt.(*ast.BlockStmt)
		if !ok || strings.Join(block.Name, ".") != name {
			continue
		}
		for _, inner := range block.Body {
			if b, ok := inner.(*ast.BlockStmt); ok && strings.Join(b.Name, ".") == "output" {
				b.Body = nil // It refers to the other components of the pipeline.
			}
		}
		var buf bytes.Buffer
		require.NoError(t, printer.Fprint(&buf, block.Body))
		return buf.String()
	}
	t.Fatalf("alloy convert produced no %s block:\n%s", name, out)
	return ""
}

// upstreamConfig decodes src as the arguments of reg, and returns the upstream
// config they convert to.
func upstreamConfig(t *testing.T, reg component.Registration, src string) otelcomponent.Config {
	t.Helper()

	args := reg.CloneArguments()
	require.NoError(t, syntax.Unmarshal([]byte(src), args), "Alloy syntax:\n%s", src)
	conv, ok := args.(interface {
		Convert() (otelcomponent.Config, error)
	})
	require.True(t, ok, "%T has no Convert method", args)
	cfg, err := conv.Convert()
	require.NoError(t, err)
	return cfg
}

func packageDir(t *testing.T, pkgPath string) string {
	t.Helper()
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", pkgPath).Output()
	require.NoError(t, err)
	return strings.TrimSpace(string(out))
}
