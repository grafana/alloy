package syntax_test

import (
	"fmt"
	"time"

	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
)

// The examples in this file show how a struct that only has `mapstructure`
// tags, the way OpenTelemetry Collector configuration structs are written,
// maps to Alloy syntax. No `alloy` tags are needed.
//
// The rules mirror the Collector's confmap package:
//
//   - A field that is a struct (or a slice of structs) is a block.
//   - Every other field is an attribute.
//   - All fields are optional. Required settings are enforced by Validate,
//     and defaults are set by SetToDefault, which is how Collector components
//     use Validate and createDefaultConfig.
//   - `,squash` promotes the fields of an embedded struct, and `-` skips a
//     field.

type exampleHeader struct {
	Key   string `mapstructure:"key"`
	Value string `mapstructure:"value"`
}

type exampleRetry struct {
	Enabled         bool          `mapstructure:"enabled"`
	InitialInterval time.Duration `mapstructure:"initial_interval"`
}

type exampleClient struct {
	Timeout time.Duration `mapstructure:"timeout"`
}

type exampleExporter struct {
	exampleClient `mapstructure:",squash"` // timeout appears at the top level.

	Endpoint string                    `mapstructure:"endpoint"`
	Retry    exampleRetry              `mapstructure:"retry_on_failure"` // A block.
	Headers  []exampleHeader           `mapstructure:"header"`           // A repeated block.
	Token    alloytypes.OptionalSecret `mapstructure:"token"`            // A capsule: an attribute.

	internal int `mapstructure:"-"`
}

// SetToDefault is the equivalent of the Collector's createDefaultConfig.
func (e *exampleExporter) SetToDefault() {
	*e = exampleExporter{
		exampleClient: exampleClient{Timeout: 5 * time.Second},
		Retry:         exampleRetry{Enabled: true, InitialInterval: 5 * time.Second},
	}
}

// Validate is the equivalent of the Collector's Config.Validate, and is where
// required settings are checked.
func (e *exampleExporter) Validate() error {
	if e.Endpoint == "" {
		return fmt.Errorf("endpoint must be set")
	}
	return nil
}

func ExampleUnmarshal_mapstructure() {
	var cfg exampleExporter
	err := syntax.Unmarshal([]byte(`
		endpoint = "example.com:4317"

		retry_on_failure {
			initial_interval = "1s"
		}

		header {
			key   = "a"
			value = "1"
		}
		header {
			key   = "b"
			value = "2"
		}
	`), &cfg)
	if err != nil {
		panic(err)
	}

	fmt.Println("endpoint:", cfg.Endpoint)
	fmt.Println("timeout (default):", cfg.Timeout)
	fmt.Println("retry enabled (default):", cfg.Retry.Enabled)
	fmt.Println("retry interval (set):", cfg.Retry.InitialInterval)
	fmt.Println("headers:", len(cfg.Headers))

	// Output:
	// endpoint: example.com:4317
	// timeout (default): 5s
	// retry enabled (default): true
	// retry interval (set): 1s
	// headers: 2
}

func ExampleUnmarshal_mapstructureRequired() {
	var cfg exampleExporter
	err := syntax.Unmarshal([]byte(`timeout = "1s"`), &cfg)
	fmt.Println(err)

	// Output:
	// endpoint must be set
}

// A BlockMap holds only the settings that were written, in the shape the
// Collector gets from YAML. Bridged components decode it with confmap, so
// upstream code that checks which settings are set, such as an Unmarshal method
// that calls conf.IsSet, sees what the user wrote.
//
// A struct can't do that. Leaving retry_on_failure.enabled out and setting it
// to its default, true, give the same struct, but different BlockMaps. The
// equivalent YAML would be:
//
//	endpoint: example.com:4317
//	retry_on_failure: {}
//
// and:
//
//	endpoint: example.com:4317
//	retry_on_failure:
//	  enabled: true
func ExampleBlockMap() {
	configs := []string{
		`
		endpoint = "example.com:4317"
		retry_on_failure { }
		`,
		`
		endpoint = "example.com:4317"
		retry_on_failure {
			enabled = true
		}
		`,
	}

	for _, config := range configs {
		var cfg exampleExporter
		if err := syntax.Unmarshal([]byte(config), &cfg); err != nil {
			panic(err)
		}
		var written syntax.BlockMap
		if err := syntax.Unmarshal([]byte(config), &written); err != nil {
			panic(err)
		}
		fmt.Println("struct enabled:", cfg.Retry.Enabled, "| BlockMap:", written)
	}

	// Output:
	// struct enabled: true | BlockMap: map[endpoint:example.com:4317 retry_on_failure:map[]]
	// struct enabled: true | BlockMap: map[endpoint:example.com:4317 retry_on_failure:map[enabled:true]]
}

// Marshal works in the other direction. This is how a component exports
// values, and how the converters print configuration.
func ExampleMarshal_mapstructure() {
	cfg := exampleExporter{
		exampleClient: exampleClient{Timeout: time.Second},
		Endpoint:      "example.com:4317",
		Token:         alloytypes.OptionalSecret{IsSecret: true, Value: "hunter2"},
		Headers:       []exampleHeader{{Key: "a", Value: "1"}},
	}

	bb, err := syntax.Marshal(cfg)
	if err != nil {
		panic(err)
	}
	fmt.Print(string(bb))

	// Output:
	// timeout  = "1s"
	// endpoint = "example.com:4317"
	//
	// retry_on_failure { }
	//
	// header {
	// 	key   = "a"
	// 	value = "1"
	// }
	// token = (secret)
}
