// Package lazyconsumer implements a lazy OpenTelemetry Collector consumer
// which can lazily forward request to another consumer implementation.
package lazyconsumer

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/grafana/alloy/internal/component/otelcol"
	otelconsumer "go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pipeline"
)

// Consumer is a lazily-loaded consumer.
type Consumer struct {
	ctx         context.Context
	logger      *slog.Logger
	componentID string

	// mut guards everything below. It is never held while calling the wrapped
	// consumer, so a slow consumer can't block SetConsumers, Pause or Resume.
	mut sync.Mutex
	// resumed is non-nil while the consumer is paused, and is closed by Resume.
	// See Pause method for more info.
	resumed chan struct{}
	// inflight counts the Consume* calls running in the wrapped consumer. Calls are only added
	// while resumed is nil, so once Pause sets it nothing is added until Resume.
	inflight int
	// drained is closed when inflight reaches zero while Pause waits for it.
	drained chan struct{}
	// inflightCtx is the parent of the context every call in flight runs under. Pause cancels it
	// when the calls take too long to return, and Resume replaces it.
	inflightCtx    context.Context
	cancelInflight context.CancelFunc
	// startErr is set by SetStartError. Calls are rejected with it until SetConsumers is called.
	startErr error

	metricsConsumer otelconsumer.Metrics
	logsConsumer    otelconsumer.Logs
	tracesConsumer  otelconsumer.Traces
}

var (
	_ otelconsumer.Traces       = (*Consumer)(nil)
	_ otelconsumer.Metrics      = (*Consumer)(nil)
	_ otelconsumer.Logs         = (*Consumer)(nil)
	_ otelcol.ComponentMetadata = (*Consumer)(nil)
)

// New creates a new Consumer. The provided ctx is used to determine when the
// Consumer should stop accepting data; if the ctx is closed, no further data
// will be accepted.
func New(ctx context.Context, componentID string, logger *slog.Logger) *Consumer {
	c := &Consumer{
		ctx:         ctx,
		logger:      logger,
		componentID: componentID,
	}

	c.inflightCtx, c.cancelInflight = context.WithCancel(context.Background())

	return c
}

// NewPaused is like New, but returns a Consumer that is paused by calling Pause method.
func NewPaused(ctx context.Context, componentID string, logger *slog.Logger) *Consumer {
	c := New(ctx, componentID, logger)
	c.Pause(context.Background())
	return c
}

// ComponentID returns the componentID associated with the consumer.
// TODO: find a way to decouple the lazyconsumer from the component for better abstraction.
func (c *Consumer) ComponentID() string {
	return c.componentID
}

// Capabilities implements otelconsumer.baseConsumer.
func (c *Consumer) Capabilities() otelconsumer.Capabilities {
	return otelconsumer.Capabilities{
		// MutatesData is always set to false; the lazy consumer will check the
		// underlying consumer's capabilities prior to forwarding data and will
		// pass a copy if the underlying consumer mutates data.
		MutatesData: false,
	}
}

// ConsumeTraces implements otelconsumer.Traces.
func (c *Consumer) ConsumeTraces(ctx context.Context, td ptrace.Traces) error {
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}

	ctx, consumer, leave, err := enter(ctx, c, getTraces)
	if err != nil {
		return err
	}
	defer leave()

	if consumer == nil {
		return pipeline.ErrSignalNotSupported
	}

	if consumer.Capabilities().MutatesData {
		newTraces := ptrace.NewTraces()
		td.CopyTo(newTraces)
		td = newTraces
	}
	return consumer.ConsumeTraces(ctx, td)
}

// ConsumeMetrics implements otelconsumer.Metrics.
func (c *Consumer) ConsumeMetrics(ctx context.Context, md pmetric.Metrics) error {
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}

	ctx, consumer, leave, err := enter(ctx, c, getMetrics)
	if err != nil {
		return err
	}
	defer leave()

	if consumer == nil {
		return pipeline.ErrSignalNotSupported
	}

	if consumer.Capabilities().MutatesData {
		newMetrics := pmetric.NewMetrics()
		md.CopyTo(newMetrics)
		md = newMetrics
	}
	return consumer.ConsumeMetrics(ctx, md)
}

// ConsumeLogs implements otelconsumer.Logs.
func (c *Consumer) ConsumeLogs(ctx context.Context, ld plog.Logs) error {
	if c.ctx.Err() != nil {
		return c.ctx.Err()
	}

	ctx, consumer, leave, err := enter(ctx, c, getLogs)
	if err != nil {
		return err
	}
	defer leave()

	if consumer == nil {
		return pipeline.ErrSignalNotSupported
	}

	if consumer.Capabilities().MutatesData {
		newLogs := plog.NewLogs()
		ld.CopyTo(newLogs)
		ld = newLogs
	}
	return consumer.ConsumeLogs(ctx, ld)
}

// SetConsumers updates the internal consumers that Consumer will forward data
// to. It is valid for any combination of m, l, and t to be nil.
func (c *Consumer) SetConsumers(t otelconsumer.Traces, m otelconsumer.Metrics, l otelconsumer.Logs) {
	c.mut.Lock()
	defer c.mut.Unlock()

	c.metricsConsumer = m
	c.logsConsumer = l
	c.tracesConsumer = t
	c.startErr = nil
}

// SetStartError makes the consumer reject data with err, because the components it forwards to
// failed to start. It lasts until SetConsumers is called.
func (c *Consumer) SetStartError(err error) {
	c.mut.Lock()
	defer c.mut.Unlock()

	c.metricsConsumer = nil
	c.logsConsumer = nil
	c.tracesConsumer = nil
	c.startErr = err
}

// Pause stops the consumer from forwarding new data until Resume is called. Consume* calls made
// in the meantime block.
// It then waits for the calls already running to return, and cancels their contexts if they take
// more than a few seconds. It returns before they have all returned only if ctx is done.
// One Resume undoes any number of Pause calls.
// Pause and Resume must not run concurrently with each other, only with Consume* calls.
func (c *Consumer) Pause(ctx context.Context) {
	c.mut.Lock()
	if c.resumed == nil {
		c.resumed = make(chan struct{})
	}
	if c.inflight == 0 {
		c.mut.Unlock()
		return
	}
	drained := make(chan struct{})
	c.drained = drained
	cancelInflight := c.cancelInflight
	c.mut.Unlock()

	const drainTimeout = 5 * time.Second

	timer := time.NewTimer(drainTimeout)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return
	case <-drained:
		return
	case <-timer.C:
	}

	cancelInflight()

	for {
		timer.Reset(drainTimeout)
		select {
		case <-ctx.Done():
			return
		case <-drained:
			return
		case <-timer.C:
			c.logger.Warn("pausing the consumer is waiting for calls that ignored cancellation", "component", c.componentID)
		}
	}
}

// Resume will revert the Pause call and the consumer will continue to work. See Pause for more details.
func (c *Consumer) Resume() {
	c.mut.Lock()
	defer c.mut.Unlock()

	if c.resumed != nil {
		close(c.resumed)
		c.resumed = nil
		c.cancelInflight()
		c.inflightCtx, c.cancelInflight = context.WithCancel(context.Background())
	}
}

// isPaused returns whether the consumer is currently paused. See Pause for details.
func (c *Consumer) isPaused() bool {
	c.mut.Lock()
	defer c.mut.Unlock()
	return c.resumed != nil
}

// enter waits until the consumer is resumed, then registers a call as in flight. It returns the
// context the call must run under, the consumer to call, and a function to call when the call is done.
// It fails if the consumer is closed or ctx is done while waiting.
func enter[T any](ctx context.Context, c *Consumer, get func(*Consumer) T) (context.Context, T, func(), error) {
	var zero T
	for {
		consumer, inflightCtx, resumed, err := tryEnter(c, get)
		if err != nil {
			return nil, zero, nil, err
		}

		if resumed == nil {
			callCtx, cancel := context.WithCancel(ctx)
			stop := context.AfterFunc(inflightCtx, cancel)
			leave := func() {
				stop()
				cancel()

				c.mut.Lock()
				defer c.mut.Unlock()

				c.inflight--
				if c.inflight == 0 && c.drained != nil {
					close(c.drained)
					c.drained = nil
				}
			}
			return callCtx, consumer, leave, nil
		}

		// Paused. The state can change before we are woken, for example by another
		// Pause, so look at it again once this pause is over.
		select {
		case <-resumed:
		case <-c.ctx.Done():
			return nil, zero, nil, c.ctx.Err()
		case <-ctx.Done():
			return nil, zero, nil, ctx.Err()
		}
	}
}

// tryEnter registers a call as in flight. If the consumer is paused it registers nothing and
// returns the channel that is closed when the pause ends.
func tryEnter[T any](c *Consumer, get func(*Consumer) T) (T, context.Context, <-chan struct{}, error) {
	c.mut.Lock()
	defer c.mut.Unlock()

	var zero T
	if err := c.ctx.Err(); err != nil {
		return zero, nil, nil, err
	}
	if c.resumed != nil {
		return zero, nil, c.resumed, nil
	}
	if c.startErr != nil {
		return zero, nil, nil, fmt.Errorf("component failed to start: %w", c.startErr)
	}

	c.inflight++
	return get(c), c.inflightCtx, nil, nil
}

func getLogs(c *Consumer) otelconsumer.Logs {
	return c.logsConsumer
}

func getTraces(c *Consumer) otelconsumer.Traces {
	return c.tracesConsumer
}

func getMetrics(c *Consumer) otelconsumer.Metrics {
	return c.metricsConsumer
}
