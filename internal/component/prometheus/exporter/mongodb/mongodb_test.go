package mongodb

import (
	"testing"
	"time"

	"github.com/grafana/alloy/internal/static/integrations/mongodb_exporter"
	"github.com/grafana/alloy/syntax"
	"github.com/stretchr/testify/require"
)

func TestAlloyUnmarshal(t *testing.T) {
	type testCase struct {
		name     string
		config   string
		expected Arguments
	}

	tests := []testCase{
		{
			name: "direct connect and discovering mode",
			config: `
				mongodb_uri = "mongodb://127.0.0.1:27017"
				direct_connect = true
				discovering_mode = true
			`,
			expected: Arguments{
				URI:               "mongodb://127.0.0.1:27017",
				CurrentopSlowTime: 1 * time.Minute,
				DirectConnect:     true,
				DiscoveringMode:   true,
				CompatibleMode:    true,
				CollectAll:        true,
				ProfileTimeTS:     30,
			},
		},
		{
			name: "collection and profile arguments",
			config: `
				mongodb_uri = "mongodb://127.0.0.1:27017"
				collstats_colls = ["db1.col1", "db2.col2"]
				collstats_limit = 10
				indexstats_colls = ["db1.col1"]
				global_conn_pool = true
				profile_time_ts = 60
			`,
			expected: Arguments{
				URI:                   "mongodb://127.0.0.1:27017",
				CurrentopSlowTime:     1 * time.Minute,
				CompatibleMode:        true,
				CollectAll:            true,
				CollStatsNamespaces:   []string{"db1.col1", "db2.col2"},
				CollStatsLimit:        10,
				IndexStatsCollections: []string{"db1.col1"},
				GlobalConnPool:        true,
				ProfileTimeTS:         60,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var args Arguments
			err := syntax.Unmarshal([]byte(tc.config), &args)
			require.NoError(t, err)

			require.Equal(t, tc.expected, args)
		})
	}
}

func TestConvert(t *testing.T) {
	type testCase struct {
		name     string
		config   string
		expected mongodb_exporter.Config
	}

	tests := []testCase{
		{
			name: "direct connect and discovering mode",
			config: `
				mongodb_uri = "mongodb://127.0.0.1:27017"
				direct_connect = true
				discovering_mode = true
			`,
			expected: mongodb_exporter.Config{
				URI:               "mongodb://127.0.0.1:27017",
				CurrentopSlowTime: 1 * time.Minute,
				DirectConnect:     true,
				DiscoveringMode:   true,
				CompatibleMode:    true,
				CollectAll:        true,
				ProfileTimeTS:     30,
			},
		},
		{
			name: "collection and profile arguments",
			config: `
				mongodb_uri = "mongodb://127.0.0.1:27017"
				collstats_colls = ["db1.col1", "db2.col2"]
				collstats_limit = 10
				indexstats_colls = ["db1.col1"]
				global_conn_pool = true
				profile_time_ts = 60
			`,
			expected: mongodb_exporter.Config{
				URI:                   "mongodb://127.0.0.1:27017",
				CurrentopSlowTime:     1 * time.Minute,
				CompatibleMode:        true,
				CollectAll:            true,
				CollStatsNamespaces:   []string{"db1.col1", "db2.col2"},
				CollStatsLimit:        10,
				IndexStatsCollections: []string{"db1.col1"},
				GlobalConnPool:        true,
				ProfileTimeTS:         60,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var args Arguments
			err := syntax.Unmarshal([]byte(tc.config), &args)
			require.NoError(t, err)

			res := args.Convert()

			require.Equal(t, tc.expected, *res)
		})
	}
}
