package tap

import (
	"encoding/json"
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"

	"go.opentelemetry.io/collector/config/confighttp"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/exporter/otlphttpexporter"
)

// destinationName is what a destination may be called, as a component name
// may: lowercase letters, digits, dashes and underscores.
var destinationName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Destination is a place a session may send to. It is defined in the
// collector's configuration, never in the session file, so that whoever can
// write the session file can choose among destinations, but not add one.
type Destination struct {
	// Name is the key of the destination in the extension's settings.
	Name string
	// Client are the settings of the OTLP/HTTP client, the same as those of
	// the otlphttp exporter's: endpoint, tls, auth, headers, timeout...
	Client confighttp.ClientConfig

	// fingerprint tells two destinations with different settings apart.
	fingerprint string
}

// NewDestination decodes the settings of a destination over the defaults of the
// otlphttp exporter, and rejects keys it doesn't know.
func NewDestination(name string, settings map[string]any) (Destination, error) {
	if !destinationName.MatchString(name) {
		return Destination{}, fmt.Errorf("the destination name %q is not valid: use lowercase letters, digits, dashes and underscores", name)
	}
	// confighttp.ClientConfig ignores keys it doesn't know, so a typo such as
	// `tsl:` would silently turn TLS off. Refuse them here.
	if unknown := unknownKeys(settings); len(unknown) > 0 {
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

// Endpoint is the address the destination sends to.
func (d Destination) Endpoint() string { return d.Client.Endpoint }

// clientKeys are the top-level settings of an OTLP/HTTP client, from the
// mapstructure tags of confighttp.ClientConfig.
func clientKeys() []string {
	var keys []string
	t := reflect.TypeFor[confighttp.ClientConfig]()
	for i := range t.NumField() {
		tag := t.Field(i).Tag.Get("mapstructure")
		if name, _, _ := strings.Cut(tag, ","); name != "" && name != "-" {
			keys = append(keys, name)
		}
	}
	slices.Sort(keys)
	return keys
}

func unknownKeys(settings map[string]any) []string {
	known := clientKeys()
	var unknown []string
	for key := range settings {
		if !slices.Contains(known, key) {
			unknown = append(unknown, key)
		}
	}
	slices.Sort(unknown)
	return unknown
}
