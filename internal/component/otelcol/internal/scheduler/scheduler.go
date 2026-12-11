// Package scheduler exposes utilities for scheduling and running OpenTelemetry
// Collector components.
package scheduler

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	otelcomponent "go.opentelemetry.io/collector/component"
	"go.uber.org/multierr"

	"github.com/grafana/alloy/internal/component"
)

// Scheduler implements manages a set of OpenTelemetry Collector components.
// Scheduler is intended to be used from Alloy components which need to
// schedule OpenTelemetry Collector components; it does not implement the full
// component.Component interface.
//
// Each OpenTelemetry Collector component has one instance per supported
// telemetry signal, which is why Scheduler supports multiple components. For
// example, when creating the otlpreceiver component, you would have three
// total instances: one for logs, one for metrics, and one for traces.
// Scheduler should only be used to manage the different signals of the same
// OpenTelemetry Collector component; this means that otlpreceiver and
// jaegerreceiver should not share the same Scheduler.
//
// Schedule only hands the components to Run, which owns the running
// components and switches to the new ones. Schedule is called from the Update
// of an Alloy component, and Update must not wait on the data path: during a
// config reload, a component that this one sends data to may be paused until
// every Update of the reload has returned. Stopping the old components or
// swapping the consumers can wait for data that is blocked on it. See
// https://github.com/grafana/alloy/issues/7762.
type Scheduler struct {
	log *slog.Logger

	healthMut sync.RWMutex
	health    component.Health

	// pendingMut guards pending, the latest components given to Schedule
	// that Run hasn't taken yet.
	pendingMut sync.Mutex
	pending    *scheduled
	// wake tells Run that pending has changed. It has a buffer of 1, so
	// Schedule doesn't wait for Run.
	wake chan struct{}

	// onPause is called before the scheduler stops running components. It must
	// not return until data already handed to the components has been processed, unless
	// ctx is done.
	onPause func(ctx context.Context)
	// onResume is called when scheduler is done making changes to running components.
	onResume func()
}

// scheduled is a set of components given to Schedule.
type scheduled struct {
	ctx        context.Context
	onStarted  func()
	onFailed   func(err error)
	host       otelcomponent.Host
	components []otelcomponent.Component
}

// New creates a new unstarted Scheduler. Call Run to start it, and call
// Schedule to schedule components to run.
func New(l *slog.Logger) *Scheduler {
	return NewWithPauseCallbacks(l, func(context.Context) {}, func() {})
}

// NewWithPauseCallbacks is like New, but allows to specify onPause() and onResume() callbacks.
// The callbacks are a useful way of pausing and resuming the ingestion of data by the components:
// * onPause() is called before the scheduler stops the components, including on shutdown.
// * onResume() is called after the scheduler starts the components.
// The callbacks are used by the Run() function.
func NewWithPauseCallbacks(l *slog.Logger, onPause func(context.Context), onResume func()) *Scheduler {
	return &Scheduler{
		log:      l,
		wake:     make(chan struct{}, 1),
		onPause:  onPause,
		onResume: onResume,
	}
}

// Schedule a new set of OpenTelemetry Components to run.
// Components will only be started when the Scheduler's Run() function has been called.
//
// Schedule() completely overrides the set of previously running components.
// Components which have been removed since the last call to Schedule will be stopped.
//
// onStarted is called once all the new components have started, before any data reaches them.
// It is expected to point the wrapping consumer of the Alloy component at the new components.
// onFailed is called instead, with the start error, if a component failed to start. All the new
// components are then stopped, and it is expected to make the wrapping consumer reject data until
// a later Schedule succeeds.
//
// Schedule doesn't wait for Run to switch to the new components. If it is
// called again before Run takes them, only the latest set is started.
func (cs *Scheduler) Schedule(ctx context.Context, onStarted func(), onFailed func(err error), h otelcomponent.Host, cc ...otelcomponent.Component) {
	cs.pendingMut.Lock()
	replaced := cs.pending
	cs.pending = &scheduled{ctx: ctx, onStarted: onStarted, onFailed: onFailed, host: h, components: cc}
	cs.pendingMut.Unlock()

	// Wake up Run. If a signal is already waiting, Run will take the latest
	// pending components anyway.
	select {
	case cs.wake <- struct{}{}:
	default:
	}

	if replaced != nil {
		// Run never took the replaced components, so they were never started.
		// OpenTelemetry requires Shutdown to be safe without Start, and the
		// components may hold resources from their factory. Shut them down in
		// the background, so that Schedule never waits for them.
		go stopComponents(context.Background(), cs.log, replaced.components...)
	}
}

// takePending returns the pending components and clears them. It returns nil
// if there are none.
func (cs *Scheduler) takePending() *scheduled {
	cs.pendingMut.Lock()
	defer cs.pendingMut.Unlock()
	s := cs.pending
	cs.pending = nil
	return s
}

// restorePending puts s back as the pending components, so the deferred shutdown of Run
// stops them. If Schedule has given newer components, it shuts the components of s down.
func (cs *Scheduler) restorePending(s *scheduled) {
	cs.pendingMut.Lock()
	defer cs.pendingMut.Unlock()
	if cs.pending == nil {
		cs.pending = s
		return
	}

	// Schedule gave newer components, so nothing will start s.
	// OpenTelemetry requires Shutdown to be safe without Start, and the
	// components may hold resources from their factory. Shut them down in
	// the background, so that Run never waits for them.
	go stopComponents(context.Background(), cs.log, s.components...)
}

// Run starts the Scheduler and stops the components when the context is cancelled.
// While it runs, it switches to the components given to Schedule.
func (cs *Scheduler) Run(ctx context.Context) error {
	var running []otelcomponent.Component

	// Make sure we terminate all of our running components on shutdown.
	defer func() {
		// Pause so no data reaches the components while they stop, which can lose
		// data or panic. The consumer is left paused, since resuming would send
		// blocked callers into the stopped components. Run's ctx can already be done, so
		// the wait for calls in flight is bounded by a new one.
		pauseCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cs.onPause(pauseCtx)
		stopComponents(context.Background(), cs.log, running...)

		// Run is called only once, so nothing will start the pending components. Take
		// them after stopping the running ones, so a Schedule while those stop is shut
		// down too.
		if s := cs.takePending(); s != nil {
			stopComponents(context.Background(), cs.log, s.components...)
		}
	}()

	for {
		if ctx.Err() != nil {
			return nil
		}

		// Take the pending components. If there are none, wait until
		// Schedule gives new ones. Check pending before waiting, because an
		// earlier Run may have put components back after it failed to start
		// them.
		s := cs.takePending()
		if s == nil {
			select {
			case <-ctx.Done():
			case <-cs.wake:
			}
			continue
		}

		// The new components must be setup in this order:
		//
		// 1. Pause consumers
		// 2. Stop the old components
		// 3. Start the new components
		// 4. Change the consumers
		// 5. Start the consumer
		//
		// There could be race conditions if the order above is not followed.
		// The stop can wait on the data path, so Run may take a while to see
		// that ctx is canceled.

		// 1. Pause consumers
		// This prevents them from accepting new data and waits for the data they
		// already accepted, so nothing reaches the components while we shut them down.
		cs.pause(ctx)
		if ctx.Err() != nil {
			// Shutting down before the calls in flight returned. The deferred shutdown
			// stops the running components and the pending ones.
			cs.restorePending(s)
			continue
		}

		// 2. Stop the old components
		stopComponents(s.ctx, cs.log, running...)
		running = nil

		// 3. Start the new components
		cs.log.Debug("scheduling otelcol components", "count", len(s.components))
		started, err := startComponents(s.ctx, cs.log, cs, s.host, s.components...)

		// 4. Change the consumers
		// The consumers are paused, so nothing reaches the new components before step 5.
		if err != nil {
			// The new components are used fully or not at all. Shutdown is safe on the ones
			// that did not start. Run is called only once, so it keeps running: health reports
			// the failure and a later Schedule tries again.
			cs.log.Error("failed to start scheduled components", "err", err)
			stopComponents(s.ctx, cs.log, s.components...)
			s.onFailed(err)
		} else {
			running = started
			s.onStarted()
		}

		// 5. Start the consumer
		cs.onResume()
	}
}

// pause calls onPause and reports the component as unhealthy while it takes too long.
// The next successful start of components reports it as healthy again.
func (cs *Scheduler) pause(ctx context.Context) {
	var (
		done   = make(chan struct{})
		exited = make(chan struct{})
	)

	go func() {
		defer close(exited)

		const slowPauseThreshold = 30 * time.Second
		timer := time.NewTimer(slowPauseThreshold)
		defer timer.Stop()

		select {
		case <-timer.C:
			cs.setHealth(component.Health{
				Health:     component.HealthTypeUnhealthy,
				Message:    "config update pending: waiting for calls in flight to return",
				UpdateTime: time.Now(),
			})
		case <-done:
		}
	}()

	cs.onPause(ctx)
	close(done)

	// Wait, so a late unhealthy status can not replace the one set by the next start.
	<-exited
}

// CurrentHealth implements component.HealthComponent. The component is
// reported as healthy when the most recent set of scheduled components were
// started successfully.
func (cs *Scheduler) CurrentHealth() component.Health {
	cs.healthMut.RLock()
	defer cs.healthMut.RUnlock()
	return cs.health
}

func (cs *Scheduler) setHealth(h component.Health) {
	cs.healthMut.Lock()
	defer cs.healthMut.Unlock()
	cs.health = h
}

// stopComponents stops all provided components from cc.
func stopComponents(ctx context.Context, logger *slog.Logger, cc ...otelcomponent.Component) {
	for _, c := range cc {
		if err := c.Shutdown(ctx); err != nil {
			logger.Error("failed to stop scheduled component; future updates may fail", "err", err)
		}
	}
}

type healthScheduler interface {
	setHealth(h component.Health)
}

// startComponent schedules the provided components from cc. It then returns
// the list of components which started successfully.
func startComponents(ctx context.Context, logger *slog.Logger, s healthScheduler, h otelcomponent.Host, cc ...otelcomponent.Component) (started []otelcomponent.Component, errs error) {
	for _, c := range cc {
		if err := c.Start(ctx, h); err != nil {
			logger.Error("failed to start scheduled component", "err", err)
			errs = multierr.Append(errs, err)
		} else {
			started = append(started, c)
		}
	}

	if errs != nil {
		s.setHealth(component.Health{
			Health:     component.HealthTypeUnhealthy,
			Message:    fmt.Sprintf("failed to create components: %s", errs),
			UpdateTime: time.Now(),
		})
	} else {
		s.setHealth(component.Health{
			Health:     component.HealthTypeHealthy,
			Message:    "started scheduled components",
			UpdateTime: time.Now(),
		})
	}

	return started, errs
}
