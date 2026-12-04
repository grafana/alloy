package write

import (
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/config"
	"github.com/grafana/alloy/internal/component/common/loki/wal"
	"github.com/grafana/alloy/syntax/syntaxtest"
)

func TestUnmarshalAlloy(t *testing.T) {
	// endpoint returns the default endpoint with url set, changed by set.
	endpoint := func(url string, set func(*EndpointArguments)) EndpointArguments {
		e := GetDefaultEndpointArguments()
		e.URL = url
		if set != nil {
			set(&e)
		}
		return e
	}
	defaultWAL := WalArguments{
		Enabled:          false,
		MaxSegmentAge:    wal.DefaultMaxSegmentAge,
		MinReadFrequency: wal.DefaultWatchConfig.MinReadFrequency,
		MaxReadFrequency: wal.DefaultWatchConfig.MaxReadFrequency,
		DrainTimeout:     wal.DefaultWatchConfig.DrainTimeout,
	}

	syntaxtest.TestDecode(t, []syntaxtest.Case[Arguments]{
		{
			Name: "every setting",
			Config: `
				endpoint {
					name                = "a"
					url                 = "http://loki:3100/loki/api/v1/push"
					batch_wait          = "2s"
					batch_size          = "2MiB"
					remote_timeout      = "20s"
					headers             = { "X-Scope-OrgID" = "t" }
					min_backoff_period  = "1s"
					max_backoff_period  = "1m"
					max_backoff_retries = 3
					tenant_id           = "tenant"
					retry_on_http_429   = false
					bearer_token        = "token"

					queue_config {
						capacity          = "20MiB"
						min_shards        = 2
						drain_timeout     = "30s"
						block_on_overflow = false
					}
				}
				external_labels = { "cluster" = "c" }
				max_streams     = 100

				wal {
					enabled            = true
					max_segment_age    = "10m"
					min_read_frequency = "11ms"
					max_read_frequency = "1s"
					drain_timeout      = "5m"
				}
			`,
			Expected: Arguments{
				Endpoints: []EndpointArguments{endpoint("http://loki:3100/loki/api/v1/push", func(e *EndpointArguments) {
					e.Name = "a"
					e.BatchWait = 2 * time.Second
					e.BatchSize = 2 * units.MiB
					e.RemoteTimeout = 20 * time.Second
					e.Headers = map[string]string{"X-Scope-OrgID": "t"}
					e.MinBackoff = time.Second
					e.MaxBackoff = time.Minute
					e.MaxBackoffRetries = 3
					e.TenantID = "tenant"
					e.RetryOnHTTP429 = false
					e.HTTPClientConfig.Authorization = &config.Authorization{Type: "Bearer", Credentials: "token"}
					e.QueueConfig = QueueConfigArguments{
						Capacity:        20 * units.MiB,
						MinShards:       2,
						DrainTimeout:    30 * time.Second,
						BlockOnOverflow: false,
					}
				})},
				ExternalLabels: map[string]string{"cluster": "c"},
				MaxStreams:     100,
				WAL: WalArguments{
					Enabled:          true,
					MaxSegmentAge:    10 * time.Minute,
					MinReadFrequency: 11 * time.Millisecond,
					MaxReadFrequency: time.Second,
					DrainTimeout:     5 * time.Minute,
				},
			},
		},
		{
			Name: "single endpoint",
			Config: `
				endpoint {
					name           = "test-url"
					url            = "http://0.0.0.0:11111/loki/api/v1/push"
					remote_timeout = "100ms"
				}
			`,
			Expected: Arguments{
				Endpoints: []EndpointArguments{endpoint("http://0.0.0.0:11111/loki/api/v1/push", func(e *EndpointArguments) {
					e.Name = "test-url"
					e.RemoteTimeout = 100 * time.Millisecond
				})},
			},
		},
		{
			Name: "wal disabled by default",
			Config: `
				endpoint {
					url = "http://localhost:3100/loki/api/v1/push"
				}
				wal {}
			`,
			Expected: Arguments{
				Endpoints: []EndpointArguments{endpoint("http://localhost:3100/loki/api/v1/push", nil)},
				WAL:       defaultWAL,
			},
		},
		{
			Name: "wal enabled with defaults",
			Config: `
				endpoint {
					url = "http://localhost:3100/loki/api/v1/push"
				}
				wal {
					enabled = true
				}
			`,
			Expected: Arguments{
				Endpoints: []EndpointArguments{endpoint("http://localhost:3100/loki/api/v1/push", nil)},
				WAL: func() WalArguments {
					w := defaultWAL
					w.Enabled = true
					return w
				}(),
			},
		},
		{
			Name:   "empty config",
			Config: "",
			Error:  "at least one endpoint must be configured",
		},
		{
			Name:   "missing url",
			Config: `endpoint { name = "a" }`,
			Error:  `missing required attribute "url"`,
		},
		{
			Name: "duplicate endpoint names",
			Config: `
				endpoint {
					name = "test"
					url  = "http://localhost:3100/loki/api/v1/push"
				}
				endpoint {
					name = "test"
					url  = "http://localhost:3200/loki/api/v1/push"
				}
			`,
			Error: `duplicate endpoint name "test"`,
		},
		{
			Name: "multiple auth methods",
			Config: `
				endpoint {
					url               = "http://localhost:3100/loki/api/v1/push"
					bearer_token      = "token"
					bearer_token_file = "/path/to/file.token"
				}
			`,
			Error: "at most one of basic_auth, authorization, oauth2, bearer_token & bearer_token_file must be configured",
		},
		{
			Name: "wal min read frequency higher than max",
			Config: `
				endpoint {
					url = "http://localhost:3100/loki/api/v1/push"
				}
				wal {
					enabled            = true
					min_read_frequency = "1h"
					max_read_frequency = "1m"
				}
			`,
			Error: "WAL min read frequency should be lower than max read frequency",
		},
	},
		// Tested in the common/config package.
		syntaxtest.IgnoreType[config.HTTPClientConfig](),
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
