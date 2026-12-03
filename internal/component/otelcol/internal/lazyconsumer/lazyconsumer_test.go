package lazyconsumer

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	otelconsumer "go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.uber.org/atomic"
	"go.uber.org/goleak"

	"github.com/grafana/alloy/internal/component/otelcol/internal/fakeconsumer"
)

func TestConsumer_PauseAndResume(t *testing.T) {
	c := New(t.Context(), "test_component", slog.New(slog.DiscardHandler))
	require.False(t, c.isPaused())
	c.Pause(t.Context())
	require.True(t, c.isPaused())
	c.Resume()
	require.False(t, c.isPaused())
}

func TestConsumer_NewPaused(t *testing.T) {
	c := NewPaused(t.Context(), "test_component", slog.New(slog.DiscardHandler))
	require.True(t, c.isPaused())
	c.Resume()
	require.False(t, c.isPaused())
}

func TestConsumer_PauseResume_MultipleCalls(t *testing.T) {
	c := New(t.Context(), "test_component", slog.New(slog.DiscardHandler))
	require.False(t, c.isPaused())
	c.Pause(t.Context())
	c.Pause(t.Context())
	c.Pause(t.Context())
	require.True(t, c.isPaused())
	c.Resume()
	c.Resume()
	c.Resume()
	require.False(t, c.isPaused())
}

func TestConsumer_ConsumeWaitsForResume(t *testing.T) {
	goleak.VerifyNone(t, goleak.IgnoreCurrent())
	c := NewPaused(t.Context(), "test_component", slog.New(slog.DiscardHandler))
	require.True(t, c.isPaused())

	method := map[string]func(){
		"ConsumeTraces": func() {
			_ = c.ConsumeTraces(t.Context(), ptrace.NewTraces())
		},
		"ConsumeMetrics": func() {
			_ = c.ConsumeMetrics(t.Context(), pmetric.NewMetrics())
		},
		"ConsumeLogs": func() {
			_ = c.ConsumeLogs(t.Context(), plog.NewLogs())
		},
	}

	for name, fn := range method {
		t.Run(name, func(t *testing.T) {
			c.Pause(t.Context())
			require.True(t, c.isPaused())

			started := make(chan struct{})
			finished := make(chan struct{})

			// Start goroutine that attempts to run Consume* method
			go func() {
				started <- struct{}{}
				fn()
				finished <- struct{}{}
			}()

			// Wait to be started
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("consumer goroutine never started")
			}

			// Wait for a bit to ensure the consumer is blocking on Consume* function
			select {
			case <-finished:
				t.Fatal("consumer should not have finished yet - it's paused")
			case <-time.After(100 * time.Millisecond):
			}

			// Resume the consumer and verify the Consume* function unblocked
			c.Resume()
			select {
			case <-finished:
			case <-time.After(5 * time.Second):
				t.Fatal("consumer should have finished after resuming")
			}
		})
	}
}

func TestConsumer_PauseResume_Multithreaded(t *testing.T) {
	goleak.VerifyNone(t, goleak.IgnoreCurrent())
	ctx, cancel := context.WithCancel(t.Context())
	runs := 500
	routines := 5
	allDone := sync.WaitGroup{}

	c := NewPaused(t.Context(), "test_component", slog.New(slog.DiscardHandler))
	require.True(t, c.isPaused())

	// Run goroutines that constantly try to call Consume* methods
	for range routines {
		allDone.Add(1)
		go func() {
			for {
				select {
				case <-ctx.Done():
					allDone.Done()
					return
				default:
					_ = c.ConsumeLogs(ctx, plog.NewLogs())
					_ = c.ConsumeMetrics(ctx, pmetric.NewMetrics())
					_ = c.ConsumeTraces(ctx, ptrace.NewTraces())
				}
			}
		}()
	}

	// Pause and Resume run in a single goroutine while the Consume* goroutines call in parallel.
	for range runs {
		c.Pause(t.Context())
		c.Resume()
	}
	cancel()

	allDone.Wait()

	// Should not be paused as last call will always be c.Resume()
	require.False(t, c.isPaused())
}

// TestConsumer_PauseWaitsForInFlightConsume verifies that Pause waits for calls already
// running, so nothing reaches the wrapped consumer after Pause returns.
func TestConsumer_PauseWaitsForInFlightConsume(t *testing.T) {
	goleak.VerifyNone(t, goleak.IgnoreCurrent())

	type testCase struct {
		name    string
		consume func(ctx context.Context, c *Consumer) error
	}

	tests := []testCase{
		{
			name:    "traces",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeTraces(ctx, ptrace.NewTraces()) },
		},
		{
			name:    "metrics",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeMetrics(ctx, pmetric.NewMetrics()) },
		},
		{
			name:    "logs",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeLogs(ctx, plog.NewLogs()) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New(t.Context(), "test_component", slog.New(slog.DiscardHandler))

				var (
					stopped         atomic.Bool
					consumedStopped atomic.Bool
					inCall          = make(chan struct{})
					release         = make(chan struct{})
					consumeDone     = make(chan struct{})
					pauseDone       = make(chan struct{})
				)

				// Capabilities is called after the call was registered as in flight, so
				// blocking here keeps a call in flight.
				capabilities := func() otelconsumer.Capabilities {
					close(inCall)
					<-release
					return otelconsumer.Capabilities{}
				}
				c.SetConsumers(
					&fakeconsumer.Consumer{
						CapabilitiesFunc: capabilities,
						ConsumeTracesFunc: func(context.Context, ptrace.Traces) error {
							consumedStopped.Store(stopped.Load())
							return nil
						},
					},
					&fakeconsumer.Consumer{
						CapabilitiesFunc: capabilities,
						ConsumeMetricsFunc: func(context.Context, pmetric.Metrics) error {
							consumedStopped.Store(stopped.Load())
							return nil
						},
					},
					&fakeconsumer.Consumer{
						CapabilitiesFunc: capabilities,
						ConsumeLogsFunc: func(context.Context, plog.Logs) error {
							consumedStopped.Store(stopped.Load())
							return nil
						},
					},
				)

				go func() {
					defer close(consumeDone)
					_ = tt.consume(t.Context(), c)
				}()

				select {
				case <-inCall:
				case <-time.After(5 * time.Second):
					t.Fatal("consume never reached the consumer")
				}

				// Mirrors the scheduler, which stops the old components right after Pause returns.
				go func() {
					defer close(pauseDone)
					c.Pause(t.Context())
					stopped.Store(true)
				}()

				// A correct Pause blocks until the in-flight call is done, so it is
				// expected to still be running when the timer fires.
				select {
				case <-pauseDone:
				case <-time.After(100 * time.Millisecond):
				}
				close(release)

				for _, done := range []chan struct{}{consumeDone, pauseDone} {
					select {
					case <-done:
					case <-time.After(5 * time.Second):
						t.Fatal("goroutine did not finish")
					}
				}

				require.False(t, consumedStopped.Load(), "data was handed to a consumer that was already stopped")
			})
		})
	}
}

// TestConsumer_CancelReleasesBlockedConsume verifies that canceling the consumer's context or
// the caller's context releases blocked calls with an error and keeps their data from the
// wrapped consumer.
func TestConsumer_CancelReleasesBlockedConsume(t *testing.T) {
	type testCase struct {
		name         string
		cancelCaller bool
		consume      func(ctx context.Context, c *Consumer) error
	}

	consumeTraces := func(ctx context.Context, c *Consumer) error { return c.ConsumeTraces(ctx, ptrace.NewTraces()) }
	consumeMetrics := func(ctx context.Context, c *Consumer) error { return c.ConsumeMetrics(ctx, pmetric.NewMetrics()) }
	consumeLogs := func(ctx context.Context, c *Consumer) error { return c.ConsumeLogs(ctx, plog.NewLogs()) }

	tests := []testCase{
		{name: "traces, consumer canceled", consume: consumeTraces},
		{name: "metrics, consumer canceled", consume: consumeMetrics},
		{name: "logs, consumer canceled", consume: consumeLogs},
		{name: "traces, caller canceled", cancelCaller: true, consume: consumeTraces},
		{name: "metrics, caller canceled", cancelCaller: true, consume: consumeMetrics},
		{name: "logs, caller canceled", cancelCaller: true, consume: consumeLogs},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				consumerCtx, cancelConsumer := context.WithCancel(t.Context())
				defer cancelConsumer()
				callerCtx, cancelCaller := context.WithCancel(t.Context())
				defer cancelCaller()

				c := NewPaused(consumerCtx, "test_component", slog.New(slog.DiscardHandler))

				var consumed atomic.Bool
				c.SetConsumers(
					&fakeconsumer.Consumer{ConsumeTracesFunc: func(context.Context, ptrace.Traces) error {
						consumed.Store(true)
						return nil
					}},
					&fakeconsumer.Consumer{ConsumeMetricsFunc: func(context.Context, pmetric.Metrics) error {
						consumed.Store(true)
						return nil
					}},
					&fakeconsumer.Consumer{ConsumeLogsFunc: func(context.Context, plog.Logs) error {
						consumed.Store(true)
						return nil
					}},
				)

				errCh := make(chan error, 1)
				go func() { errCh <- tt.consume(callerCtx, c) }()

				select {
				case <-errCh:
					t.Fatal("consume should block while the consumer is paused")
				case <-time.After(100 * time.Millisecond):
				}

				if tt.cancelCaller {
					cancelCaller()
				} else {
					cancelConsumer()
				}

				select {
				case err := <-errCh:
					require.ErrorIs(t, err, context.Canceled)
				case <-time.After(5 * time.Second):
					t.Fatal("consume was not released by cancel")
				}
				require.False(t, consumed.Load(), "data reached the wrapped consumer after cancel")
			})
		})
	}
}

// TestConsumer_PauseCancelsCallsAfterDrainTimeout verifies that Pause cancels the context of
// calls that are still running after the drain timeout, so they return and Pause can finish.
func TestConsumer_PauseCancelsCallsAfterDrainTimeout(t *testing.T) {
	type testCase struct {
		name    string
		consume func(ctx context.Context, c *Consumer) error
	}

	tests := []testCase{
		{
			name:    "traces",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeTraces(ctx, ptrace.NewTraces()) },
		},
		{
			name:    "metrics",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeMetrics(ctx, pmetric.NewMetrics()) },
		},
		{
			name:    "logs",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeLogs(ctx, plog.NewLogs()) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New(t.Context(), "test_component", slog.New(slog.DiscardHandler))
				inCall := make(chan struct{})
				c.SetConsumers(
					&fakeconsumer.Consumer{ConsumeTracesFunc: func(ctx context.Context, _ ptrace.Traces) error {
						close(inCall)
						<-ctx.Done()
						return ctx.Err()
					}},
					&fakeconsumer.Consumer{ConsumeMetricsFunc: func(ctx context.Context, _ pmetric.Metrics) error {
						close(inCall)
						<-ctx.Done()
						return ctx.Err()
					}},
					&fakeconsumer.Consumer{ConsumeLogsFunc: func(ctx context.Context, _ plog.Logs) error {
						close(inCall)
						<-ctx.Done()
						return ctx.Err()
					}},
				)

				errCh := make(chan error, 1)
				go func() { errCh <- tt.consume(t.Context(), c) }()

				select {
				case <-inCall:
				case <-time.After(5 * time.Second):
					t.Fatal("consume never reached the wrapped consumer")
				}

				pauseDone := make(chan struct{})
				go func() {
					defer close(pauseDone)
					c.Pause(t.Context())
				}()

				select {
				case err := <-errCh:
					require.ErrorIs(t, err, context.Canceled)
				case <-time.After(time.Minute):
					t.Fatal("Pause did not cancel the call in flight")
				}

				select {
				case <-pauseDone:
				case <-time.After(time.Minute):
					t.Fatal("Pause did not return after the call was canceled")
				}
			})
		})
	}
}

// TestConsumer_PauseReturnsWhenContextIsDone verifies that Pause keeps waiting for a call that
// ignores cancellation until its context is done, and that the consumer works after Resume.
func TestConsumer_PauseReturnsWhenContextIsDone(t *testing.T) {
	type testCase struct {
		name    string
		consume func(ctx context.Context, c *Consumer) error
	}

	tests := []testCase{
		{
			name:    "traces",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeTraces(ctx, ptrace.NewTraces()) },
		},
		{
			name:    "metrics",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeMetrics(ctx, pmetric.NewMetrics()) },
		},
		{
			name:    "logs",
			consume: func(ctx context.Context, c *Consumer) error { return c.ConsumeLogs(ctx, plog.NewLogs()) },
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := New(t.Context(), "test_component", slog.New(slog.DiscardHandler))

				var (
					calls     atomic.Int32
					inCall    = make(chan struct{})
					release   = make(chan struct{})
					stuckDone = make(chan struct{})
				)

				// Only the first call blocks, and it ignores its context.
				wrapped := func() {
					if calls.Inc() == 1 {
						close(inCall)
						<-release
					}
				}
				c.SetConsumers(
					&fakeconsumer.Consumer{ConsumeTracesFunc: func(context.Context, ptrace.Traces) error {
						wrapped()
						return nil
					}},
					&fakeconsumer.Consumer{ConsumeMetricsFunc: func(context.Context, pmetric.Metrics) error {
						wrapped()
						return nil
					}},
					&fakeconsumer.Consumer{ConsumeLogsFunc: func(context.Context, plog.Logs) error {
						wrapped()
						return nil
					}},
				)

				go func() {
					defer close(stuckDone)
					_ = tt.consume(t.Context(), c)
				}()

				select {
				case <-inCall:
				case <-time.After(5 * time.Second):
					t.Fatal("consume never reached the wrapped consumer")
				}

				pauseCtx, cancelPause := context.WithCancel(t.Context())
				defer cancelPause()
				pauseDone := make(chan struct{})
				go func() {
					defer close(pauseDone)
					c.Pause(pauseCtx)
				}()

				// Pause keeps waiting, because the call ignores the cancellation it receives.
				time.Sleep(time.Minute)
				select {
				case <-pauseDone:
					t.Fatal("Pause returned while a call was still running")
				default:
				}

				cancelPause()
				select {
				case <-pauseDone:
				case <-time.After(5 * time.Second):
					t.Fatal("Pause did not return when its context was done")
				}
				require.True(t, c.isPaused())

				c.Resume()
				require.NoError(t, tt.consume(t.Context(), c))
				require.Equal(t, int32(2), calls.Load())

				close(release)
				select {
				case <-stuckDone:
				case <-time.After(5 * time.Second):
					t.Fatal("the stuck call never returned")
				}

				c.Pause(t.Context())
			})
		})
	}
}
