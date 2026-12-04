package otelcol

import (
	"fmt"
	"log/slog"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/alloy/internal/component/otelcol/auth"
	"github.com/grafana/alloy/syntax"
	otelcomponent "go.opentelemetry.io/collector/component"
	otelconfigauth "go.opentelemetry.io/collector/config/configauth"
	"go.opentelemetry.io/collector/config/configcompression"
	otelconfighttp "go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/config/confignet"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
)

// HTTPServerArguments holds shared settings for components which launch HTTP
// servers.
type HTTPServerArguments struct {
	Endpoint string `alloy:"endpoint,attr,optional"`

	TLS *TLSServerArguments `alloy:"tls,block,optional"`

	CORS *CORSArguments `alloy:"cors,block,optional"`

	// Auth is a binding to an otelcol.auth.* component extension which handles
	// authentication.
	// alloy name is auth instead of authentication so the user interface is the same as exporter components.
	Authentication *auth.Handler `alloy:"auth,attr,optional"`

	MaxRequestBodySize    units.Base2Bytes `alloy:"max_request_body_size,attr,optional"`
	IncludeMetadata       bool             `alloy:"include_metadata,attr,optional"`
	CompressionAlgorithms []string         `alloy:"compression_algorithms,attr,optional"`

	KeepAlivesEnabled *bool `alloy:"keep_alives_enabled,attr,optional"`

	IdleTimeout       time.Duration `alloy:"idle_timeout,attr,optional"`
	ReadTimeout       time.Duration `alloy:"read_timeout,attr,optional"`
	WriteTimeout      time.Duration `alloy:"write_timeout,attr,optional"`
	ReadHeaderTimeout time.Duration `alloy:"read_header_timeout,attr,optional"`

	// Keepalive configures HTTP keep-alive settings. When set, it takes
	// precedence over the deprecated idle_timeout attribute above.
	Keepalive *HTTPKeepaliveServerArguments `alloy:"keepalive,block,optional"`
}

var DefaultCompressionAlgorithms = []string{"", "gzip", "zstd", "zlib", "snappy", "deflate", "lz4"}

// Default HTTP server timeouts, matching otelconfighttp.NewDefaultServerConfig().
// ReadTimeout has no default upstream (0 = unbounded).
const (
	DefaultHTTPServerIdleTimeout       = 1 * time.Minute
	DefaultHTTPServerReadHeaderTimeout = 1 * time.Minute
	DefaultHTTPServerWriteTimeout      = 30 * time.Second
)

func copyStringSlice(s []string) []string {
	if s == nil {
		return nil
	}
	return append([]string(nil), s...)
}

// Convert converts args into the upstream type.
func (args *HTTPServerArguments) Convert() (configoptional.Optional[otelconfighttp.ServerConfig], error) {
	if args == nil {
		return configoptional.None[otelconfighttp.ServerConfig](), nil
	}

	if args.KeepAlivesEnabled != nil && !*args.KeepAlivesEnabled && args.Keepalive != nil {
		return configoptional.None[otelconfighttp.ServerConfig](), fmt.Errorf("keep_alives_enabled can't be false when keepalive is also configured; keepalive always re-enables keep-alives")
	}

	// If auth is set by the user retrieve the associated extension from the handler.
	// if the extension does not support server auth an error will be returned.
	var authentication configoptional.Optional[otelconfighttp.AuthConfig]
	if args.Authentication != nil {
		ext, err := args.Authentication.GetExtension(auth.Server)
		if err != nil {
			return configoptional.None[otelconfighttp.ServerConfig](), err
		}

		authentication = configoptional.Some(otelconfighttp.AuthConfig{
			Config: otelconfigauth.Config{
				AuthenticatorID: ext.ID,
			},
		})
	}

	// Default true boolean
	keepAliveEnabled := true
	if args.KeepAlivesEnabled != nil {
		keepAliveEnabled = *args.KeepAlivesEnabled
	}

	return configoptional.Some(otelconfighttp.ServerConfig{
		NetAddr:               confignet.AddrConfig{Endpoint: args.Endpoint, Transport: confignet.TransportTypeTCP},
		TLS:                   args.TLS.Convert(),
		KeepAlivesEnabled:     keepAliveEnabled, //nolint:staticcheck // migrate to confighttp Keepalive
		CORS:                  args.CORS.Convert(),
		MaxRequestBodySize:    int64(args.MaxRequestBodySize),
		IncludeMetadata:       args.IncludeMetadata,
		CompressionAlgorithms: copyStringSlice(args.CompressionAlgorithms),
		Auth:                  authentication,
		IdleTimeout:           args.IdleTimeout, //nolint:staticcheck // migrate to confighttp Keepalive
		ReadHeaderTimeout:     args.ReadHeaderTimeout,
		WriteTimeout:          args.WriteTimeout,
		ReadTimeout:           args.ReadTimeout,
		Keepalive:             args.Keepalive.Convert(),
	}), nil
}

// Temporary function until all upstream components are converted to use configoptional.Optional.
func (args *HTTPServerArguments) ConvertToPtr() (*otelconfighttp.ServerConfig, error) {
	converted, err := args.Convert()
	return converted.Get(), err
}

// Extensions exposes extensions used by args.
func (args *HTTPServerArguments) Extensions() map[otelcomponent.ID]otelcomponent.Component {
	m := make(map[otelcomponent.ID]otelcomponent.Component)
	if args.Authentication != nil {
		ext, err := args.Authentication.GetExtension(auth.Server)
		// Extension will not be registered if there was an error.
		if err != nil {
			return m
		}
		m[ext.ID] = ext.Extension
	}
	return m
}

// HTTPKeepaliveServerArguments configures HTTP keep-alive settings for an HTTP
// server.
type HTTPKeepaliveServerArguments struct {
	IdleTimeout time.Duration `alloy:"idle_timeout,attr,optional"`
}

var _ syntax.Defaulter = (*HTTPKeepaliveServerArguments)(nil)

// DefaultKeepaliveServerIdleTimeout matches otelconfighttp.NewDefaultKeepaliveServerConfig().
const DefaultKeepaliveServerIdleTimeout = 1 * time.Minute

// SetToDefault implements syntax.Defaulter.
func (args *HTTPKeepaliveServerArguments) SetToDefault() {
	*args = HTTPKeepaliveServerArguments{
		IdleTimeout: DefaultKeepaliveServerIdleTimeout,
	}
}

// Convert converts args into the upstream type.
func (args *HTTPKeepaliveServerArguments) Convert() configoptional.Optional[otelconfighttp.KeepaliveServerConfig] {
	if args == nil {
		return configoptional.None[otelconfighttp.KeepaliveServerConfig]()
	}

	return configoptional.Some(otelconfighttp.KeepaliveServerConfig{
		IdleTimeout: args.IdleTimeout,
	})
}

// CORSArguments holds shared CORS settings for components which launch HTTP
// servers.
type CORSArguments struct {
	AllowedOrigins []string `alloy:"allowed_origins,attr,optional"`
	AllowedHeaders []string `alloy:"allowed_headers,attr,optional"`
	ExposedHeaders []string `alloy:"exposed_headers,attr,optional"`

	MaxAge int `alloy:"max_age,attr,optional"`
}

// Convert converts args into the upstream type.
func (args *CORSArguments) Convert() configoptional.Optional[otelconfighttp.CORSConfig] {
	if args == nil {
		return configoptional.None[otelconfighttp.CORSConfig]()
	}

	return configoptional.Some(otelconfighttp.CORSConfig{
		AllowedOrigins: copyStringSlice(args.AllowedOrigins),
		AllowedHeaders: copyStringSlice(args.AllowedHeaders),
		ExposedHeaders: copyStringSlice(args.ExposedHeaders),
		MaxAge:         args.MaxAge,
	})
}

// HTTPClientArguments holds shared HTTP settings for components which launch
// HTTP clients.
type HTTPClientArguments struct {
	Endpoint string `mapstructure:"endpoint"`

	ProxyUrl string `mapstructure:"proxy_url"`

	Compression       CompressionType    `mapstructure:"compression"`
	CompressionParams *CompressionParams `mapstructure:"compression_params"`

	TLS TLSClientArguments `mapstructure:"tls"`

	ReadBufferSize       units.Base2Bytes  `mapstructure:"read_buffer_size"`
	WriteBufferSize      units.Base2Bytes  `mapstructure:"write_buffer_size"`
	Timeout              time.Duration     `mapstructure:"timeout"`
	Headers              map[string]string `mapstructure:"headers"`
	MaxIdleConns         int               `mapstructure:"max_idle_conns"`
	MaxIdleConnsPerHost  int               `mapstructure:"max_idle_conns_per_host"`
	MaxConnsPerHost      int               `mapstructure:"max_conns_per_host"`
	IdleConnTimeout      time.Duration     `mapstructure:"idle_conn_timeout"`
	DisableKeepAlives    bool              `mapstructure:"disable_keep_alives"`
	HTTP2ReadIdleTimeout time.Duration     `mapstructure:"http2_read_idle_timeout"`
	HTTP2PingTimeout     time.Duration     `mapstructure:"http2_ping_timeout"`
	ForceAttemptHTTP2    bool              `mapstructure:"force_attempt_http2"`

	// Auth is a binding to an otelcol.auth.* component extension which handles
	// authentication.
	// alloy name is auth instead of authentication to not break user interface compatibility.
	Authentication *auth.Handler `mapstructure:"auth"`

	Cookies *Cookies `mapstructure:"cookies"`

	// Keepalive configures HTTP keep-alive settings. When set, it takes
	// precedence over the deprecated idle_conn_timeout, max_idle_conns, and
	// max_idle_conns_per_host attributes above.
	Keepalive *KeepaliveArguments `mapstructure:"keepalive"`
}

// RequiredFields implements syntax.RequiredFielder.
func (HTTPClientArguments) RequiredFields() []string { return []string{"endpoint"} }

// KeepaliveArguments configures HTTP keep-alive settings for an HTTP client.
type KeepaliveArguments struct {
	IdleConnTimeout     time.Duration `mapstructure:"idle_conn_timeout"`
	MaxIdleConns        int           `mapstructure:"max_idle_conns"`
	MaxIdleConnsPerHost int           `mapstructure:"max_idle_conns_per_host"`
}

var _ syntax.Defaulter = (*KeepaliveArguments)(nil)

// Default values match net/http.DefaultTransport, mirroring the exporter-level
// defaults for the deprecated idle_conn_timeout/max_idle_conns attributes.
const (
	DefaultKeepaliveIdleConnTimeout = 90 * time.Second
	DefaultKeepaliveMaxIdleConns    = 100
)

// SetToDefault implements syntax.Defaulter.
func (args *KeepaliveArguments) SetToDefault() {
	*args = KeepaliveArguments{
		IdleConnTimeout: DefaultKeepaliveIdleConnTimeout,
		MaxIdleConns:    DefaultKeepaliveMaxIdleConns,
	}
}

// Convert converts args into the upstream type.
func (args *KeepaliveArguments) Convert() configoptional.Optional[otelconfighttp.KeepaliveClientConfig] {
	if args == nil {
		return configoptional.None[otelconfighttp.KeepaliveClientConfig]()
	}

	return configoptional.Some(otelconfighttp.KeepaliveClientConfig{
		IdleConnTimeout:     args.IdleConnTimeout,
		MaxIdleConns:        args.MaxIdleConns,
		MaxIdleConnsPerHost: args.MaxIdleConnsPerHost,
	})
}

// Convert converts args into the upstream type.
func (args *HTTPClientArguments) Convert() (*otelconfighttp.ClientConfig, error) {
	if args == nil {
		return nil, nil
	}

	if args.DisableKeepAlives && args.Keepalive != nil {
		return nil, fmt.Errorf("disable_keep_alives can't be true when keepalive is also configured; keepalive always re-enables keep-alives")
	}

	// Configure the authentication if args.Auth is set.
	var authentication configoptional.Optional[otelconfigauth.Config]
	if args.Authentication != nil {
		ext, err := args.Authentication.GetExtension(auth.Client)
		if err != nil {
			return nil, err
		}
		authentication = configoptional.Some(otelconfigauth.Config{AuthenticatorID: ext.ID})
	}

	opaqueHeaders := configopaque.MapList{}
	for headerName, headerVal := range args.Headers {
		opaqueHeaders.Set(headerName, configopaque.String(headerVal))
	}

	v := otelconfighttp.ClientConfig{
		Endpoint: args.Endpoint,

		ProxyURL: args.ProxyUrl,

		Compression: args.Compression.Convert(),

		TLS: *args.TLS.Convert(),

		ReadBufferSize:       int(args.ReadBufferSize),
		WriteBufferSize:      int(args.WriteBufferSize),
		Timeout:              args.Timeout,
		Headers:              opaqueHeaders,
		MaxIdleConns:         args.MaxIdleConns,        //nolint:staticcheck // migrate to confighttp Keepalive
		MaxIdleConnsPerHost:  args.MaxIdleConnsPerHost, //nolint:staticcheck // migrate to confighttp Keepalive
		MaxConnsPerHost:      args.MaxConnsPerHost,
		IdleConnTimeout:      args.IdleConnTimeout,   //nolint:staticcheck // migrate to confighttp Keepalive
		DisableKeepAlives:    args.DisableKeepAlives, //nolint:staticcheck // migrate to confighttp Keepalive
		HTTP2ReadIdleTimeout: args.HTTP2ReadIdleTimeout,
		HTTP2PingTimeout:     args.HTTP2PingTimeout,
		ForceAttemptHTTP2:    args.ForceAttemptHTTP2,

		Auth: authentication,

		Cookies:   args.Cookies.Convert(),
		Keepalive: args.Keepalive.Convert(),
	}

	if args.CompressionParams != nil {
		v.CompressionParams = *args.CompressionParams.Convert()
	}

	return &v, nil
}

// Extensions exposes extensions used by args.
func (args *HTTPClientArguments) Extensions() map[otelcomponent.ID]otelcomponent.Component {
	m := make(map[otelcomponent.ID]otelcomponent.Component)
	if args.Authentication != nil {
		ext, err := args.Authentication.GetExtension(auth.Client)
		if err != nil {
			return m
		}
		m[ext.ID] = ext.Extension
	}
	return m
}

var _ DeprecationLogger = (*HTTPClientArguments)(nil)

// LogDeprecations logs a warning for each deprecated client setting in use.
// Call it from the embedding component's own LogDeprecations.
func (args *HTTPClientArguments) LogDeprecations(logger *slog.Logger) {
	if logger == nil || args == nil {
		return
	}
	if args.Cookies != nil && args.Cookies.Enabled != nil {
		logger.Warn("client.cookies.enabled is deprecated and has no effect; the cookies block being present turns cookies on")
	}
}

type Cookies struct {
	Enabled *bool `mapstructure:"enabled"` // Deprecated: no-op, upstream turns cookies on whenever the block is present.
}

func (c *Cookies) Convert() configoptional.Optional[otelconfighttp.CookiesConfig] {
	if c == nil {
		return configoptional.None[otelconfighttp.CookiesConfig]()
	}

	return configoptional.Some(otelconfighttp.CookiesConfig{})
}

type CompressionParams struct {
	Level int `alloy:"level,attr"`
}

// RequiredFields implements syntax.RequiredFielder.
func (CompressionParams) RequiredFields() []string { return []string{"level"} }

func (c *CompressionParams) Convert() *configcompression.CompressionParams {
	if c == nil {
		return nil
	}

	return &configcompression.CompressionParams{
		Level: configcompression.Level(c.Level),
	}
}
