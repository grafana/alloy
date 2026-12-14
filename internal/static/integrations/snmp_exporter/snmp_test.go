package snmp_exporter

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	snmp_config "github.com/prometheus/snmp_exporter/config"
	"github.com/stretchr/testify/require"
)

func TestHandlerRejectsEmptyDefinitions(t *testing.T) {
	tests := []struct {
		name         string
		cfg          *snmp_config.Config
		expectedBody string
	}{
		{
			name: "empty module",
			cfg: &snmp_config.Config{
				Modules: map[string]*snmp_config.Module{"if_mib": nil},
				Auths:   map[string]*snmp_config.Auth{"public_v2": {Community: "public", Version: 2}},
			},
			expectedBody: "Unknown module 'if_mib'",
		},
		{
			name: "empty auth",
			cfg: &snmp_config.Config{
				Modules: map[string]*snmp_config.Module{"if_mib": {Walk: []string{"1.3.6.1.2.1.2"}}},
				Auths:   map[string]*snmp_config.Auth{"public_v2": nil},
			},
			expectedBody: "Unknown auth 'public_v2'",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/metrics?target=localhost", nil)
			rec := httptest.NewRecorder()

			Handler(rec, req, slog.New(slog.DiscardHandler), tt.cfg, nil, nil, 1)

			require.Equal(t, http.StatusBadRequest, rec.Code)
			require.Contains(t, rec.Body.String(), tt.expectedBody)
		})
	}
}
