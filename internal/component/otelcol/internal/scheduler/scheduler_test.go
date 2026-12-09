package scheduler_test

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"go.uber.org/atomic"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	otelcomponent "go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/pdata/ptrace"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol/internal/fakeconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/lazyconsumer"
	"github.com/grafana/alloy/internal/component/otelcol/internal/scheduler"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/util"
)

func TestScheduler(t *testing.T) {
	t.Run("Scheduled components get started", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		// Run our scheduler in the background.
		go func() {
			err := cs.Run(componenttest.TestContext(t))
			require.NoError(t, err)
		}()

		// Schedule our component, which should notify the started trigger once it is
		// running.
		component, started, _ := newTriggerComponent()
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, component)
		require.NoError(t, started.Wait(5*time.Second), "component did not start")
	})

	t.Run("Unscheduled components get stopped", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		// Run our scheduler in the background.
		go func() {
			err := cs.Run(componenttest.TestContext(t))
			require.NoError(t, err)
		}()

		// Schedule our component, which should notify the started and stopped
		// trigger once it starts and stops respectively.
		component, started, stopped := newTriggerComponent()
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, component)

		// Wait for the component to start, and then unschedule all components, which
		// should cause our running component to terminate.
		require.NoError(t, started.Wait(5*time.Second), "component did not start")
		cs.Schedule(t.Context(), func() {}, func(error) {}, h)
		require.NoError(t, stopped.Wait(5*time.Second), "component did not shutdown")
	})

	t.Run("Pause callbacks are called", func(t *testing.T) {
		var (
			pauseCalls  = &atomic.Int32{}
			resumeCalls = &atomic.Int32{}
			l           = util.TestAlloyLogger(t)
			cs          = scheduler.NewWithPauseCallbacks(
				l.Slog(),
				func(context.Context) {
					pauseCalls.Inc()
				},
				func() { resumeCalls.Inc() },
			)
			h = scheduler.NewHost()
		)
		ctx, cancel := context.WithCancel(t.Context())

		// Run our scheduler in the background.
		go func() {
			err := cs.Run(ctx)
			require.NoError(t, err)
		}()

		toInt := func(a *atomic.Int32) int { return int(a.Load()) }

		// Schedule our component, which should notify the started and stopped
		// trigger once it starts and stops respectively.
		component, started, stopped := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, h, component)

		require.EventuallyWithT(t, func(t *assert.CollectT) {
			assert.Equal(t, 1, toInt(pauseCalls), "pause callbacks should be called on schedule")
			assert.Equal(t, 1, toInt(resumeCalls), "resume callback should be called on schedule")
		}, 5*time.Second, 10*time.Millisecond, "pause/resume callbacks not called correctly")

		// Wait for the component to start, and then unschedule all components, which
		// should cause our running component to terminate.
		require.NoError(t, started.Wait(5*time.Second), "component did not start")
		cs.Schedule(ctx, func() {}, func(error) {}, h)

		require.EventuallyWithT(t, func(t *assert.CollectT) {
			assert.Equal(t, 2, toInt(pauseCalls), "pause callback should be called on second schedule")
			assert.Equal(t, 2, toInt(resumeCalls), "resume callback should be called on second schedule")
		}, 5*time.Second, 10*time.Millisecond, "pause/resume callbacks not called correctly")

		require.NoError(t, stopped.Wait(5*time.Second), "component did not shutdown")

		// Stop the scheduler
		cancel()

		require.EventuallyWithT(t, func(t *assert.CollectT) {
			assert.Equal(t, 3, toInt(pauseCalls), "pause callback should be called on shutdown")
			assert.Equal(t, 2, toInt(resumeCalls), "resume callback should not be called on shutdown")
		}, 5*time.Second, 10*time.Millisecond, "pause/resume callbacks not called correctly")
	})

	t.Run("Running components get stopped on shutdown", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		ctx, cancel := context.WithCancel(componenttest.TestContext(t))
		defer cancel()

		// Run our scheduler in the background.
		go func() {
			err := cs.Run(ctx)
			require.NoError(t, err)
		}()

		// Schedule our component which will notify our trigger when Shutdown gets
		// called.
		component, started, stopped := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, h, component)

		// Wait for the component to start, and then stop our scheduler, which
		// should cause our running component to terminate.
		require.NoError(t, started.Wait(5*time.Second), "component did not start")
		cancel()
		require.NoError(t, stopped.Wait(5*time.Second), "component did not shutdown")
	})
}

// TestScheduler_Async covers the switch to new components. Schedule is called
// from the Update of an Alloy component, so it must not wait for the switch,
// which can wait on the data path. See
// https://github.com/grafana/alloy/issues/7762.
func TestScheduler_Async(t *testing.T) {
	const timeout = 5 * time.Second

	t.Run("Schedule does not wait for a blocked Shutdown", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)
		componenttest.RunInBackground(t, cs.Run)

		release := make(chan struct{})
		old, oldStarted, oldStopped := newBlockingShutdownComponent(release)
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, old)
		require.NoError(t, oldStarted.Wait(timeout), "old component did not start")

		// The old component blocks in Shutdown, as a component does when it
		// flushes data to a downstream component that is paused.
		updated := atomic.NewBool(false)
		next, nextStarted, _ := newTriggerComponent()
		requireReturns(t, timeout, func() {
			cs.Schedule(t.Context(), func() { updated.Store(true) }, func(error) {}, h, next)
		})
		require.NoError(t, oldStopped.Wait(timeout), "old component was not stopped")
		require.False(t, updated.Load(), "consumers changed before the old component stopped")
		require.False(t, triggered(nextStarted), "new component started before the old component stopped")

		// Unblock the old component. The switch then finishes.
		close(release)
		require.NoError(t, nextStarted.Wait(timeout), "new component did not start")
		// The consumers are changed after the new component has started.
		require.Eventually(t, updated.Load, timeout, 10*time.Millisecond, "consumers were not changed")
	})

	t.Run("Only the latest scheduled components are started and replaced ones are shut down", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		// Schedule twice before Run starts. The replaced component blocks in
		// Shutdown, and the second Schedule must not wait for it.
		release := make(chan struct{})
		t.Cleanup(func() { close(release) })
		skipped, skippedStarted, skippedStopped := newBlockingShutdownComponent(release)
		latest, latestStarted, _ := newTriggerComponent()
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, skipped)
		requireReturns(t, timeout, func() { cs.Schedule(t.Context(), func() {}, func(error) {}, h, latest) })
		require.NoError(t, skippedStopped.Wait(timeout), "replaced component was not shut down")

		componenttest.RunInBackground(t, cs.Run)
		require.NoError(t, latestStarted.Wait(timeout), "latest component did not start")
		require.False(t, triggered(skippedStarted), "a replaced set of components was started")
	})

	t.Run("Components scheduled while Run exits are shut down", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		release := make(chan struct{})
		old, oldStarted, oldStopped := newBlockingShutdownComponent(release)
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, old)

		ctx, cancel := context.WithCancel(t.Context())
		runDone := make(chan error, 1)
		go func() { runDone <- cs.Run(ctx) }()
		require.NoError(t, oldStarted.Wait(timeout), "old component did not start")

		// Stop Run. It blocks while it stops the old component.
		cancel()
		require.NoError(t, oldStopped.Wait(timeout), "old component was not stopped")

		// Schedule while Run exits, then let Run exit.
		next, nextStarted, nextStopped := newTriggerComponent()
		requireReturns(t, timeout, func() { cs.Schedule(t.Context(), func() {}, func(error) {}, h, next) })
		close(release)
		select {
		case err := <-runDone:
			require.NoError(t, err)
		case <-time.After(timeout):
			require.FailNow(t, "Run did not exit")
		}
		require.False(t, triggered(nextStarted), "component started after Run exited")
		require.True(t, triggered(nextStopped), "pending component was not shut down")
	})

	t.Run("Run with a canceled context does not start components", func(t *testing.T) {
		var (
			l  = util.TestAlloyLogger(t)
			cs = scheduler.New(l.Slog())
			h  = scheduler.NewHost()
		)

		c, started, stopped := newTriggerComponent()
		cs.Schedule(t.Context(), func() {}, func(error) {}, h, c)

		// select picks at random when both cases are ready, so try many times.
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		for range 50 {
			require.NoError(t, cs.Run(canceled))
		}
		require.False(t, triggered(started), "component started after the context was canceled")
		require.True(t, triggered(stopped), "pending component was not shut down")
	})
}

// triggered reports whether wt has been triggered. Use it to check that
// something has not happened.
func triggered(wt *util.WaitTrigger) bool {
	return wt.Wait(50*time.Millisecond) == nil
}

// requireReturns fails the test if f does not return within timeout.
func requireReturns(t *testing.T, timeout time.Duration, f func()) {
	t.Helper()

	done := make(chan struct{})
	go func() {
		f()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		require.FailNow(t, "call did not return")
	}
}

// newBlockingShutdownComponent returns a component whose Shutdown blocks until
// release is closed.
func newBlockingShutdownComponent(release <-chan struct{}) (component otelcomponent.Component, started, stopped *util.WaitTrigger) {
	started = util.NewWaitTrigger()
	stopped = util.NewWaitTrigger()

	component = &fakeComponent{
		StartFunc: func(_ context.Context, _ otelcomponent.Host) error {
			started.Trigger()
			return nil
		},
		ShutdownFunc: func(_ context.Context) error {
			stopped.Trigger()
			<-release
			return nil
		},
	}

	return
}

// Shutdown while an update waits for calls in flight does not wait for them. The running
// components are stopped, and the update is shut down without being started.
func TestScheduler_StuckPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			logger = util.TestAlloyLogger(t)
			host   = scheduler.NewHost()
			stuck  = &atomic.Bool{}
		)
		cs := scheduler.NewWithPauseCallbacks(
			logger.Slog(),
			func(ctx context.Context) {
				if stuck.Load() {
					<-ctx.Done()
				}
			},
			func() {},
		)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			require.NoError(t, cs.Run(ctx))
		}()

		component1, started1, stopped1 := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, host, component1)
		synctest.Wait()
		require.True(t, triggered(started1), "component did not start")

		// The next pause never finishes, so the update waits for it.
		stuck.Store(true)
		component2, started2, stopped2 := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, host, component2)
		synctest.Wait()
		require.False(t, triggered(started2), "the update should wait for the pause")
		require.False(t, triggered(stopped1), "the running component should not stop")

		cancel()
		time.Sleep(time.Minute)
		synctest.Wait()

		<-runDone
		require.True(t, triggered(stopped1), "the running component was not stopped")
		require.False(t, triggered(started2), "the update should not be applied during shutdown")
		require.True(t, triggered(stopped2), "the update that was never applied was not shut down")
	})
}

// An update that waits for calls in flight makes the component unhealthy after a while, and
// the component is healthy again once the update is applied.
func TestScheduler_SlowPause(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			logger    = util.TestAlloyLogger(t)
			host      = scheduler.NewHost()
			slow      = &atomic.Bool{}
			pauseGate = make(chan struct{})
		)
		cs := scheduler.NewWithPauseCallbacks(
			logger.Slog(),
			func(ctx context.Context) {
				if slow.Load() {
					select {
					case <-pauseGate:
					case <-ctx.Done():
					}
				}
			},
			func() {},
		)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			require.NoError(t, cs.Run(ctx))
		}()

		component1, started1, _ := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, host, component1)
		synctest.Wait()
		require.True(t, triggered(started1), "component did not start")
		require.Equal(t, component.HealthTypeHealthy, cs.CurrentHealth().Health)

		// The next update waits for the pause.
		slow.Store(true)
		component2, started2, _ := newTriggerComponent()
		cs.Schedule(ctx, func() {}, func(error) {}, host, component2)

		time.Sleep(10 * time.Second)
		synctest.Wait()
		require.Equal(t, component.HealthTypeHealthy, cs.CurrentHealth().Health, "a short wait should not be reported")

		time.Sleep(time.Minute)
		synctest.Wait()
		health := cs.CurrentHealth()
		require.Equal(t, component.HealthTypeUnhealthy, health.Health)
		require.Contains(t, health.Message, "config update pending")
		require.False(t, triggered(started2), "the update should wait for the pause")

		close(pauseGate)
		synctest.Wait()
		require.True(t, triggered(started2), "the update was not applied")
		require.Equal(t, component.HealthTypeHealthy, cs.CurrentHealth().Health)
	})
}

func TestScheduler_FailedStart(t *testing.T) {
	// A failed start keeps Run running, stops the new components and reports the failure. A later
	// Schedule then starts the component.
	t.Run("A later Schedule recovers from a failed start", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				l  = util.TestAlloyLogger(t)
				cs = scheduler.New(l.Slog())
				h  = scheduler.NewHost()
			)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runDone := make(chan struct{})
			go func() {
				defer close(runDone)
				require.NoError(t, cs.Run(ctx))
			}()

			var (
				failedStarted = &atomic.Bool{}
				failedFailed  = &atomic.Bool{}
				failedStopped = &atomic.Bool{}
			)
			failing := &fakeComponent{
				StartFunc: func(context.Context, otelcomponent.Host) error {
					return errors.New("start failed")
				},
				ShutdownFunc: func(context.Context) error {
					failedStopped.Store(true)
					return nil
				},
			}
			cs.Schedule(ctx, func() { failedStarted.Store(true) }, func(error) { failedFailed.Store(true) }, h, failing)
			synctest.Wait()

			require.False(t, failedStarted.Load(), "onStarted was called for a failed start")
			require.True(t, failedFailed.Load(), "onFailed was not called")
			require.True(t, failedStopped.Load(), "the component that failed to start was not shut down")
			require.Equal(t, component.HealthTypeUnhealthy, cs.CurrentHealth().Health)
			select {
			case <-runDone:
				t.Fatal("Run returned after a failed start")
			default:
			}

			recovered := &atomic.Bool{}
			next, nextStarted, _ := newTriggerComponent()
			cs.Schedule(ctx, func() { recovered.Store(true) }, func(error) {}, h, next)
			synctest.Wait()

			require.True(t, triggered(nextStarted), "the later component did not start")
			require.True(t, recovered.Load(), "onStarted was not called")
			require.Equal(t, component.HealthTypeHealthy, cs.CurrentHealth().Health)

			cancel()
			<-runDone
		})
	})

	// When one of the new components fails to start, the ones that did start are stopped too.
	t.Run("A partial start stops the components that started", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			var (
				l  = util.TestAlloyLogger(t)
				cs = scheduler.New(l.Slog())
				h  = scheduler.NewHost()
			)

			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			runDone := make(chan struct{})
			go func() {
				defer close(runDone)
				require.NoError(t, cs.Run(ctx))
			}()

			good, goodStarted, goodStopped := newTriggerComponent()
			failing := &fakeComponent{
				StartFunc: func(context.Context, otelcomponent.Host) error {
					return errors.New("start failed")
				},
			}
			onStarted := &atomic.Bool{}
			onFailed := &atomic.Bool{}
			cs.Schedule(ctx, func() { onStarted.Store(true) }, func(error) { onFailed.Store(true) }, h, good, failing)
			synctest.Wait()

			require.True(t, triggered(goodStarted), "the good component did not start")
			require.True(t, triggered(goodStopped), "the good component was not stopped after the failed start")
			require.False(t, onStarted.Load(), "onStarted was called for a partial start")
			require.True(t, onFailed.Load(), "onFailed was not called")

			cancel()
			<-runDone
		})
	})
}

// A reload with a real lazyconsumer waits for the call in flight before the old component is
// stopped, so no data reaches a stopped component.
func TestScheduler_ReloadWithLazyConsumer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var (
			l        = util.TestAlloyLogger(t)
			h        = scheduler.NewHost()
			consumer = lazyconsumer.NewPaused(t.Context(), "test_component", l.Slog())
			cs       = scheduler.NewWithPauseCallbacks(l.Slog(), consumer.Pause, consumer.Resume)
		)

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			require.NoError(t, cs.Run(ctx))
		}()

		var (
			oldStopped        = &atomic.Bool{}
			consumedAfterStop = &atomic.Bool{}
			newCalls          = &atomic.Int32{}
			inCall            = make(chan struct{})
			release           = make(chan struct{})
		)
		oldComponent := &fakeComponent{
			ShutdownFunc: func(context.Context) error {
				oldStopped.Store(true)
				return nil
			},
		}
		oldConsumer := &fakeconsumer.Consumer{ConsumeTracesFunc: func(context.Context, ptrace.Traces) error {
			close(inCall)
			<-release
			consumedAfterStop.Store(oldStopped.Load())
			return nil
		}}
		newConsumer := &fakeconsumer.Consumer{ConsumeTracesFunc: func(context.Context, ptrace.Traces) error {
			newCalls.Inc()
			return nil
		}}

		cs.Schedule(ctx, func() { consumer.SetConsumers(oldConsumer, nil, nil) }, func(error) {}, h, oldComponent)
		synctest.Wait()

		callDone := make(chan struct{})
		go func() {
			defer close(callDone)
			require.NoError(t, consumer.ConsumeTraces(t.Context(), ptrace.NewTraces()))
		}()
		<-inCall

		// The reload waits for the call in flight, so the old component keeps running.
		newComponent, newStarted, _ := newTriggerComponent()
		cs.Schedule(ctx, func() { consumer.SetConsumers(newConsumer, nil, nil) }, func(error) {}, h, newComponent)
		synctest.Wait()
		require.False(t, oldStopped.Load(), "the old component was stopped with a call in flight")
		require.False(t, triggered(newStarted), "the new component started with a call in flight")

		close(release)
		<-callDone
		synctest.Wait()

		require.False(t, consumedAfterStop.Load(), "the call in flight reached a stopped component")
		require.True(t, oldStopped.Load(), "the old component was not stopped")
		require.True(t, triggered(newStarted), "the new component did not start")

		require.NoError(t, consumer.ConsumeTraces(t.Context(), ptrace.NewTraces()))
		require.Equal(t, int32(1), newCalls.Load())

		cancel()
		<-runDone
	})
}

func newTriggerComponent() (component otelcomponent.Component, started, stopped *util.WaitTrigger) {
	started = util.NewWaitTrigger()
	stopped = util.NewWaitTrigger()

	component = &fakeComponent{
		StartFunc: func(_ context.Context, _ otelcomponent.Host) error {
			started.Trigger()
			return nil
		},
		ShutdownFunc: func(_ context.Context) error {
			stopped.Trigger()
			return nil
		},
	}

	return
}

type fakeComponent struct {
	StartFunc    func(ctx context.Context, host otelcomponent.Host) error
	ShutdownFunc func(ctx context.Context) error
}

var _ otelcomponent.Component = (*fakeComponent)(nil)

func (fc *fakeComponent) Start(ctx context.Context, host otelcomponent.Host) error {
	if fc.StartFunc != nil {
		return fc.StartFunc(ctx, host)
	}
	return nil
}

func (fc *fakeComponent) Shutdown(ctx context.Context) error {
	if fc.ShutdownFunc != nil {
		return fc.ShutdownFunc(ctx)
	}
	return nil
}
