package tap

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
)

// destinationName is what a destination may be called, as a component name
// may: lowercase letters, digits, dashes and underscores.
var destinationName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// DefaultListenEndpoint is where a pull destination listens by default: on
// loopback only, so only a port-forward, an SSH tunnel or a local client can
// reach it.
const DefaultListenEndpoint = "localhost:4320"

// Destination is a place a session may send to. It is defined in the
// collector's configuration, never in the session file, so that whoever can
// write the session file can choose among destinations, but not add one.
//
// A destination is either push, with the settings of an OTLP/HTTP client, or
// pull, with `listen`: the settings of a gRPC server that clients connect to,
// to receive the copy on the same connection.
type Destination struct {
	// Name is the key of the destination in the extension's settings.
	Name string
	// Client are the settings of the OTLP/HTTP client, the same as those of
	// the otlphttp exporter's: endpoint, tls, auth, headers, timeout... Only
	// for a push destination.
	Client confighttp.ClientConfig
	// Listen are the settings of the gRPC server of a pull destination, or nil
	// for a push destination.
	Listen *configgrpc.ServerConfig

	// fingerprint tells two destinations with different settings apart.
	fingerprint string
}

// NewDestination decodes the settings of a destination over the defaults of the
// otlphttp exporter, and rejects keys it doesn't know.
func NewDestination(name string, settings map[string]any) (Destination, error) {
	if !destinationName.MatchString(name) {
		return Destination{}, fmt.Errorf("the destination name %q is not valid: use lowercase letters, digits, dashes and underscores", name)
	}
	if listen, ok := settings["listen"]; ok {
		return newPullDestination(name, settings, listen)
	}
	// confighttp.ClientConfig ignores keys it doesn't know, so a typo such as
	// `tsl:` would silently turn TLS off. Refuse them here.
	if unknown := unknownKeys(settings, clientKeys()); len(unknown) > 0 {
		return Destination{}, fmt.Errorf("destination %q: unknown settings %v, a destination takes the settings of an OTLP/HTTP client: %v", name, unknown, clientKeys())
	}
	defaults := otlphttpexporter.NewFactory().CreateDefaultConfig().(*otlphttpexporter.Config)
	client := defaults.ClientConfig
	if err := confmap.NewFromStringMap(settings).Unmarshal(&client); err != nil {
		return Destination{}, fmt.Errorf("destination %q: %w", name, err)
	}
	if err := confmap.Validate(&client); err != nil {
		return Destination{}, fmt.Errorf("destination %q: %w", name, err)
	}
	if client.Endpoint == "" {
		return Destination{}, fmt.Errorf("destination %q: endpoint is required", name)
	}
	u, err := url.Parse(client.Endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return Destination{}, fmt.Errorf("destination %q: endpoint %q must be an http or https URL with a host", name, client.Endpoint)
	}
	encoded, _ := json.Marshal(settings) // Map keys are sorted. Only hashed, never logged.
	return Destination{Name: name, Client: client, fingerprint: string(encoded)}, nil
}

// newPullDestination decodes the gRPC server settings of a pull destination.
// `listen` is its only key.
func newPullDestination(name string, settings map[string]any, listen any) (Destination, error) {
	if len(settings) > 1 {
		return Destination{}, fmt.Errorf("destination %q: a destination with `listen` takes no other settings: it is a pull destination, which clients connect to", name)
	}
	m, ok := listen.(map[string]any)
	if listen != nil && !ok {
		return Destination{}, fmt.Errorf("destination %q: `listen` must be the settings of a gRPC server, such as endpoint, tls and auth", name)
	}
	known := mapstructureKeys(reflect.TypeFor[configgrpc.ServerConfig]())
	if unknown := unknownKeys(m, known); len(unknown) > 0 {
		return Destination{}, fmt.Errorf("destination %q: unknown `listen` settings %v, `listen` takes the settings of a gRPC server: %v", name, unknown, known)
	}
	server := configgrpc.NewDefaultServerConfig()
	server.NetAddr.Endpoint = DefaultListenEndpoint
	if err := confmap.NewFromStringMap(m).Unmarshal(&server); err != nil {
		return Destination{}, fmt.Errorf("destination %q: %w", name, err)
	}
	if err := confmap.Validate(&server); err != nil {
		return Destination{}, fmt.Errorf("destination %q: %w", name, err)
	}
	if server.NetAddr.Endpoint == "" {
		return Destination{}, fmt.Errorf("destination %q: listen.endpoint is required", name)
	}
	encoded, _ := json.Marshal(settings) // Map keys are sorted. Only hashed, never logged.
	return Destination{Name: name, Listen: &server, fingerprint: string(encoded)}, nil
}

// IsPull reports whether clients connect to the destination to pull the copy.
func (d Destination) IsPull() bool { return d.Listen != nil }

// Endpoint is the address the destination sends to, or listens on.
func (d Destination) Endpoint() string {
	if d.Listen != nil {
		return d.Listen.NetAddr.Endpoint
	}
	return d.Client.Endpoint
}

// clientKeys are the top-level settings of an OTLP/HTTP client, from the
// mapstructure tags of confighttp.ClientConfig.
func clientKeys() []string {
	return mapstructureKeys(reflect.TypeFor[confighttp.ClientConfig]())
}

// mapstructureKeys are the top-level settings of a configuration struct, from
// its mapstructure tags, including those of the structs it squashes.
func mapstructureKeys(t reflect.Type) []string {
	var keys []string
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("mapstructure"), ",")
		switch {
		case name == "" && strings.Contains(opts, "squash"):
			keys = append(keys, mapstructureKeys(f.Type)...)
		case name != "" && name != "-":
			keys = append(keys, name)
		}
	}
	slices.Sort(keys)
	return keys
}

func unknownKeys(settings map[string]any, known []string) []string {
	var unknown []string
	for key := range settings {
		if !slices.Contains(known, key) {
			unknown = append(unknown, key)
		}
	}
	slices.Sort(unknown)
	return unknown
}
