package vault

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/grafana/dskit/backoff"
	vault "github.com/hashicorp/vault/api"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/util"
)

// Test_tokenManager_RetriesAfterExpiredLeaseCannotBeReplaced covers a Vault
// outage that outlasts a lease: once the lease expires, every attempt to get a
// new token fails until Vault is back, and the tokenManager must keep trying
// instead of giving up after the first failure.
func Test_tokenManager_RetriesAfterExpiredLeaseCannotBeReplaced(t *testing.T) {
	const failedAttempts = 2

	var calls atomic.Int32
	getter := func(_ context.Context, _ *vault.Client) (*vault.Secret, error) {
		n := calls.Inc()
		if n > 1 && n <= 1+failedAttempts {
			return nil, errors.New("vault unavailable")
		}
		return &vault.Secret{LeaseDuration: 1, Renewable: false}, nil
	}

	cli, err := vault.NewClient(vault.DefaultConfig())
	require.NoError(t, err)

	tm, err := newTokenManager(tokenManagerOptions{
		Log:            util.TestLogger(t),
		Client:         cli,
		Getter:         getter,
		ReadCounter:    prometheus.NewCounter(prometheus.CounterOpts{Name: "reads"}),
		RefreshCounter: prometheus.NewCounter(prometheus.CounterOpts{Name: "refreshes"}),
	})
	require.NoError(t, err)
	tm.retryBackoff = backoff.Config{MinBackoff: 10 * time.Millisecond, MaxBackoff: 50 * time.Millisecond}

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go tm.Run(ctx)

	require.Eventually(t, func() bool {
		return calls.Load() >= 2+failedAttempts &&
			tm.CurrentHealth().Health == component.HealthTypeHealthy
	}, 10*time.Second, 20*time.Millisecond, "token was not retrieved again after Vault came back")
}
