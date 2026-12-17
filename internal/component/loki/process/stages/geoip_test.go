package stages

import (
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

/*
NOTE:
database schema: https://github.com/maxmind/MaxMind-DB/tree/main/source-data
Script used to build the minimal binaries: https://github.com/vimt/MaxMind-DB-Writer-python
*/
func TestGeoIPStage(t *testing.T) {
	var (
		geoipTestIP     = "192.0.2.1"
		geoipTestSource = "dummy"
		geoipTestTime   = time.Now()
	)

	type testCase struct {
		name     string
		cfg      GeoIPConfig
		entries  []Entry
		expected []Entry
	}

	tests := []testCase{
		{
			name: "asn",
			cfg: GeoIPConfig{
				DB:     "testdata/geoip_maxmind_asn.mmdb",
				Source: Source(geoipTestSource),
				DBType: "asn",
			},
			entries: []Entry{
				newEntry(map[string]any{geoipTestSource: geoipTestIP}, model.LabelSet{}, "", geoipTestTime),
			},
			expected: []Entry{
				newEntry(map[string]any{
					geoipTestSource:                        geoipTestIP,
					"geoip_autonomous_system_number":       uint(1337),
					"geoip_autonomous_system_organization": "Just a Test",
				}, model.LabelSet{}, "", geoipTestTime),
			},
		},
		{
			name: "city",
			cfg: GeoIPConfig{
				DB:     "testdata/geoip_maxmind_city.mmdb",
				Source: Source(geoipTestSource),
				DBType: "city",
			},
			entries: []Entry{
				newEntry(map[string]any{geoipTestSource: geoipTestIP}, model.LabelSet{}, "", geoipTestTime),
			},
			expected: []Entry{
				newEntry(map[string]any{
					geoipTestSource:            geoipTestIP,
					"geoip_city_name":          "London",
					"geoip_country_name":       "United Kingdom",
					"geoip_country_code":       "GB",
					"geoip_continent_name":     "Europe",
					"geoip_continent_code":     "EU",
					"geoip_postal_code":        "OX1",
					"geoip_timezone":           "Europe/London",
					"geoip_location_latitude":  51.514198303222656,
					"geoip_location_longitude": -0.09309999644756317,
					"geoip_subdivision_name":   "England",
					"geoip_subdivision_code":   "ENG",
				}, model.LabelSet{}, "", geoipTestTime),
			},
		},
		{
			name: "country",
			cfg: GeoIPConfig{
				DB:     "testdata/geoip_maxmind_country.mmdb",
				Source: Source(geoipTestSource),
				DBType: "country",
			},
			entries: []Entry{
				newEntry(map[string]any{geoipTestSource: geoipTestIP}, model.LabelSet{}, "", geoipTestTime),
			},
			expected: []Entry{
				newEntry(map[string]any{
					geoipTestSource:        geoipTestIP,
					"geoip_country_name":   "United Kingdom",
					"geoip_country_code":   "GB",
					"geoip_continent_name": "Europe",
					"geoip_continent_code": "EU",
				}, model.LabelSet{}, "", geoipTestTime),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			runPipelineTest(t, []StageConfig{{GeoIPConfig: &tt.cfg}}, tt.entries, tt.expected)
		})
	}
}

func TestValidateGeoIPConfig(t *testing.T) {
	t.Parallel()

	type testCase struct {
		name      string
		config    string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "valid asn",
			config: `
			db      = "test"
			source  = "ip"
			db_type = "asn"
			`,
		},
		{
			name: "valid city",
			config: `
			db      = "test"
			source  = "ip"
			db_type = "city"
			`,
		},
		{
			name: "valid country",
			config: `
			db      = "test"
			source  = "ip"
			db_type = "country"
			`,
		},
		{
			name: "valid custom lookups",
			config: `
			db             = "test"
			source         = "ip"
			custom_lookups = { "field" = "lookup", "other" = "" }
			`,
		},
		{
			name: "valid db_type and custom lookups",
			config: `
			db             = "test"
			source         = "ip"
			db_type        = "city"
			custom_lookups = { "field" = "lookup" }
			`,
		},
		{
			name: "missing db returns err",
			config: `
			source  = "ip"
			db_type = "city"
			`,
			expectErr: true,
		},
		{
			name: "empty db returns err",
			config: `
			db      = ""
			source  = "ip"
			db_type = "city"
			`,
			expectErr: true,
		},
		{
			name: "missing source returns err",
			config: `
			db      = "test"
			db_type = "city"
			`,
			expectErr: true,
		},
		{
			name: "empty source returns err",
			config: `
			db      = "test"
			source  = ""
			db_type = "city"
			`,
			expectErr: true,
		},
		{
			name: "missing db_type and custom lookups returns err",
			config: `
			db     = "test"
			source = "ip"
			`,
			expectErr: true,
		},
		{
			name: "empty custom lookups returns err",
			config: `
			db             = "test"
			source         = "ip"
			custom_lookups = {}
			`,
			expectErr: true,
		},
		{
			name: "unknown db_type returns err",
			config: `
			db      = "test"
			source  = "ip"
			db_type = "fake"
			`,
			expectErr: true,
		},
		{
			name: "invalid custom lookup returns err",
			config: `
			db             = "test"
			source         = "ip"
			custom_lookups = { "field" = ".-badlookup" }
			`,
			expectErr: true,
		},
		{
			name: "invalid custom lookup from key returns err",
			config: `
			db             = "test"
			source         = "ip"
			custom_lookups = { ".-badlookup" = "" }
			`,
			expectErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var cfg GeoIPConfig
			err := syntax.Unmarshal([]byte(tt.config), &cfg)

			if tt.expectErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
		})
	}
}
