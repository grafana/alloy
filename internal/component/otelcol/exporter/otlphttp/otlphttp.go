// Package otlphttp provides an otelcol.exporter.otlphttp component.
package otlphttp

import (
	"fmt"
	"log/slog"
	"maps"
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	otelcolCfg "github.com/grafana/alloy/internal/component/otelcol/config"
	"github.com/grafana/alloy/internal/component/otelcol/exporter"
	"github.com/grafana/alloy/internal/featuregate"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
	"go.opentelemetry.io/collector/pipeline"
)

func init() {
	component.Register(component.Registration{
		Name:      "otelcol.exporter.otlphttp",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   otelcol.ConsumerExports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			fact := otlphttpexporter.NewFactory()
			return exporter.New(opts, fact, args.(Arguments), exporter.TypeSignalConstFunc(exporter.TypeAll))
		},
	})
}

// Arguments configures the otelcol.exporter.otlphttp component.
type Arguments struct {
	Client HTTPClientArguments    `mapstructure:"client"`
	Queue  otelcol.QueueArguments `mapstructure:"sending_queue"`
	Retry  otelcol.RetryArguments `mapstructure:"retry_on_failure"`

	// DebugMetrics configures component internal metrics. Optional.
	DebugMetrics otelcolCfg.DebugMetricsArguments `mapstructure:"debug_metrics"`

	// The URLs to send metrics/logs/traces to. If omitted the exporter will
	// use Client.Endpoint by appending "/v1/metrics", "/v1/logs" or
	// "/v1/traces", respectively. If set, these settings override
	// Client.Endpoint for the corresponding signal.
	TracesEndpoint  string `mapstructure:"traces_endpoint"`
	MetricsEndpoint string `mapstructure:"metrics_endpoint"`
	LogsEndpoint    string `mapstructure:"logs_endpoint"`

	Encoding string `mapstructure:"encoding"`
}

var _ exporter.Arguments = Arguments{}
var _ otelcol.DeprecationLogger = Arguments{}

// LogDeprecations implements otelcol.DeprecationLogger.
func (args Arguments) LogDeprecations(logger *slog.Logger) {
	(*otelcol.HTTPClientArguments)(&args.Client).LogDeprecations(logger)
}

const (
	EncodingProto string = "proto"
	EncodingJSON  string = "json"
)

// SetToDefault implements syntax.Defaulter.
func (args *Arguments) SetToDefault() {
	*args = Arguments{
		Encoding: EncodingProto,
	}
	args.Queue.SetToDefault()
	args.Retry.SetToDefault()
	args.Client.SetToDefault()
	args.DebugMetrics.SetToDefault()
}

// Convert implements exporter.Arguments.
func (args Arguments) Convert() (otelcomponent.Config, error) {
	httpClientArgs := *(*otelcol.HTTPClientArguments)(&args.Client)
	convertedClientArgs, err := httpClientArgs.Convert()
	if err != nil {
		return nil, err
	}
	q, err := args.Queue.Convert()
	if err != nil {
		return nil, err
	}
	cfg := otlphttpexporter.NewFactory().CreateDefaultConfig().(*otlphttpexporter.Config)
	cfg.ClientConfig = *convertedClientArgs
	cfg.QueueConfig = q
	cfg.RetryConfig = *args.Retry.Convert()
	cfg.TracesEndpoint = args.TracesEndpoint
	cfg.MetricsEndpoint = args.MetricsEndpoint
	cfg.LogsEndpoint = args.LogsEndpoint
	cfg.Encoding = otlphttpexporter.EncodingType(args.Encoding)
	return cfg, nil
}

// Extensions implements exporter.Arguments.
func (args Arguments) Extensions() map[otelcomponent.ID]otelcomponent.Component {
	ext := (*otelcol.HTTPClientArguments)(&args.Client).Extensions()
	maps.Copy(ext, args.Queue.Extensions())
	return ext
}

// Exporters implements exporter.Arguments.
func (args Arguments) Exporters() map[pipeline.Signal]map[otelcomponent.ID]otelcomponent.Component {
	return nil
}

// DebugMetricsConfig implements exporter.Arguments.
func (args Arguments) DebugMetricsConfig() otelcolCfg.DebugMetricsArguments {
	return args.DebugMetrics
}

// RequiredFields implements syntax.RequiredFielder.
func (Arguments) RequiredFields() []string { return []string{"client"} }

// Validate implements syntax.Validator.
func (args *Arguments) Validate() error {
	if args.Encoding != EncodingProto && args.Encoding != EncodingJSON {
		return fmt.Errorf("invalid encoding type %s", args.Encoding)
	}
	return nil
}

// HTTPClientArguments is used to configure otelcol.exporter.otlphttp with
// component-specific defaults.
type HTTPClientArguments otelcol.HTTPClientArguments

// RequiredFields implements syntax.RequiredFielder.
func (HTTPClientArguments) RequiredFields() []string {
	return otelcol.HTTPClientArguments{}.RequiredFields()
}

// Default server settings.
var (
	DefaultMaxIdleConns    = 100
	DefaultIdleConnTimeout = 90 * time.Second
)

// SetToDefault implements syntax.Defaulter.
func (args *HTTPClientArguments) SetToDefault() {
	maxIdleConns := DefaultMaxIdleConns
	idleConnTimeout := DefaultIdleConnTimeout
	*args = HTTPClientArguments{
		MaxIdleConns:    maxIdleConns,
		IdleConnTimeout: idleConnTimeout,

		Timeout:           30 * time.Second,
		Headers:           map[string]string{},
		Compression:       otelcol.CompressionTypeGzip,
		ReadBufferSize:    0,
		WriteBufferSize:   512 * 1024,
		HTTP2PingTimeout:  15 * time.Second,
		ForceAttemptHTTP2: true,
	}
}
