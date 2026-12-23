package vault

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/grafana/dskit/backoff"
	vault "github.com/hashicorp/vault/api"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/grafana/alloy/internal/component"
)

const tokenManagerInitializeTimeout = time.Minute

// defaultRetryBackoff paces retries after a token could not be renewed or
// retrieved again, for example while Vault is unavailable. MaxRetries is 0 so
// retries continue until they succeed.
var defaultRetryBackoff = backoff.Config{
	MinBackoff: time.Second,
	MaxBackoff: time.Minute,
	MaxRetries: 0,
}

type getTokenFunc func(ctx context.Context, client *vault.Client) (*vault.Secret, error)

// A tokenManager retrieves and manages the lifecycle of tokens. tokenManager,
// when running, will renew tokens before expiry, and will retrieve new tokens
// once expired tokens can no longer be renewed.
type tokenManager struct {
	log           *slog.Logger
	refreshTicker *ticker
	retryBackoff  backoff.Config
	onStateChange chan struct{} // Written to when cli or token changes.
	retryUpdate   chan struct{} // Written to when SetSource couldn't get a token.

	readCounter    prometheus.Counter
	refreshCounter prometheus.Counter

	mut    sync.RWMutex
	cli    *vault.Client
	getter getTokenFunc
	token  *vault.Secret

	healthMut sync.RWMutex
	health    component.Health

	debugMut  sync.RWMutex
	debugInfo secretInfo
}

type tokenManagerOptions struct {
	Log    *slog.Logger
	Getter getTokenFunc

	ReadCounter, RefreshCounter prometheus.Counter

	Client          *vault.Client
	RefreshInterval time.Duration
}

// newTokenManager creates a new, unstarted tokenManager. tokenManager will
// retrieve the initial token from getter.
func newTokenManager(opts tokenManagerOptions) (*tokenManager, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tokenManagerInitializeTimeout)
	defer cancel()

	tm := &tokenManager{
		log:           opts.Log,
		refreshTicker: newTicker(opts.RefreshInterval),
		retryBackoff:  defaultRetryBackoff,
		onStateChange: make(chan struct{}, 1),
		retryUpdate:   make(chan struct{}, 1),

		readCounter:    opts.ReadCounter,
		refreshCounter: opts.RefreshCounter,

		cli:    opts.Client,
		getter: opts.Getter,
	}
	if err := tm.updateToken(ctx); err != nil {
		return nil, fmt.Errorf("failed to get token: %w", err)
	}
	return tm, nil
}

// updateToken attempts to update the token, logging an error if getting the
// token failed.
func (tm *tokenManager) updateToken(ctx context.Context) (err error) {
	defer func() {
		// A canceled update was superseded by another one, which reports its own
		// health.
		if errors.Is(ctx.Err(), context.Canceled) {
			return
		}

		if err != nil {
			tm.updateHealth(component.Health{
				Health:     component.HealthTypeUnhealthy,
				Message:    fmt.Sprintf("failed to retrieve token: %s", err),
				UpdateTime: time.Now(),
			})
		} else {
			tm.updateHealth(component.Health{
				Health:     component.HealthTypeHealthy,
				Message:    "retrieved token",
				UpdateTime: time.Now(),
			})
		}

		tm.updateDebugInfo(time.Now())
	}()

	tm.mut.Lock()
	defer tm.mut.Unlock()

	token, err := tm.getter(ctx, tm.cli)
	if err != nil {
		tm.log.Error("failed to get token", "err", err)
		return err
	}

	tm.readCounter.Inc()

	tm.token = token

	select {
	case tm.onStateChange <- struct{}{}:
	default:
	}

	return nil
}

// updateTokenWithRetry calls updateToken until it succeeds or ctx is canceled.
// Errors are reported through health and debug info by updateToken.
func (tm *tokenManager) updateTokenWithRetry(ctx context.Context) {
	bo := backoff.New(ctx, tm.retryBackoff)
	for bo.Ongoing() {
		if err := tm.updateToken(ctx); err == nil {
			return
		}
		bo.Wait()
	}
}

// Run runs the tokenManager, blocking until the provided context is canceled.
func (tm *tokenManager) Run(ctx context.Context) {
	var cancelLifecycleWatcher context.CancelFunc
	defer func() {
		if cancelLifecycleWatcher != nil {
			cancelLifecycleWatcher()
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return

		case <-tm.refreshTicker.Chan():
			tm.log.Info("refreshing token")
			// Error is handled via setting health and debug info.
			_ = tm.updateToken(ctx)

		case <-tm.retryUpdate:
			if cancelLifecycleWatcher != nil {
				cancelLifecycleWatcher()
			}

			ctx, cancel := context.WithCancel(ctx)
			cancelLifecycleWatcher = cancel

			// A successful update writes to onStateChange.
			go tm.updateTokenWithRetry(ctx)

		case <-tm.onStateChange:
			if cancelLifecycleWatcher != nil {
				cancelLifecycleWatcher()
			}

			ctx, cancel := context.WithCancel(ctx)
			cancelLifecycleWatcher = cancel

			tm.updateLifecycleWatcher(ctx)
		}
	}
}

func (tm *tokenManager) updateHealth(h component.Health) {
	tm.healthMut.Lock()
	defer tm.healthMut.Unlock()

	tm.health = h
}

func (tm *tokenManager) updateDebugInfo(updateTime time.Time) {
	tm.mut.RLock()
	token := tm.token
	tm.mut.RUnlock()

	tm.debugMut.Lock()
	defer tm.debugMut.Unlock()

	tm.debugInfo = getSecretInfo(token, updateTime)
}

func (tm *tokenManager) updateLifecycleWatcher(ctx context.Context) {
	tm.mut.RLock()
	defer tm.mut.RUnlock()

	if !needsLifecycleWatcher(tm.token) {
		return
	}

	lw, err := tm.cli.NewLifetimeWatcher(&vault.LifetimeWatcherInput{
		Secret:        tm.token,
		RenewBehavior: vault.RenewBehaviorIgnoreErrors,
	})
	if err != nil {
		tm.log.Error("failed to create lifetime watcher, lease will not renew automatically", "err", err)
		return
	}

	go lw.Start()

	go func() {
		for {
			select {
			case <-ctx.Done():
				lw.Stop()
				return

			case <-lw.DoneCh():
				if ctx.Err() != nil {
					return
				}
				// The watcher is finished and a new one only starts after a
				// successful update, so a failed update has to be retried here
				// or the token is never retrieved again.
				tm.updateTokenWithRetry(ctx)
				return

			case output := <-lw.RenewCh():
				tm.refreshCounter.Inc()
				tm.log.Debug("token has renewed")
				tm.updateDebugInfo(output.RenewedAt)
			}
		}
	}()
}

// needsLifecycleWatcher determines if a secret needs a lifecycle watcher.
// Secrets only need a lifecycle watcher if they are renewable or have a lease
// duration.
func needsLifecycleWatcher(secret *vault.Secret) bool {
	if secret == nil {
		return false
	}

	if secret.Auth != nil {
		return secret.Auth.Renewable || secret.Auth.LeaseDuration > 0
	}
	return secret.Renewable || secret.LeaseDuration > 0
}

// SetSource updates the client of the tokenManager together with the function
// which uses it to retrieve the token, so that a token is never retrieved with
// the client of one configuration and the arguments of another. This will force
// a new retrieval of the token, which Run retries if it fails.
func (tm *tokenManager) SetSource(cli *vault.Client, getter getTokenFunc) {
	tm.mut.Lock()
	tm.cli = cli
	tm.getter = getter
	tm.mut.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), tokenManagerInitializeTimeout)
	defer cancel()

	// Error is handled via setting health and debug info.
	if err := tm.updateToken(ctx); err != nil {
		select {
		case tm.retryUpdate <- struct{}{}:
		default:
		}
	}
}

// SetRefreshInterval sets a forced refresh interval, separate from automatic
// renewal based on the token lease.
func (tm *tokenManager) SetRefreshInterval(interval time.Duration) {
	tm.refreshTicker.Reset(interval)
}

// CurrentHealth returns the health of the tokenManager.
func (tm *tokenManager) CurrentHealth() component.Health {
	tm.healthMut.RLock()
	defer tm.healthMut.RUnlock()

	return tm.health
}

// DebugInfo returns the current DebugInfo for the tokenManager.
func (tm *tokenManager) DebugInfo() secretInfo {
	tm.debugMut.RLock()
	defer tm.debugMut.RUnlock()

	return tm.debugInfo
}

type secretInfo struct {
	LatestRequestID  string    `alloy:"latest_request_id,attr"`
	LastUpdateTime   time.Time `alloy:"last_update_time,attr"`
	SecretExpireTime time.Time `alloy:"secret_expire_time,attr"`
	Renewable        bool      `alloy:"renewable,attr"`
	Warnings         []string  `alloy:"warnings,attr"`
}

func getSecretInfo(secret *vault.Secret, updateTime time.Time) secretInfo {
	if secret == nil {
		return secretInfo{
			LastUpdateTime: updateTime,
			Warnings:       []string{"no secret necessary for configured auth mechanism"},
		}
	}

	return secretInfo{
		LatestRequestID:  secret.RequestID,
		LastUpdateTime:   updateTime,
		SecretExpireTime: secretExpireTime(secret),
		Renewable:        secret.Renewable,
		Warnings:         secret.Warnings,
	}
}

func secretExpireTime(secret *vault.Secret) time.Time {
	ttl, err := secret.TokenTTL()
	if err != nil || ttl == 0 {
		return time.Time{}
	}

	return time.Now().UTC().Add(ttl)
}
