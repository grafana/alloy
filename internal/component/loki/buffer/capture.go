package buffer

import (
	"context"
	"errors"
	"syscall"
	"time"

	"github.com/grafana/loki/pkg/push"

	"github.com/grafana/alloy/internal/component/common/loki"
)

const (
	flushInterval = time.Second
	evictInterval = 5 * time.Second

	// retentionWarnInterval limits how often the effective retention warning
	// is logged for a partition.
	retentionWarnInterval = 10 * time.Minute

	// rateSmoothing is the weight of the newest sample in the ingest rate
	// moving average.
	rateSmoothing = 0.3
)

// runReceiver moves entries from the exported receiver to the queue. When
// the queue is full, it waits for space if block_on_overflow is set, which
// slows down upstream components the way loki.write does. Otherwise it drops
// the entry.
func (c *Component) runReceiver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.receiver.Chan():
			if !c.blockOnOverflow.Load() {
				select {
				case c.queue <- e:
				default:
					c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull).Inc()
					c.noteLostToQueue(e)
				}
				continue
			}

			select {
			case c.queue <- e:
			case <-ctx.Done():
				c.receiverLeftover = &e
				return
			}
		}
	}
}

// writerState is the state of the capture path. It is guarded by
// Component.captureMu.
type writerState struct {
	pending map[*partition]*batch

	// spool holds entries to forward that didn't fit in the live queue.
	spool *batch

	// final is set for the last drain before the writer stops. Entries are
	// then spooled even if the spool is full, since nothing else keeps them.
	final bool

	// Ingest rate tracking for effective retention.
	written   map[*partition]int64
	rates     map[*partition]float64
	lastWarn  map[*partition]time.Time
	lastEvict time.Time
}

func newWriterState() *writerState {
	return &writerState{
		pending:   map[*partition]*batch{},
		spool:     newBatch(),
		written:   map[*partition]int64{},
		rates:     map[*partition]float64{},
		lastWarn:  map[*partition]time.Time{},
		lastEvict: time.Now(),
	}
}

// runWriter batches queued entries per partition and appends them to disk.
// It also evicts old data. receiverDone is closed when runReceiver returns.
func (c *Component) runWriter(ctx context.Context, receiverDone <-chan struct{}) {
	flushTicker := time.NewTicker(flushInterval)
	defer flushTicker.Stop()
	evictTicker := time.NewTicker(evictInterval)
	defer evictTicker.Stop()

	locked := func(fn func(ws *writerState)) {
		c.captureMu.Lock()
		defer c.captureMu.Unlock()
		fn(c.ws)
	}

	for {
		// While entries to forward wait for space in the spool, stop taking
		// new entries so that block_on_overflow slows down the senders.
		queue := c.queue
		if c.spool.full.Load() {
			queue = nil
		}

		select {
		case <-ctx.Done():
			// Write what is already queued. Waiting for the receiver first
			// makes sure it doesn't queue an entry after the last drain.
			<-receiverDone
			locked(func(ws *writerState) {
				ws.final = true
				for range len(c.queue) {
					c.capture(ws, <-c.queue)
				}
				if c.receiverLeftover != nil {
					c.capture(ws, *c.receiverLeftover)
				}
				c.flushAll(ws)
			})
			return

		case e := <-queue:
			locked(func(ws *writerState) { c.capture(ws, e) })

		case <-flushTicker.C:
			locked(c.flushAll)

		case <-c.roomFreed:
			locked(c.flushWriterSpool)

		case <-evictTicker.C:
			locked(func(ws *writerState) {
				c.flushAll(ws)
				c.evictAll(ws, time.Now())
			})
			c.saveState()
		}
	}
}

func (c *Component) noteLostToQueue(e loki.Entry) {
	v := c.view.Load()
	if v == nil || len(v.live) == 0 {
		return
	}
	name, _, lbls, ok := v.route(e)
	if !ok {
		return
	}
	if act := v.matchLive(time.Now(), name, lbls, e.Line); act != nil {
		c.store.addForwardLost(act.label, name, reasonQueueFull, 1)
	}
}

// saveState writes the state file if anything changed, so forwarding counts
// and evictions survive a crash.
func (c *Component) saveState() {
	// updatePartitionMeta can't recreate the meta of a partition Update just
	// removed, so this doesn't need c.mu.
	for _, p := range c.view.Load().partitions {
		c.store.updatePartitionMeta(p.name, p.getMeta())
	}

	if err := c.store.saveIfDirty(); err != nil {
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "state-save", "failed to save activation state", "err", err)
	}
}

func (c *Component) syncPartitionMetaLocked() {
	for name, p := range c.partitions {
		c.store.updatePartitionMeta(name, p.getMeta())
	}
}

// capture adds e to the pending batch of its partition, or hands it to the
// forwarder if it matches a live activation. c.captureMu must be held.
func (c *Component) capture(ws *writerState, e loki.Entry) {
	v := c.view.Load()

	name, p, lbls, ok := v.route(e)
	if !ok {
		c.metrics.droppedEntries.WithLabelValues("", reasonUnknownPartition).Inc()
		return
	}

	// Entries that match a live activation go to forward_to instead of
	// waiting for a replay. They keep everything they were received with
	// except the partition label, and get no replay marker.
	if len(v.live) > 0 {
		if act := v.matchLive(time.Now(), name, lbls, e.Line); act != nil {
			if act.id != "" {
				e.StructuredMetadata = withMetadata(e.StructuredMetadata, ActivationMetadataName, act.id)
			}
			c.forward(ws, name, act.label, lbls, e)
			return
		}
	}

	b, ok := ws.pending[p]
	if !ok {
		b = newBatch()
		ws.pending[p] = b
	}
	b.add(lbls, e.Entry)

	if b.bytes >= p.batchBytes {
		c.flush(ws, p, b)
	}
}

// withMetadata returns a copy of meta with name set to value. The input is
// shared with other receivers of the same fanout, so it must not be modified.
func withMetadata(meta push.LabelsAdapter, name, value string) push.LabelsAdapter {
	out := make(push.LabelsAdapter, 0, len(meta)+1)
	out = append(out, meta...)
	for i := range out {
		if out[i].Name == name {
			out[i].Value = value
			return out
		}
	}
	return append(out, push.LabelAdapter{Name: name, Value: value})
}

func (c *Component) flushAll(ws *writerState) {
	c.flushWriterSpool(ws)

	v := c.view.Load()
	for p, b := range ws.pending {
		if v.partitions[p.name] != p {
			// The partition was removed.
			delete(ws.pending, p)
			continue
		}
		c.flush(ws, p, b)
	}
}

func (c *Component) flush(ws *writerState, p *partition, b *batch) {
	n := b.len()
	if n == 0 {
		return
	}
	defer b.reset()

	c.makeRoom(p.dir, p.segmentSize, []*partition{p})
	err := p.append(b)
	switch {
	case err == nil:
		c.metrics.capturedEntries.WithLabelValues(p.name).Add(float64(n))
		c.metrics.capturedBytes.WithLabelValues(p.name).Add(float64(b.bytes))
		ws.written[p] += int64(b.bytes)
	case errors.Is(err, errPartitionClosed):
		// The partition was removed while the batch was pending.
	case errors.Is(err, syscall.ENOSPC):
		// makeRoom couldn't free enough. These are lines a drop rule already
		// removed, so dropping them only leaves a gap in what a later replay
		// can send. Blocking instead would let a full disk stall the whole
		// pipeline.
		c.metrics.droppedEntries.WithLabelValues(p.name, reasonDiskFull).Add(float64(n))
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "partition-write:"+p.name, "dropping entries for partition: the disk is full", "partition", p.name, "err", err)
	default:
		c.metrics.droppedEntries.WithLabelValues(p.name, reasonWriteError).Add(float64(n))
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "partition-write:"+p.name, "dropping entries for partition: failed to write them", "partition", p.name, "err", err)
	}
}

// evictAll enforces max_bytes and max_age on every partition and updates the
// size and retention metrics.
func (c *Component) evictAll(ws *writerState, now time.Time) {
	elapsed := now.Sub(ws.lastEvict).Seconds()
	ws.lastEvict = now

	v := c.view.Load()
	for _, p := range v.partitions {
		size, err := p.evict(now)
		if err != nil {
			if !errors.Is(err, errPartitionClosed) {
				c.opts.Logger.Warn("failed to evict old entries", "partition", p.name, "err", err)
			}
			continue
		}
		c.metrics.bytes.WithLabelValues(p.name).Set(float64(size))

		if elapsed > 0 {
			sample := float64(ws.written[p]) / elapsed
			ws.rates[p] = rateSmoothing*sample + (1-rateSmoothing)*ws.rates[p]
		}
		ws.written[p] = 0

		cfg := p.config()
		retention := effectiveRetention(cfg, ws.rates[p])
		c.metrics.effectiveRetention.WithLabelValues(p.name).Set(retention.Seconds())

		if retention < cfg.Lookback && now.Sub(ws.lastWarn[p]) > retentionWarnInterval {
			ws.lastWarn[p] = now
			c.opts.Logger.Warn("partition retains less than its lookback; increase max_bytes or reduce the volume sent to it",
				"partition", p.name, "effective_retention", retention, "lookback", cfg.Lookback, "max_bytes", cfg.MaxBytes)
		}
	}

	// Forget state of removed partitions.
	for p := range ws.rates {
		if v.partitions[p.name] != p {
			delete(ws.rates, p)
			delete(ws.written, p)
			delete(ws.lastWarn, p)
		}
	}
}

// effectiveRetention estimates how far back a partition holds entries at
// the given ingest rate in bytes per second.
func effectiveRetention(cfg PartitionArguments, bytesPerSecond float64) time.Duration {
	if bytesPerSecond <= 0 {
		return cfg.MaxAge
	}
	byBytes := time.Duration(float64(cfg.MaxBytes) / bytesPerSecond * float64(time.Second))
	return min(cfg.MaxAge, byBytes)
}
