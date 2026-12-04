package write

import (
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/componenttest/configtest"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

// TestConfig checks the files in testdata, in Alloy syntax and as the OTel
// Engine decodes them.
func TestConfig(t *testing.T) {
	// endpoint is an endpoint with every default, written out. Its HTTP client
	// settings are tested in the common/config package.
	endpoint := EndpointArguments{
		URL:               "http://localhost:3100/loki/api/v1/push",
		BatchWait:         time.Second,
		BatchSize:         units.MiB,
		RemoteTimeout:     10 * time.Second,
		MinBackoff:        500 * time.Millisecond,
		MaxBackoff:        5 * time.Minute,
		MaxBackoffRetries: 10,
		RetryOnHTTP429:    true,
		HTTPClientConfig:  config.CloneDefaultHTTPClientConfig(),
		QueueConfig: QueueConfigArguments{
			Capacity:        10 * units.MiB,
			MinShards:       1,
			DrainTimeout:    15 * time.Second,
			BlockOnOverflow: true,
		},
	}

	everySetting := endpoint
	everySetting.HTTPClientConfig = config.CloneDefaultHTTPClientConfig()
	everySetting.HTTPClientConfig.Authorization = &config.Authorization{Type: "Bearer", Credentials: "token"}
	everySetting.Name = "a"
	everySetting.URL = "http://loki:3100/loki/api/v1/push"
	everySetting.BatchWait = 2 * time.Second
	everySetting.BatchSize = 2 * units.MiB
	everySetting.RemoteTimeout = 20 * time.Second
	everySetting.Headers = map[string]string{"X-Scope-OrgID": "t"}
	everySetting.MinBackoff = time.Second
	everySetting.MaxBackoff = time.Minute
	everySetting.MaxBackoffRetries = 3
	everySetting.TenantID = "tenant"
	everySetting.RetryOnHTTP429 = false
	everySetting.QueueConfig = QueueConfigArguments{
		Capacity:        20 * units.MiB,
		MinShards:       2,
		DrainTimeout:    30 * time.Second,
		BlockOnOverflow: false,
	}

	configtest.Run(t, "testdata", configtest.Native[Arguments]("loki.write"),
		// Without a wal block, the WAL settings are all zero.
		configtest.Expect("defaults", Arguments{Endpoints: []EndpointArguments{endpoint}}),
		configtest.Expect("every_setting", Arguments{
			Endpoints:      []EndpointArguments{everySetting},
			ExternalLabels: map[string]string{"cluster": "c"},
			MaxStreams:     100,
			WAL: WalArguments{
				Enabled:          true,
				MaxSegmentAge:    10 * time.Minute,
				MinReadFrequency: 11 * time.Millisecond,
				MaxReadFrequency: time.Second,
				DrainTimeout:     5 * time.Minute,
			},
		}),
		configtest.Syntax(
			// Tested in the common/config package.
			syntaxtest.IgnoreType[config.HTTPClientConfig](),
		),
	)
}

func TestConvertEndpointConfigsCopiesHeaders(t *testing.T) {
	args := Arguments{Endpoints: []EndpointArguments{{
		URL:     "http://localhost:3100/loki/api/v1/push",
		Headers: map[string]string{"X-Custom": "value"},
	}}}

	cfgs := args.convertEndpointConfigs()
	cfgs[0].Headers["X-Added"] = "added"

	require.Equal(t, map[string]string{"X-Custom": "value"}, args.Endpoints[0].Headers)
}
