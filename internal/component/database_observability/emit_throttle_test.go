package database_observability

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEmissionStateByKey_PruneExpired(t *testing.T) {
	now := time.Now()
	states := EmissionStateByKey[string]{
		"expired": {LastEmittedAt: now.Add(-EmitInterval)},
		"recent":  {LastEmittedAt: now.Add(-EmitInterval / 2)},
	}

	states.PruneExpired(now)

	require.NotContains(t, states, "expired")
	require.Contains(t, states, "recent")
}
