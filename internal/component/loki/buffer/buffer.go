// Package buffer implements the loki.buffer component.
package buffer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/common/model"
	"go.uber.org/atomic"
	"golang.org/x/time/rate"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/logql"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/featuregate"
)

func init() {
	component.Register(component.Registration{
		Name:      "loki.buffer",
		Stability: featuregate.StabilityExperimental,
		Args:      Arguments{},
		Exports:   Exports{},

		Build: func(opts component.Options, args component.Arguments) (component.Component, error) {
			return New(opts, args.(Arguments))
		},
	})
}

// Exports holds the values exported by the loki.buffer component.
type Exports struct {
	Receiver loki.LogsReceiver `alloy:"receiver,attr"`
}

const (
	// defaultQueueSize is how many entries can wait to be written to disk
	// before new entries are dropped.
	defaultQueueSize = 10_000

	// liveQueueSize is how many entries matching a live activation can wait
	// in memory to be forwarded. Further entries wait in the spool on disk.
	liveQueueSize = 1_000

	partitionsDir = "partitions"

	// runningFile exists in the data directory while the component runs. If
	// it is there when the component starts, the last run didn't stop
	// cleanly.
	runningFile = "running"
)

var (
	_ component.Component       = (*Component)(nil)
	_ component.HealthComponent = (*Component)(nil)
)

// Component implements the loki.buffer component.
type Component struct {
	opts     component.Options
	metrics  *metrics
	receiver loki.LogsReceiver
	queue    chan loki.Entry
	live     chan liveEntry
	spool    *spool
	fanout   *loki.Fanout
	store    *stateStore
	limiter  *rate.Limiter

	// addedReplays counts the replays Update added, so counting can make way
	// for them.
	addedReplays atomic.Int64

	replayMaxBytes      atomic.Int64
	blockOnOverflow     atomic.Bool
	forwardDrainTimeout atomic.Int64
	replaySignal        chan struct{}
	spoolSignal         chan struct{}
	// roomFreed is signaled when the forwarder makes room in the spool or the
	// live queue for entries the writer holds.
	roomFreed chan struct{}

	// fwdPending counts forwarded entries by source until the forwarder adds
	// them to the store. Only the forwarder uses it.
	fwdPending map[entrySource]int64

	// warns limits how often disk errors are logged.
	warns warnLimiter

	// diskFree reads free disk space. Tests replace it.
	diskFree diskFreeFunc
	health   diskHealth

	// receiverLeftover is an entry runReceiver couldn't queue before it
	// stopped. The writer stores or forwards it in its final drain.
	receiverLeftover *loki.Entry

	// view is what the capture path reads for every entry. Update replaces
	// it as a whole.
	view atomic.Pointer[view]

	// captureMu serializes capturing entries with Update. Update swaps the
	// view and closes the active segments for new replays while holding it,
	// so every entry is either stored before a replay's cut or captured with
	// the view that forwards it, never both.
	captureMu sync.Mutex
	ws        *writerState

	// mu serializes Update and shutdown, and guards partitions.
	mu         sync.Mutex
	partitions map[string]*partition
	stopped    bool
}

// view is an immutable snapshot of the config the capture path needs.
type view struct {
	label      model.LabelName
	partitions map[string]*partition
	live       []liveActivation
}

// liveActivation forwards matching entries instead of storing them until
// until. id is stamped on forwarded entries when set, and label names the
// activation in metrics. partitions limits it to those partitions; nil means
// all of them.
type liveActivation struct {
	selector   logql.Selector
	from       time.Time
	until      time.Time
	id         string
	label      string
	partitions map[string]struct{}
}

// matchLive returns the live activation an entry of partition is forwarded
// for, or nil. When several match, the one with the earliest from wins, and
// then the smallest label; Update keeps live in that order.
func (v *view) matchLive(now time.Time, partition string, lbls model.LabelSet, line string) *liveActivation {
	for i := range v.live {
		act := &v.live[i]
		if !now.Before(act.until) {
			continue
		}
		if act.partitions != nil {
			if _, ok := act.partitions[partition]; !ok {
				continue
			}
		}
		if act.selector.Matches(lbls, line) {
			return act
		}
	}
	return nil
}

func (v *view) route(e loki.Entry) (name string, p *partition, lbls model.LabelSet, ok bool) {
	name = string(e.Labels[v.label])
	if p, ok = v.partitions[name]; !ok {
		return name, nil, nil, false
	}
	return name, p, withoutLabel(e.Labels, v.label), true
}

// New creates a new loki.buffer component.
func New(o component.Options, args Arguments) (*Component, error) {
	return newComponent(o, args, defaultQueueSize)
}

func newComponent(o component.Options, args Arguments, queueSize int) (*Component, error) {
	if o.DataPath == "" {
		return nil, errors.New("loki.buffer requires a data path")
	}

	store, err := loadState(filepath.Join(o.DataPath, stateFileName))
	if err != nil {
		// Starting with an empty state can replay an activation again, which
		// is better than not buffering at all.
		o.Logger.Warn("failed to load activation state, starting with an empty state", "err", err)
	}
	if _, err := os.Stat(filepath.Join(o.DataPath, runningFile)); err == nil {
		o.Logger.Warn("loki.buffer didn't stop cleanly last time; entries it hadn't written to disk yet may be lost")
		store.noteUncleanRestart()
	}

	c := &Component{
		opts:         o,
		metrics:      newMetrics(o.Registerer),
		receiver:     loki.NewLogsReceiver(loki.WithComponentID(o.ID)),
		queue:        make(chan loki.Entry, queueSize),
		live:         make(chan liveEntry, liveQueueSize),
		fanout:       loki.NewFanout(args.ForwardTo),
		store:        store,
		limiter:      rate.NewLimiter(rate.Limit(args.ReplayRateLimit), int(args.ReplayRateLimit)),
		replaySignal: make(chan struct{}, 1),
		ws:           newWriterState(),
		diskFree:     freeBytes,
		partitions:   map[string]*partition{},
	}
	registerActivationCollector(o.Registerer, store)

	if err := c.removeUnconfiguredPartitions(args); err != nil {
		return nil, err
	}

	if c.spool, err = openSpool(o.Logger, o.DataPath); err != nil {
		return nil, err
	}
	c.spoolSignal = make(chan struct{}, 1)
	c.roomFreed = make(chan struct{}, 1)

	if err := c.Update(args); err != nil {
		c.closePartitions()
		c.spool.close()
		return nil, err
	}

	o.OnStateChange(Exports{Receiver: c.receiver})
	return c, nil
}

// removeUnconfiguredPartitions deletes the data of partitions that were
// removed from the config while Alloy wasn't running.
func (c *Component) removeUnconfiguredPartitions(args Arguments) error {
	configured := make(map[string]struct{}, len(args.Partitions))
	for _, p := range args.Partitions {
		configured[p.Name] = struct{}{}
	}
	c.store.retainPartitionMeta(configured)

	dir := filepath.Join(c.opts.DataPath, partitionsDir)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if _, ok := configured[e.Name()]; ok {
			continue
		}
		c.opts.Logger.Info("deleting data of removed partition", "partition", e.Name())
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

// Run implements component.Component.
func (c *Component) Run(ctx context.Context) error {
	running := filepath.Join(c.opts.DataPath, runningFile)
	if err := os.WriteFile(running, nil, 0o644); err != nil {
		c.opts.Logger.Warn("failed to mark the data directory as in use; an unclean stop won't be detected", "err", err)
	}

	defer func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.stopped = true
		c.closePartitionsLocked()
		c.spool.close()
		c.syncPartitionMetaLocked()
		if err := c.store.save(); err != nil {
			c.opts.Logger.Warn("failed to save activation state", "err", err)
			return
		}
		if err := os.Remove(running); err != nil && !errors.Is(err, os.ErrNotExist) {
			c.opts.Logger.Warn("failed to mark the data directory as no longer in use", "err", err)
		}
	}()

	var wg sync.WaitGroup
	receiverDone := make(chan struct{})
	wg.Go(func() {
		defer close(receiverDone)
		c.runReceiver(ctx)
	})
	wg.Go(func() { c.runWriter(ctx, receiverDone) })
	wg.Go(func() { c.runForwarder(ctx) })
	wg.Go(func() { c.runReplay(ctx) })
	wg.Wait()

	c.drainForward()
	c.spoolLive()
	return nil
}

// Update implements component.Component.
func (c *Component) Update(args component.Arguments) error {
	newArgs := args.(Arguments)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return errors.New("component is stopped")
	}

	// Open new partitions first, so a failure leaves the running config
	// untouched.
	now := time.Now()
	opened := map[string]*partition{}
	for _, cfg := range newArgs.Partitions {
		if _, ok := c.partitions[cfg.Name]; ok {
			continue
		}
		dir := filepath.Join(c.opts.DataPath, partitionsDir, cfg.Name)
		meta, ok := c.store.partitionMeta(cfg.Name)
		if !ok {
			meta = partitionMetaFor(dir, now)
		}
		p, err := openPartition(c.opts.Logger, dir, cfg)
		if err != nil {
			// Keep the data of the others; they may hold entries from an
			// earlier run.
			for _, p := range opened {
				_ = p.close()
			}
			return err
		}
		if !ok {
			meta = c.store.createPartitionMeta(cfg.Name, meta)
		}
		p.setMeta(meta)
		opened[cfg.Name] = p
	}

	partitions := make(map[string]*partition, len(newArgs.Partitions))
	for _, cfg := range newArgs.Partitions {
		if p, ok := opened[cfg.Name]; ok {
			partitions[cfg.Name] = p
			continue
		}
		p := c.partitions[cfg.Name]
		p.setConfig(cfg)
		partitions[cfg.Name] = p
	}

	removed := make([]*partition, 0)
	for name, p := range c.partitions {
		if _, ok := partitions[name]; !ok {
			removed = append(removed, p)
		}
	}

	live := make([]liveActivation, 0, len(newArgs.Activations))
	for _, act := range newArgs.Activations {
		if !now.Before(act.Until) {
			continue
		}
		la := liveActivation{selector: act.Selector, from: act.From, until: act.Until, id: act.ID, label: act.ID}
		if la.label == "" {
			la.label = activationLabel("", identityKey(act))
		}
		if act.Partitions != nil {
			la.partitions = make(map[string]struct{}, len(act.Partitions))
			for _, name := range act.Partitions {
				la.partitions[name] = struct{}{}
			}
		}
		live = append(live, la)
	}
	slices.SortFunc(live, func(a, b liveActivation) int {
		if c := a.from.Compare(b.from); c != 0 {
			return c
		}
		return strings.Compare(a.label, b.label)
	})

	// Write pending entries, close the active segments for new replays and
	// swap the view without capturing anything in between. A new replay
	// then reads exactly the entries stored before the swap, and the new
	// view forwards the matching entries captured after it.
	c.captureMu.Lock()
	c.flushAll(c.ws)
	added, err := c.store.apply(now, newArgs.Activations, newArgs.Partitions, func(name string) int {
		cut, err := partitions[name].snapshot()
		if err != nil {
			// The replay closes the active segment itself later.
			c.opts.Logger.Warn("failed to close active segment for replay", "partition", name, "err", err)
			return -1
		}
		return cut
	})
	c.partitions = partitions
	c.view.Store(&view{
		label:      model.LabelName(newArgs.PartitionLabel),
		partitions: partitions,
		live:       live,
	})
	c.captureMu.Unlock()

	if err != nil {
		// The generations are applied in memory. Failing to persist them only
		// matters if Alloy restarts before the next successful write.
		c.noteDiskError(err)
		c.opts.Logger.Warn("failed to save activation state", "err", err)
	}

	// Removing a partition from the config deletes its data.
	for _, p := range removed {
		c.opts.Logger.Info("deleting data of removed partition", "partition", p.name)
		if err := p.remove(); err != nil {
			c.opts.Logger.Warn("failed to delete data of removed partition", "partition", p.name, "err", err)
		}
		c.metrics.deletePartition(p.name)
		c.store.deletePartitionMeta(p.name)
	}
	if err := c.store.saveIfDirty(); err != nil {
		c.noteDiskError(err)
		c.opts.Logger.Warn("failed to save activation state", "err", err)
	}

	c.limiter.SetLimit(rate.Limit(newArgs.ReplayRateLimit))
	c.limiter.SetBurst(int(newArgs.ReplayRateLimit))
	c.replayMaxBytes.Store(int64(newArgs.ReplayMaxBytes))
	c.blockOnOverflow.Store(newArgs.BlockOnOverflow)
	c.forwardDrainTimeout.Store(int64(newArgs.ForwardDrainTimeout))
	c.fanout.UpdateChildren(newArgs.ForwardTo)

	if added {
		c.addedReplays.Inc()
		c.signalReplay()
	}
	return nil
}

func (c *Component) signalReplay() {
	select {
	case c.replaySignal <- struct{}{}:
	default:
	}
}

func (c *Component) closePartitions() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closePartitionsLocked()
}

func (c *Component) closePartitionsLocked() {
	for _, p := range c.partitions {
		if err := p.close(); err != nil {
			c.opts.Logger.Warn("failed to close partition", "partition", p.name, "err", fmt.Errorf("close: %w", err))
		}
	}
}

// warnInterval is how often warnLimiter logs the same warning at most.
const warnInterval = time.Minute

// warnLimiter logs a warning at most once per warnInterval for each key, so a
// failing disk doesn't log for every entry. The zero value is ready to use.
type warnLimiter struct {
	mu   sync.Mutex
	last map[string]time.Time
}

func (w *warnLimiter) warn(logger *slog.Logger, key, msg string, args ...any) {
	w.mu.Lock()
	now := time.Now()
	if last, ok := w.last[key]; ok && now.Sub(last) < warnInterval {
		w.mu.Unlock()
		return
	}
	if w.last == nil {
		w.last = map[string]time.Time{}
	}
	w.last[key] = now
	w.mu.Unlock()

	logger.Warn(msg, args...)
}
