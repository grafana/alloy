package lightsail

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestValidate(t *testing.T) {
	zeroRefreshInterval := `
	region = "us-east-1"
	refresh_interval = "0s"`

	var args Arguments
	err := syntax.Unmarshal([]byte(zeroRefreshInterval), &args)
	require.ErrorContains(t, err, "refresh_interval must be greater than 0")
}
