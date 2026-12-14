package snmp_exporter

import (
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"

	snmp_config "github.com/prometheus/snmp_exporter/config"
	"github.com/stretchr/testify/require"
)

func TestHandlerWalkParamsDoNotChangeSharedModule(t *testing.T) {
	defaultRetries := 3
	snmpCfg := &snmp_config.Config{
		Auths: map[string]*snmp_config.Auth{"public_v2": {Version: 2}},
		Modules: map[string]*snmp_config.Module{
			"if_mib": {
				Walk: []string{"1.3.6.1.2.1.2"},
				WalkParams: snmp_config.WalkParams{
					MaxRepetitions: 25,
					Retries:        &defaultRetries,
					Timeout:        5 * time.Second,
				},
			},
		},
	}
	want := snmpCfg.Modules["if_mib"].WalkParams

	zeroRetries := 0
	walkParams := map[string]snmp_config.WalkParams{
		"fast": {MaxRepetitions: 2, Retries: &zeroRetries, Timeout: 10 * time.Millisecond},
	}

	// Nothing listens on the target, so the scrape fails fast with the short timeout.
	req := httptest.NewRequest("GET", "/metrics?target=127.0.0.1:1&module=if_mib&walk_params=fast", nil)
	Handler(httptest.NewRecorder(), req, slog.New(slog.DiscardHandler), snmpCfg, nil, walkParams, 1)

	require.Equal(t, want, snmpCfg.Modules["if_mib"].WalkParams)
}
