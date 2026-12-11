package node_exporter

import (
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/util"
)

func TestValidateRegexps(t *testing.T) {
	tests := []struct {
		name     string
		pattern  string
		anchored bool
		wantErr  bool
	}{
		{name: "empty", pattern: ""},
		{name: "valid", pattern: "^eth[0-9]+$"},
		{name: "invalid", pattern: "(", wantErr: true},
		{name: "valid anchored", pattern: "a|b", anchored: true},
		{name: "invalid anchored", pattern: "(", anchored: true, wantErr: true},
		{name: "unbalanced close anchored", pattern: "a)", anchored: true, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateRegexps([]RegexpField{{Name: "field_x", Pattern: tc.pattern, Anchored: tc.anchored}})
			if tc.wantErr {
				require.ErrorContains(t, err, "field_x")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestConfigValidate(t *testing.T) {
	require.NoError(t, DefaultConfig.Validate())

	cfg := DefaultConfig
	cfg.ArpDeviceInclude = "("
	require.ErrorContains(t, cfg.Validate(), "arp_device_include")
}

// A bad pattern must be returned as an error instead of panicking in the
// collector constructors.
func TestNewInvalidRegexpDoesNotPanic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("New is a no-op on Windows")
	}

	cfg := DefaultConfig
	cfg.ArpDeviceInclude = "("
	require.NotPanics(t, func() {
		_, err := New(util.TestAlloyLogger(t).Slog(), &cfg)
		require.Error(t, err)
	})
}
