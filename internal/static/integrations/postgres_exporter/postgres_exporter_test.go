package postgres_exporter

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	config_util "github.com/prometheus/common/config"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v2"

	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util/postgresdsn"
)

func Test_InstanceKey_Errors(t *testing.T) {
	tests := []struct {
		name string
		dsn  string
		err  error
		// secrets are the password and the fragments of it that the URL
		// parser or lib/pq would quote in their own errors.
		secrets []string
	}{
		{
			name:    "unsupported scheme",
			dsn:     "mysql://app:s3cret@db.example.com/orders",
			err:     postgresdsn.ErrInvalidScheme,
			secrets: []string{"s3cret"},
		},
		{
			name:    "invalid percent-escape in the password",
			dsn:     "postgres://app:s3cr%t@db.example.com:5432/orders",
			err:     postgresdsn.ErrInvalidURL,
			secrets: []string{"s3cr%t", "%t"},
		},
		{
			name:    "encoded space in the password",
			dsn:     "postgres://app:s3%20cr3t@db.example.com/orders",
			err:     postgresdsn.ErrSpaceInValue,
			secrets: []string{"s3 cr3t", "s3%20cr3t", "cr3t"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Config{DataSourceNames: []config_util.Secret{config_util.Secret(tc.dsn)}}

			_, err := cfg.InstanceKey("")
			require.ErrorIs(t, err, tc.err)
			require.ErrorContains(t, err, "cannot parse DSN")
			require.NotContains(t, err.Error(), tc.dsn)
			for _, secret := range tc.secrets {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func Test_New_ChecksEveryDataSourceName(t *testing.T) {
	const validDSN = "postgres://app:s3cret@db.example.com/orders"

	tests := []struct {
		name string
		dsns []string
		// err is nil when the integration is expected to be created.
		err     error
		secrets []string
	}{
		{
			name: "URL and key-value connection strings",
			dsns: []string{validDSN, "host=replica.example.com password=s3cret"},
		},
		{
			name:    "invalid percent-escape in the second DSN",
			dsns:    []string{validDSN, "postgres://app:s3cr%t@replica.example.com/orders"},
			err:     postgresdsn.ErrInvalidURL,
			secrets: []string{"s3cr%t", "%t"},
		},
		{
			name:    "encoded space in the second DSN",
			dsns:    []string{validDSN, "postgres://app:s3%20cr3t@replica.example.com/orders"},
			err:     postgresdsn.ErrSpaceInValue,
			secrets: []string{"s3 cr3t", "s3%20cr3t", "cr3t"},
		},
		{
			name:    "leading space before the second DSN",
			dsns:    []string{validDSN, " postgres://app:s3cret@replica.example.com/orders"},
			err:     errInvalidDSN,
			secrets: []string{"s3cret"},
		},
		{
			name:    "missing scheme in the second DSN",
			dsns:    []string{validDSN, "app:s3cret@replica.example.com/orders"},
			err:     errInvalidDSN,
			secrets: []string{"s3cret"},
		},
		{
			name:    "space in a key-value password in the second DSN",
			dsns:    []string{validDSN, "host=replica.example.com password='s3 cr3t'"},
			err:     errInvalidDSN,
			secrets: []string{"s3 cr3t", "cr3t"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := &Config{DisableDefaultMetrics: true}
			for _, dsn := range tc.dsns {
				cfg.DataSourceNames = append(cfg.DataSourceNames, config_util.Secret(dsn))
			}

			integration, err := New(slog.New(slog.DiscardHandler), cfg)
			if tc.err == nil {
				require.NoError(t, err)
				require.NotNil(t, integration)
				return
			}
			require.ErrorIs(t, err, tc.err)
			require.ErrorContains(t, err, "cannot parse DSN 2")
			for _, secret := range append(tc.secrets, tc.dsns[1]) {
				require.NotContains(t, err.Error(), secret)
			}
		})
	}
}

func Test_getDataSourceNames(t *testing.T) {
	tt := []struct {
		name   string
		config string
		env    string
		expect []string
	}{
		{
			name:   "env",
			config: "{}",
			env:    "foo",
			expect: []string{"foo"},
		},
		{
			name:   "multi-env",
			config: "{}",
			env:    "foo,bar",
			expect: []string{"foo", "bar"},
		},
		{
			name: "config",
			config: `{
        "data_source_names": [
          "foo"
        ]
      }`,
			env:    "",
			expect: []string{"foo"},
		},
		{
			name: "config and env",
			config: `{
        "data_source_names": [
          "foo"
        ]
      }`,
			env:    "bar",
			expect: []string{"foo"},
		},
	}

	for _, tc := range tt {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("POSTGRES_EXPORTER_DATA_SOURCE_NAME", tc.env)

			var cfg Config
			err := yaml.Unmarshal([]byte(tc.config), &cfg)
			require.NoError(t, err)

			res, err := cfg.getDataSourceNames()
			require.NoError(t, err)
			require.Equal(t, tc.expect, res)
		})
	}
}

func TestNewWithNoSelectedCollectors(t *testing.T) {
	cfg := &Config{
		DataSourceNames:       []config_util.Secret{"postgresql://localhost/app"},
		DisableDefaultMetrics: true, DisableSettingsMetrics: true,
	}
	integration, err := New(logging.NewSlogNop(), cfg)
	require.NoError(t, err)
	// An empty resolved list must not be sent to upstream: it means "all defaults" there.
	_, err = integration.MetricsHandler()
	require.NoError(t, err)
}

func TestCollectorNameAlias(t *testing.T) {
	for _, tt := range []struct {
		name  string
		names []string
		want  []string
		warn  bool
	}{
		{name: "deprecated name", names: []string{"replication_slot"}, want: []string{"replication_slots"}, warn: true},
		{name: "canonical name", names: []string{"replication_slots"}, want: []string{"replication_slots"}},
		{name: "alias first", names: []string{"replication_slot", "wal", "replication_slots", "replication_slot"}, want: []string{"replication_slots", "wal"}, warn: true},
		{name: "canonical first", names: []string{"replication_slots", "replication_slot"}, want: []string{"replication_slots"}, warn: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, nil))
			before := append([]string(nil), tt.names...)
			require.Equal(t, tt.want, NormalizeCollectorNames(logger, tt.names))
			require.Equal(t, before, tt.names)
			logs.Reset()
			cfg := &Config{
				DataSourceNames:   []config_util.Secret{"postgresql://localhost/app"},
				EnabledCollectors: tt.names,
			}
			integration, err := New(logger, cfg)
			require.NoError(t, err)
			_, err = integration.MetricsHandler()
			require.NoError(t, err)
			require.Equal(t, before, cfg.EnabledCollectors)
			if tt.warn {
				require.Equal(t, 1, strings.Count(logs.String(), "level=WARN"))
				require.Contains(t, logs.String(), "collector replication_slot is deprecated; use replication_slots in enabled_collectors instead")
			} else {
				require.NotContains(t, logs.String(), "level=WARN")
			}
		})
	}
}

func TestUnknownCollectorStillRejected(t *testing.T) {
	_, err := New(logging.NewSlogNop(), &Config{
		DataSourceNames:   []config_util.Secret{"postgresql://localhost/app"},
		EnabledCollectors: []string{"unknown_collector"},
	})
	require.ErrorContains(t, err, "requested to enable an unknown collector: unknown_collector")
}
