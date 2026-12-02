package process

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/syntax"
)

func TestJoinOnlyArguments(t *testing.T) {
	var args Arguments
	require.NoError(t, syntax.Unmarshal(nil, &args))
	require.False(t, args.JoinOnly)
	require.NoError(t, syntax.Unmarshal([]byte("join_only = true"), &args))
	require.True(t, args.JoinOnly)
	require.ErrorContains(t, syntax.Unmarshal([]byte(`join_only = true
discover_config {
	container_id = false
}`), &args), "join_only requires discover_config.container_id")
}
