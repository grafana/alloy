package buffer

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/common/loki"
)

const (
	// replayRetryInterval is how often a failed replay is retried.
	replayRetryInterval = 10 * time.Second

	// progressSaveInterval limits how often replay progress is written to
	// the state file. A crash can replay entries sent since the last write
	// again.
	progressSaveInterval = time.Second
)

var errReplayCapped = errors.New("replay reached replay_max_bytes")

// runReplay replays pending activations one at a time, oldest handoff first.
func (c *Component) runReplay(ctx context.Context) {
	retry := time.NewTicker(replayRetryInterval)
	defer retry.Stop()

	for {
		c.replayPending(ctx)
		select {
		case <-ctx.Done():
			return
		case <-c.replaySignal:
		case <-retry.C:
		}
	}
}

func (c *Component) replayPending(ctx context.Context) {
	for _, key := range c.store.pending() {
		if err := c.replay(ctx, key); err != nil {
			if ctx.Err() != nil {
				return
			}
			c.opts.Logger.Warn("replay failed, will retry", "replay", key, "err", err)
		}
	}
}

// replay sends the entries of one replay that are still unsent.
func (c *Component) replay(ctx context.Context, key string) error {
	r, ok := c.store.replay(key)
	if !ok {
		return nil
	}
	earlier := c.store.earlier(key)
	v := c.view.Load()

	lastSave := time.Now()
	save := func(force bool) {
		persist := force || time.Since(lastSave) >= progressSaveInterval
		if persist {
			lastSave = time.Now()
		}
		if err := c.store.update(key, r, persist); err != nil {
			c.noteDiskError(err)
			c.warns.warn(c.opts.Logger, "replay-save", "failed to save replay progress", "replay", key, "err", err)
		}
	}

	for _, name := range slices.Sorted(maps.Keys(r.Partitions)) {
		prog := r.Partitions[name]
		if prog.Done {
			continue
		}

		p := v.partitions[name]
		if p == nil {
			// The partition was removed along with its data.
			prog.Done = true
			save(true)
			continue
		}

		if prog.Cut < 0 {
			// Update couldn't close the active segment at the handoff. Close
			// it now; the cut then also covers entries stored since.
			cut, err := c.cutPartition(p)
			if err != nil {
				return err
			}
			prog.Cut = cut
			save(true)
		}

		err := c.replayPartition(ctx, r, name, prog, p.dir, earlier, save)
		if errors.Is(err, errReplayCapped) {
			r.Status = statusCapped
			save(true)
			c.opts.Logger.Warn("replay stopped at replay_max_bytes", "replay", key, "partition", name, "replayed_bytes", r.ReplayedBytes)
			return nil
		}
		if err != nil {
			save(true)
			return err
		}
		prog.Done = true
		save(true)
	}

	r.Status = statusDone
	save(true)
	c.opts.Logger.Info("replay finished", "replay", key, "replayed_bytes", r.ReplayedBytes)
	return nil
}

// replayPartition sends the entries of one partition that were stored before
// the cut, are at most the lookback older than the handoff, and match the
// selector, oldest segment first.
func (c *Component) replayPartition(
	ctx context.Context,
	r *replayState,
	name string,
	prog *partitionProgress,
	dir string,
	earlier []*replayState,
	save func(force bool),
) error {

	segs, err := listSegments(dir)
	if err != nil {
		return err
	}
	start := r.windowStart(prog)

	for _, s := range segs {
		if s.index >= prog.Cut {
			break
		}
		if s.index < prog.Segment {
			continue
		}
		if s.index > prog.Segment {
			prog.Segment = s.index
			prog.Record = 0
		}

		err := readSegment(dir, s.index, func(rec int, streams []stream) error {
			if rec < prog.Record {
				return nil
			}
			for _, st := range streams {
				for _, e := range st.entries {
					if e.Timestamp.Before(start) {
						continue
					}
					if !r.selector.Matches(st.labels, e.Line) {
						continue
					}
					if replayedBefore(earlier, name, s.index, rec, st.labels, e) {
						c.metrics.skippedEntries.WithLabelValues(name).Inc()
						continue
					}
					if err := c.send(ctx, r, name, st.labels, e); err != nil {
						return err
					}
				}
			}
			prog.Record = rec + 1
			save(false)
			return nil
		})

		switch {
		case err == nil, errors.Is(err, os.ErrNotExist):
			// A missing segment was evicted after it was listed.
		case errors.Is(err, errReplayCapped), ctx.Err() != nil:
			return err
		default:
			c.opts.Logger.Warn("skipping the unreadable rest of a segment", "partition", name, "segment", s.index, "err", err)
		}
		prog.Segment = s.index + 1
		prog.Record = 0
	}
	return nil
}

// send rate limits and forwards one replayed entry.
func (c *Component) send(ctx context.Context, r *replayState, partition string, lbls model.LabelSet, e push.Entry) error {
	size := entrySize(lbls, e)
	if r.ReplayedBytes+int64(size) > c.replayMaxBytes.Load() {
		return errReplayCapped
	}
	if err := c.limiter.WaitN(ctx, min(size, c.limiter.Burst())); err != nil {
		return err
	}

	meta := make(push.LabelsAdapter, 0, len(e.StructuredMetadata)+1)
	meta = append(meta, e.StructuredMetadata...)
	meta = append(meta, push.LabelAdapter{Name: ReplayedMetadataName, Value: partition})

	// Clone the labels, as entries of a stream share the decoded label set
	// and receivers may hold on to it.
	entry := loki.NewEntry(lbls.Clone(), push.Entry{
		Timestamp:          e.Timestamp,
		Line:               e.Line,
		StructuredMetadata: meta,
	})
	if err := c.fanout.Send(ctx, entry); err != nil {
		return err
	}

	r.ReplayedBytes += int64(size)
	c.metrics.flushedEntries.WithLabelValues(partition).Inc()
	c.metrics.flushedBytes.WithLabelValues(partition).Add(float64(size))
	return nil
}

// replayedBefore reports whether an earlier replay already sent the entry at
// record rec of segment seg of partition.
func replayedBefore(earlier []*replayState, partition string, seg, rec int, lbls model.LabelSet, e push.Entry) bool {
	for _, o := range earlier {
		op := o.Partitions[partition]
		if op == nil || op.Cut < 0 || seg >= op.Cut {
			continue
		}
		if !op.Done && (seg > op.Segment || (seg == op.Segment && rec >= op.Record)) {
			continue
		}
		if e.Timestamp.Before(o.windowStart(op)) {
			continue
		}
		if o.selector.Matches(lbls, e.Line) {
			return true
		}
	}
	return false
}

// cutPartition writes pending entries and closes the active segment of p. It
// returns the index of the first segment written after the cut.
func (c *Component) cutPartition(p *partition) (int, error) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	c.flushAll(c.ws)
	return p.snapshot()
}
