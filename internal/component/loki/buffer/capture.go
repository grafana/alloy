package buffer

import (
	"context"
	"errors"
	"syscall"
	"time"

	"github.com/prometheus/common/model"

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

// runReceiver drains the exported receiver as fast as possible. Upstream
// fanouts send to their receivers one after another, so blocking here would
// slow down every sibling of this component. Entries that don't fit in the
// queue are dropped.
func (c *Component) runReceiver(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case e := <-c.receiver.Chan():
			select {
			case c.queue <- e:
			default:
				c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull).Inc()
			}
		}
	}
}

// writerState is the state of the capture path. It is guarded by
// Component.captureMu.
type writerState struct {
	pending map[*partition]*batch

	// Ingest rate tracking for effective retention.
	written   map[*partition]int64
	rates     map[*partition]float64
	lastWarn  map[*partition]time.Time
	lastEvict time.Time
}

func newWriterState() *writerState {
	return &writerState{
		pending:   map[*partition]*batch{},
		written:   map[*partition]int64{},
		rates:     map[*partition]float64{},
		lastWarn:  map[*partition]time.Time{},
		lastEvict: time.Now(),
	}
}

// runWriter batches queued entries per partition and appends them to disk.
// It also evicts old data.
func (c *Component) runWriter(ctx context.Context) {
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
		select {
		case <-ctx.Done():
			// Write what is already queued, without waiting for more.
			locked(func(ws *writerState) {
				for range len(c.queue) {
					c.capture(ws, <-c.queue)
				}
				c.flushAll(ws)
			})
			return

		case e := <-c.queue:
			locked(func(ws *writerState) { c.capture(ws, e) })

		case <-flushTicker.C:
			locked(c.flushAll)

		case <-evictTicker.C:
			locked(func(ws *writerState) {
				c.flushAll(ws)
				c.evictAll(ws, time.Now())
			})
		}
	}
}

// liveEntry is an entry to forward because it matches a live activation.
type liveEntry struct {
	partition string
	entry     loki.Entry
}

// runForwarder sends entries that match a live activation to forward_to. It
// runs apart from the writer, so a slow receiver only fills the live queue.
func (c *Component) runForwarder(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case le := <-c.live:
			// NOTE: the only error we can get is context.Canceled.
			if err := c.fanout.Send(ctx, le.entry); err != nil {
				return
			}
			c.metrics.forwardedEntries.WithLabelValues(le.partition).Inc()
			c.metrics.forwardedBytes.WithLabelValues(le.partition).Add(float64(le.entry.Size()))
		}
	}
}

// capture adds e to the pending batch of its partition, or queues it for
// forwarding if it matches a live activation. c.captureMu must be held.
func (c *Component) capture(ws *writerState, e loki.Entry) {
	v := c.view.Load()

	name := string(e.Labels[v.label])
	p, ok := v.partitions[name]
	if !ok {
		c.metrics.droppedEntries.WithLabelValues("", reasonUnknownPartition).Inc()
		return
	}

	lbls := withoutLabel(e.Labels, v.label)

	// Entries that match a live activation go to forward_to right away
	// instead of waiting for a replay. They keep everything they were
	// received with except the partition label, and get no replay marker.
	if len(v.live) > 0 {
		now := time.Now()
		for _, act := range v.live {
			if now.Before(act.until) && act.selector.Matches(lbls, e.Line) {
				c.forward(name, lbls, e)
				return
			}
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

func (c *Component) flushAll(ws *writerState) {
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

	err := p.append(b)
	switch {
	case err == nil:
		c.metrics.capturedEntries.WithLabelValues(p.name).Add(float64(n))
		c.metrics.capturedBytes.WithLabelValues(p.name).Add(float64(b.bytes))
		ws.written[p] += int64(b.bytes)
	case errors.Is(err, errPartitionClosed):
		// The partition was removed while the batch was pending.
	case errors.Is(err, syscall.ENOSPC):
		c.metrics.droppedEntries.WithLabelValues(p.name, reasonDiskFull).Add(float64(n))
	default:
		c.metrics.droppedEntries.WithLabelValues(p.name, reasonWriteError).Add(float64(n))
		c.opts.Logger.Warn("failed to write entries to partition", "partition", p.name, "err", err)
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

// forward queues e for the forwarder without blocking the writer.
func (c *Component) forward(partition string, lbls model.LabelSet, e loki.Entry) {
	fwd := e
	fwd.Labels = lbls
	select {
	case c.live <- liveEntry{partition: partition, entry: fwd}:
	default:
		c.metrics.droppedEntries.WithLabelValues(partition, reasonLiveQueueFull).Inc()
	}
}
