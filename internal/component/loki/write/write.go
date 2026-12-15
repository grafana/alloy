package write

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"sync"
	"time"

	"github.com/grafana/dskit/backoff"
	"github.com/prometheus/common/model"
	"golang.org/x/time/rate"

	"github.com/grafana/alloy/internal/alloyseed"
	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/client"
	"github.com/grafana/alloy/internal/component/common/loki/wal"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/loki/util"
	"github.com/grafana/alloy/internal/service/lokipipelinev2"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.write",
		Stability: featuregate.StabilityGenerallyAvailable,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Exports holds the receiver that is used to send log entries to the
// loki.write component.
type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr"`
}

var (
	_ component.Component = (*Component)(nil)
	_ loki.Consumer       = (*Component)(nil)
)

// Component implements the loki.write component.
type Component struct {
	opts       component.Options
	pipelineV2 bool
	receiver   loki.LogsReceiver

	// stopCtx is canceled when the component stops, which also cancels in-flight Consume calls.
	stopCtx context.Context
	stop    context.CancelFunc

	// retryWarning limits how often a failed write is logged while Consume retries it.
	retryWarning *rate.Limiter

	mut            sync.RWMutex
	args           Arguments
	externalLabels model.LabelSet

	// wal is opened when it is first enabled and reused across updates.
	// It will always be nil when disabled.
	wal wal.WAL
	// consumer is set by the first successful Update and afterwards only replaced by
	// another successfully built consumer, never cleared.
	consumer client.Consumer
}

// New creates a new loki.write component.
func New(o component.Options, args Arguments) (*Component, error) {
	svc, err := o.GetServiceData(lokipipelinev2.ServiceName)
	if err != nil {
		return nil, err
	}

	c := &Component{
		opts:         o,
		pipelineV2:   svc.(lokipipelinev2.Data).PipelineV2Enabled(),
		retryWarning: rate.NewLimiter(rate.Every(10*time.Second), 1),
	}

	c.stopCtx, c.stop = context.WithCancel(context.Background())

	if c.pipelineV2 {
		c.receiver = loki.NewLogsReceiverV2(c, o.ID)
	} else {
		c.receiver = loki.NewLogsReceiver(loki.WithComponentID(o.ID))
	}

	// Export when New returns, also on failure. A failed New exports a stopped
	// receiver, so dependents retry until the component is rebuilt.
	defer o.OnStateChange(Exports{Receiver: c.receiver})

	if err := c.Update(args); err != nil {
		c.stop()
		return nil, err
	}

	return c, nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	defer func() {
		c.stop()

		c.mut.Lock()
		defer c.mut.Unlock()

		if d, ok := c.consumer.(client.DrainableConsumer); ok {
			// stop and drain since component is shutting down.
			d.StopAndDrain()
		} else {
			c.consumer.Stop()
		}

		if c.wal != nil {
			c.wal.Close()
		}
	}()

	if c.pipelineV2 {
		<-ctx.Done()
		return nil
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-c.receiver.Chan():
			c.consumeEntry(ctx, e)
		}
	}
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	if err := validateConfigStabilityLevel(c.opts, newArgs); err != nil {
		return err
	}

	c.mut.Lock()
	defer c.mut.Unlock()

	if c.consumer == nil || consumerArgsChanged(c.args, newArgs) {
		if err := c.updateConsumer(newArgs); err != nil {
			return err
		}
	}

	if !maps.Equal(c.args.ExternalLabels, newArgs.ExternalLabels) {
		c.externalLabels = util.MapToModelLabelSet(newArgs.ExternalLabels)
	}

	c.args = newArgs
	return nil
}

// consumerArgsChanged reports whether the consumer must be rebuilt to apply new.
func consumerArgsChanged(old, new Arguments) bool {
	return !reflect.DeepEqual(old.Endpoints, new.Endpoints) ||
		old.MaxStreams != new.MaxStreams ||
		old.WAL != new.WAL
}

// updateConsumer builds a consumer for args and replaces the current one with it.
// The current consumer is kept if the new one can't be built.
func (c *Component) updateConsumer(args Arguments) error {
	cfgs := args.convertEndpointConfigs()

	uid := alloyseed.Get().UID
	for i := range cfgs {
		//cfgs is slice of struct values, so we set by index
		if cfgs[i].Headers == nil {
			cfgs[i].Headers = map[string]string{}
		}
		cfgs[i].Headers[alloyseed.LegacyHeaderName] = uid
		cfgs[i].Headers[alloyseed.HeaderName] = uid
	}

	var (
		consumer client.Consumer
		err      error
	)

	if args.WAL.Enabled {
		consumer, err = c.newWALConsumer(args, cfgs)
	} else {
		consumer, err = client.NewFanoutConsumer(c.opts.Logger, c.opts.Registerer, cfgs...)
	}

	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	if c.consumer != nil {
		c.consumer.Stop()
	}

	// The WAL is only needed while a WAL consumer is reading from it.
	if !args.WAL.Enabled && c.wal != nil {
		c.wal.Close()
		c.wal = nil
	}

	c.consumer = consumer
	c.consumer.Start()

	return nil
}

func (c *Component) newWALConsumer(args Arguments, cfgs []client.Config) (client.Consumer, error) {
	var (
		wl     = c.wal
		opened = false
	)

	if wl == nil {
		var err error
		wl, err = wal.New(c.opts.Logger, c.opts.Registerer, filepath.Join(c.opts.DataPath, "wal"))
		if err != nil {
			return nil, err
		}
		opened = true
	}

	consumer, err := client.NewWALConsumer(
		c.opts.Logger,
		c.opts.Registerer,
		wl,
		wal.Config{
			MaxSegmentAge: args.WAL.MaxSegmentAge,
			WatchConfig: wal.WatchConfig{
				MinReadFrequency: args.WAL.MinReadFrequency,
				MaxReadFrequency: args.WAL.MaxReadFrequency,
				DrainTimeout:     args.WAL.DrainTimeout,
			},
		},
		cfgs...,
	)
	if err != nil {
		if opened {
			wl.Close()
		}
		return nil, err
	}

	c.wal = wl
	return consumer, nil
}

func (c *Component) Consume(ctx context.Context, batch loki.Batch) error {
	// Cancel writes and retries when either the caller cancels ctx or the component stops.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(c.stopCtx, cancel)()

	var (
		bo           *backoff.Backoff
		labelsMerged bool
	)

	for {
		if c.stopCtx.Err() != nil {
			return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
		}

		c.mut.RLock()
		var (
			consumer       = c.consumer
			externalLabels = c.externalLabels
		)
		c.mut.RUnlock()

		if len(externalLabels) > 0 && !labelsMerged {
			labelsMerged = true
			batch.FilterMapStreams(func(stream loki.Stream) (loki.Stream, bool) {
				stream.Labels = externalLabels.Merge(stream.Labels)
				return stream, true
			})
		}

		err := consumer.ConsumeV2(ctx, batch)
		if err == nil {
			return nil
		}

		if c.stopCtx.Err() != nil {
			return fmt.Errorf("%s: %w", c.opts.ID, loki.ErrConsumerStopped)
		}

		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		if !client.IsRetryableErr(err) {
			return fmt.Errorf("%s: %w", c.opts.ID, err)
		}

		// A stopped consumer has already been swapped out by the time Update
		// releases the lock, so there is no need to wait.
		// This makes delivery at-least-once: a fanout consumer enqueues to its
		// endpoints in order, so it can be stopped after some of them already
		// accepted the batch, and the retry hands it to those endpoints again.
		if errors.Is(err, loki.ErrConsumerStopped) {
			continue
		}

		// Retrying without a limit blocks the pipeline instead of dropping the batch,
		// a full WAL disk can recover on its own once old segments are cleaned up.
		if bo == nil {
			bo = backoff.New(ctx, backoff.Config{
				MinBackoff: 50 * time.Millisecond,
				MaxBackoff: 30 * time.Second,
			})
		}

		if c.retryWarning.Allow() {
			c.opts.Logger.Warn("failed to write batch, retrying", "attempt", bo.NumRetries()+1, "err", err)
		}
		bo.Wait()
	}
}

func (c *Component) consumeEntry(ctx context.Context, e loki.Entry) {
	var (
		bo           *backoff.Backoff
		labelsMerged bool
	)

	for {
		c.mut.RLock()
		var (
			consumer       = c.consumer
			externalLabels = c.externalLabels
		)
		c.mut.RUnlock()

		if len(externalLabels) > 0 && !labelsMerged {
			labelsMerged = true
			e.Labels = externalLabels.Merge(e.Labels)
		}

		err := consumer.ConsumeV1(ctx, e)
		if err == nil {
			return
		}

		if ctx.Err() != nil {
			c.opts.Logger.Error("dropping entry, write did not succeed before shutdown", "err", err)
			return
		}

		if !client.IsRetryableErr(err) {
			c.opts.Logger.Error("dropping entry, write failed with a non retryable error", "err", err)
			return
		}

		// A stopped consumer has already been swapped out by the time Update
		// releases the lock, so there is no need to wait.
		// This makes delivery at-least-once: a fanout consumer enqueues to its
		// endpoints in order, so it can be stopped after some of them already
		// accepted the entry, and the retry hands it to those endpoints again.
		if errors.Is(err, loki.ErrConsumerStopped) {
			continue
		}

		// Retrying without a limit blocks the pipeline instead of dropping the entry,
		// a full WAL disk can recover on its own once old segments are cleaned up.
		if bo == nil {
			bo = backoff.New(ctx, backoff.Config{
				MinBackoff: 50 * time.Millisecond,
				MaxBackoff: 30 * time.Second,
			})
		}

		if c.retryWarning.Allow() {
			c.opts.Logger.Warn("failed to write entry, retrying", "attempt", bo.NumRetries()+1, "err", err)
		}
		bo.Wait()
	}
}

func validateConfigStabilityLevel(o component.Options, args Arguments) error {
	canUseExperimentalConfig := o.MinStability.Permits(featuregate.StabilityExperimental)
	if args.WAL.Enabled && !canUseExperimentalConfig {
		return errors.New("enabling wal requires stability.level flag to be experimental")
	}
	for _, e := range args.Endpoints {
		if e.QueueConfig != defaultQueueConfigArguments && !canUseExperimentalConfig {
			return errors.New("changing queue_config requires stability.level flag to be experimental")
		}
	}
	return nil
}
