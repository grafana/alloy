package bridge_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/otelcol/processor/batch"
	"github.com/grafana/alloy/syntax"
)

func TestDecode_Errors(t *testing.T) {
	tests := []struct {
		name   string
		config string
		err    string
	}{
		{
			name:   "unknown attribute is reported by Alloy with a position",
			config: "not_a_field = 1\noutput {}",
			err:    `1:1: unrecognized attribute name "not_a_field"`,
		},
		{
			name:   "wrong value type is reported by Alloy with a position",
			config: "metadata_keys = 1\noutput {}",
			err:    `1:17: 1 should be array, got number`,
		},
		{
			// Alloy would convert a number to a string, but upstream doesn't. The
			// error comes from confmap, so it has a key path but no position.
			name:   "upstream decoding is stricter than Alloy",
			config: "metadata_keys = [1]\noutput {}",
			err:    `'metadata_keys[0]' expected type 'string', got unconvertible type 'int'`,
		},
		{
			// Upstream validation is stricter than Alloy's old hand-written version.
			name:   "upstream validation",
			config: "metadata_keys = [\"tenant\", \"TENANT\"]\noutput {}",
			err:    `duplicate entry in metadata_keys: "tenant" (case-insensitive)`,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var args batch.Arguments
			err := syntax.Unmarshal([]byte(tc.config), &args)
			require.ErrorContains(t, err, tc.err)
		})
	}
}
