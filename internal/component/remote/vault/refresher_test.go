package vault

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/grafana/dskit/backoff"
	vault "github.com/hashicorp/vault/api"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/alloy/syntax/alloytypes"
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

// Test_Update_ServerChange checks that remote.vault never sends a request of
// the new configuration to the old server, and that it recovers when the first
// read from the new server fails.
func Test_Update_ServerChange(t *testing.T) {
	var oldServerGotNewPath atomic.Bool
	oldServer := newVaultServer(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/new") {
			oldServerGotNewPath.Store(true)
		}
		writeKVv2(w, "old")
	})

	var reads atomic.Int32
	newServer := newVaultServer(t, func(w http.ResponseWriter, r *http.Request) {
		if reads.Inc() == 1 {
			http.Error(w, "{}", http.StatusForbidden)
			return
		}
		writeKVv2(w, "new")
	})

	args := func(server, key string, reread time.Duration) Arguments {
		var args Arguments
		require.NoError(t, syntax.Unmarshal(fmt.Appendf(nil, `
			server           = "%s"
			path             = "secret"
			key              = "%s"
			reread_frequency = "%s"

			auth.custom {
				path = "auth/fake/login"
				data = {}
			}
		`, server, key, reread), &args))
		return args
	}

	var latest atomic.Value
	c, err := New(component.Options{
		ID:            "remote.vault.test",
		Logger:        util.TestLogger(t),
		Registerer:    prometheus.NewRegistry(),
		OnStateChange: func(e component.Exports) { latest.Store(e) },
	}, args(oldServer.URL, "old", 5*time.Millisecond))
	require.NoError(t, err)
	componenttest.RunInBackground(t, c.Run)

	// Rereading is disabled so that it can't hide a read which isn't retried.
	require.NoError(t, c.Update(args(newServer.URL, "new", 0)))
	require.False(t, oldServerGotNewPath.Load(), "new path was read from the old server")

	want := Exports{Data: map[string]alloytypes.Secret{"value": "new"}}
	require.Eventually(t, func() bool {
		return reflect.DeepEqual(want, latest.Load()) && c.CurrentHealth().Health == component.HealthTypeHealthy
	}, 10*time.Second, 20*time.Millisecond, "secret of the new server was not exported")
}

func writeKVv2(w http.ResponseWriter, value string) {
	fmt.Fprintf(w, `{"data": {"data": {"value": %q}, "metadata": {"version": 1}}}`, value)
}

// newVaultServer returns a fake Vault server on which logging in takes long
// enough for rereads to happen at the same time.
func newVaultServer(t *testing.T, read http.HandlerFunc) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("PUT /v1/auth/fake/login", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		fmt.Fprint(w, `{"auth": {"client_token": "t", "lease_duration": 3600}}`)
	})
	mux.HandleFunc("GET /v1/secret/data/", read)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}
