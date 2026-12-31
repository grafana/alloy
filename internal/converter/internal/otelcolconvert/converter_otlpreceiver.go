package otelcolconvert

import (
	"fmt"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/receiver/otlp"
	"github.com/grafana/alloy/internal/converter/diag"
	"github.com/grafana/alloy/internal/converter/internal/common"
	"github.com/grafana/alloy/syntax/alloytypes"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configtls"
	"go.opentelemetry.io/collector/pipeline"
	"go.opentelemetry.io/collector/receiver/otlpreceiver"
)

func init() {
	converters = append(converters, otlpReceiverConverter{})
}

type otlpReceiverConverter struct{}

func (otlpReceiverConverter) Factory() component.Factory { return otlpreceiver.NewFactory() }

func (otlpReceiverConverter) InputComponentName() string { return "" }

func (otlpReceiverConverter) ConvertAndAppend(state *State, id componentstatus.InstanceID, cfg component.Config) diag.Diagnostics {
	var diags diag.Diagnostics

	label := state.AlloyComponentLabel()

	args := toOtelcolReceiverOTLP(state, id, cfg.(*otlpreceiver.Config))
	block := common.NewBlockWithOverride([]string{"otelcol", "receiver", "otlp"}, label, args)

	diags.Add(
		diag.SeverityLevelInfo,
		fmt.Sprintf("Converted %s into %s", StringifyInstanceID(id), StringifyBlock(block)),
	)

	state.Body().AppendBlock(block)
	return diags
}

func toOtelcolReceiverOTLP(state *State, id componentstatus.InstanceID, cfg *otlpreceiver.Config) *otlp.Arguments {
	var (
		nextMetrics = state.Next(id, pipeline.SignalMetrics)
		nextLogs    = state.Next(id, pipeline.SignalLogs)
		nextTraces  = state.Next(id, pipeline.SignalTraces)
	)

	return &otlp.Arguments{
		GRPC: (*otlp.GRPCServerArguments)(toGRPCServerArguments(cfg.Protocols.GRPC.Get())),
		HTTP: toHTTPConfigArguments(cfg.Protocols.HTTP),

		DebugMetrics: common.DefaultValue[otlp.Arguments]().DebugMetrics,

		Output: &otelcol.ConsumerArguments{
			Metrics: ToTokenizedConsumers(nextMetrics),
			Logs:    ToTokenizedConsumers(nextLogs),
			Traces:  ToTokenizedConsumers(nextTraces),
		},
	}
}

func toGRPCServerArguments(cfg *configgrpc.ServerConfig) *otelcol.GRPCServerArguments {
	if cfg == nil {
		return nil
	}

	return &otelcol.GRPCServerArguments{
		Endpoint:  cfg.NetAddr.Endpoint,
		Transport: string(cfg.NetAddr.Transport),

		TLS: toTLSServerArguments(cfg.TLS.Get()),

		MaxRecvMsgSize:       units.Base2Bytes(cfg.MaxRecvMsgSizeMiB) * units.MiB,
		MaxConcurrentStreams: cfg.MaxConcurrentStreams,
		ReadBufferSize:       units.Base2Bytes(cfg.ReadBufferSize),
		WriteBufferSize:      units.Base2Bytes(cfg.WriteBufferSize),

		Keepalive: toKeepaliveServerArguments(cfg.Keepalive.Get()),

		IncludeMetadata: cfg.IncludeMetadata,
	}
}

func toTLSServerArguments(cfg *configtls.ServerConfig) *otelcol.TLSServerArguments {
	if cfg == nil {
		return nil
	}

	return &otelcol.TLSServerArguments{
		TLSSetting: toTLSSetting(cfg.Config),

		ClientCAFile: cfg.ClientCAFile,
	}
}

func toTLSSetting(cfg configtls.Config) otelcol.TLSSetting {
	return otelcol.TLSSetting{
		CA:                          string(cfg.CAPem),
		CAFile:                      cfg.CAFile,
		Cert:                        string(cfg.CertPem),
		CertFile:                    cfg.CertFile,
		Key:                         alloytypes.Secret(cfg.KeyPem),
		KeyFile:                     cfg.KeyFile,
		MinVersion:                  cfg.MinVersion,
		MaxVersion:                  cfg.MaxVersion,
		ReloadInterval:              cfg.ReloadInterval,
		IncludeSystemCACertsPool:    cfg.IncludeSystemCACertsPool,
		IncludeInsecureCipherSuites: cfg.IncludeInsecureCipherSuites,
		//TODO(ptodev): Do we need to copy this slice?
		CipherSuites:     cfg.CipherSuites,
		CurvePreferences: cfg.CurvePreferences,
		TPMConfig:        toTPMConfig(cfg.TPMConfig),
	}
}

func toTPMConfig(cfg configtls.TPMConfig) *otelcol.TPMConfig {
	if cfg == (configtls.TPMConfig{}) {
		return nil
	}

	return &otelcol.TPMConfig{
		Enabled:   cfg.Enabled,
		Path:      cfg.Path,
		OwnerAuth: alloytypes.Secret(cfg.OwnerAuth),
		Auth:      alloytypes.Secret(cfg.Auth),
	}
}

func toKeepaliveServerArguments(cfg *configgrpc.KeepaliveServerConfig) *otelcol.KeepaliveServerArguments {
	if cfg == nil {
		return nil
	}

	return &otelcol.KeepaliveServerArguments{
		ServerParameters:  toKeepaliveServerParameters(cfg.ServerParameters.Get()),
		EnforcementPolicy: toKeepaliveEnforcementPolicy(cfg.EnforcementPolicy.Get()),
	}
}

func toKeepaliveServerParameters(cfg *configgrpc.KeepaliveServerParameters) *otelcol.KeepaliveServerParamaters {
	if cfg == nil {
		return nil
	}

	return &otelcol.KeepaliveServerParamaters{
		MaxConnectionIdle:     cfg.MaxConnectionIdle,
		MaxConnectionAge:      cfg.MaxConnectionAge,
		MaxConnectionAgeGrace: cfg.MaxConnectionAgeGrace,
		Time:                  cfg.Time,
		Timeout:               cfg.Timeout,
	}
}

func toKeepaliveEnforcementPolicy(cfg *configgrpc.KeepaliveEnforcementPolicy) *otelcol.KeepaliveEnforcementPolicy {
	if cfg == nil {
		return nil
	}

	return &otelcol.KeepaliveEnforcementPolicy{
		MinTime:             cfg.MinTime,
		PermitWithoutStream: cfg.PermitWithoutStream,
	}
}

func toHTTPConfigArguments(ocfg configoptional.Optional[otlpreceiver.HTTPConfig]) *otlp.HTTPConfigArguments {
	if !ocfg.HasValue() {
		return nil
	}
	cfg := ocfg.Get()

	return &otlp.HTTPConfigArguments{
		HTTPServerArguments: toHTTPServerArguments(&cfg.ServerConfig),

		TracesURLPath:  string(cfg.TracesURLPath),
		MetricsURLPath: string(cfg.MetricsURLPath),
		LogsURLPath:    string(cfg.LogsURLPath),
	}
}

func toHTTPServerArguments(cfg *confighttp.ServerConfig) *otelcol.HTTPServerArguments {
	if cfg == nil {
		return nil
	}

	var compressionAlgorithms []string
	if len(cfg.CompressionAlgorithms) > 0 {
		compressionAlgorithms = append([]string{}, cfg.CompressionAlgorithms...)
	} else {
		compressionAlgorithms = append([]string{}, otelcol.DefaultCompressionAlgorithms...)
	}

	// Upstream keeps the idle timeout in the keepalive section.
	var idleTimeout time.Duration
	if ka := cfg.Keepalive.Get(); ka != nil {
		idleTimeout = ka.IdleTimeout
	}

	return &otelcol.HTTPServerArguments{
		Endpoint: cfg.NetAddr.Endpoint,

		TLS: toTLSServerArguments(cfg.TLS.Get()),

		CORS: toCORSArguments(cfg.CORS.Get()),

		MaxRequestBodySize: units.Base2Bytes(cfg.MaxRequestBodySize),
		IncludeMetadata:    cfg.IncludeMetadata,

		CompressionAlgorithms: compressionAlgorithms,

		IdleTimeout:       idleTimeout,
		ReadTimeout:       cfg.ReadTimeout,
		ReadHeaderTimeout: cfg.ReadHeaderTimeout,
		WriteTimeout:      cfg.WriteTimeout,
	}
}

func toCORSArguments(cfg *confighttp.CORSConfig) *otelcol.CORSArguments {
	if cfg == nil {
		return nil
	}

	return &otelcol.CORSArguments{
		AllowedOrigins: cfg.AllowedOrigins,
		AllowedHeaders: cfg.AllowedHeaders,
		ExposedHeaders: cfg.ExposedHeaders,

		MaxAge: cfg.MaxAge,
	}
}
