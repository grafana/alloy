package buffer

import (
	"context"
	"errors"
	"fmt"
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

var errReplaySend = errors.New("send replayed entry")

var errCountPaused = errors.New("counting paused for a new replay")

const reasonReplayMaxBytes = "replay_max_bytes"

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

// replayPending replays pending activations, oldest handoff first. Counting
// what replay_max_bytes left out waits until the replays that still send are
// done, and pauses when a new replay is added.
func (c *Component) replayPending(ctx context.Context) {
	for {
		for _, key := range c.store.pending() {
			if !c.store.capped(key) {
				_ = c.replayOne(ctx, key, false)
			}
			if ctx.Err() != nil {
				return
			}
		}
		paused := false
		for _, key := range c.store.pending() {
			if c.store.capped(key) && errors.Is(c.replayOne(ctx, key, true), errCountPaused) {
				paused = true
				break
			}
		}
		if !paused || ctx.Err() != nil {
			return
		}
	}
}

func (c *Component) replayOne(ctx context.Context, key string, count bool) error {
	err := c.replay(ctx, key, count)
	if err != nil && ctx.Err() == nil && !errors.Is(err, errCountPaused) {
		c.opts.Logger.Warn("replay failed, will retry", "replay", key, "err", err)
	}
	return err
}

// replay sends the entries of one replay that are still unsent. Once it
// reaches replay_max_bytes, it stops; called with count, it then counts the
// entries it didn't send.
func (c *Component) replay(ctx context.Context, key string, count bool) error {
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

	added := c.addedReplays.Load()
	paused := func() bool { return c.addedReplays.Load() != added }

	// Once the replay reaches replay_max_bytes, the rest of it only counts
	// the entries it would have sent.
	capped := false
	for _, name := range slices.Sorted(maps.Keys(r.Partitions)) {
		prog := r.Partitions[name]
		if prog.Done {
			continue
		}

		p := v.partitions[name]
		if p == nil || !sameIncarnation(prog.Incarnation, p.getMeta().Incarnation) {
			// The partition was removed along with its data, and maybe added
			// again since the handoff.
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

		if (capped || prog.Capped) && !count {
			capped = true
			continue
		}

		var err error
		capped, err = c.replayPartition(ctx, r, name, prog, p, earlier, save, capped || prog.Capped, paused)
		if err != nil {
			save(true)
			return err
		}
		if !capped {
			prog.Done = true
			save(true)
		}
	}

	if capped {
		if !count {
			return nil
		}
		var unsent int64
		for _, prog := range r.Partitions {
			unsent += prog.Lost[reasonReplayMaxBytes]
		}
		r.Status = statusCapped
		save(true)
		c.opts.Logger.Warn("replay stopped at replay_max_bytes", "replay", key, "replayed_bytes", r.ReplayedBytes, "unsent_entries", unsent)
		return nil
	}

	r.Status = statusDone
	save(true)
	c.opts.Logger.Info("replay finished", "replay", key, "replayed_bytes", r.ReplayedBytes)
	return nil
}

// replayPartition sends the entries of one partition that were stored before
// the cut, are within the replay window and match the selector, oldest
// segment first, and stops when the replay reaches replay_max_bytes. When
// counting is set, it sends nothing and counts the entries it would have sent
// as lost instead, from where it stopped counting last time; it stops when
// paused reports true. It reports whether the replay reached
// replay_max_bytes.
func (c *Component) replayPartition(
	ctx context.Context,
	r *replayState,
	name string,
	prog *partitionProgress,
	p *partition,
	earlier []*replayState,
	save func(force bool),
	counting bool,
	paused func() bool,
) (bool, error) {
	// cover moves the coverage start to t if that is later. The replay only
	// covers what was captured before the handoff, even when eviction moved
	// on past the cut.
	cover := func(t time.Time) {
		prog.CoverageStart = latest(prog.CoverageStart, t)
		if prog.CoverageStart.After(r.Handoff) {
			prog.CoverageStart = r.Handoff
		}
	}

	segs, err := listSegments(p.dir)
	if err != nil {
		return counting, err
	}
	m := p.getMeta()
	start := r.windowStart(prog)

	// lose moves the coverage start to t, the newest capture time of
	// entries that are gone. What was captured before the previous
	// generation's handoff was that generation's to send, and its coverage
	// already counts what it missed.
	prev := previousCoverage(earlier, r, name, m.Incarnation)
	lose := func(t time.Time) {
		if prev != nil && !t.After(prev.handoff) {
			return
		}
		cover(t)
	}
	if prog.CoverageStart.IsZero() {
		// The partition holds everything it captured since it was created
		// and since its last eviction.
		cover(start)
		if prev != nil {
			cover(prev.coverage)
		}
		lose(latest(m.CreatedAt, m.EvictedThrough))
	}

	if counting && !prog.Counted {
		prog.Counted = true
		prog.CountSegment, prog.CountRecord = prog.Segment, prog.Record
	}
	seg, from := prog.Segment, prog.Record
	if counting {
		seg, from = prog.CountSegment, prog.CountRecord
	}
	moveTo := func(s, rec int) {
		seg, from = s, rec
		if counting {
			prog.CountSegment, prog.CountRecord = s, rec
		} else {
			prog.Segment, prog.Record, prog.Offset = s, rec, 0
		}
	}

	for _, s := range segs {
		if s.index >= prog.Cut {
			break
		}
		if s.index < seg {
			continue
		}
		if s.index > seg {
			// The segments in between were removed before the replay read
			// them.
			lose(p.getMeta().EvictedThrough)
			moveTo(s.index, 0)
		}

		if counting {
			if paused() {
				save(true)
				return true, errCountPaused
			}
			// Counting reads everything left in the window, so it is limited
			// too, by bytes on disk.
			if err := c.waitRead(ctx, s.size); err != nil {
				return true, err
			}
		}

		err := readSegment(p.dir, s.index, func(rec int, streams []stream) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if rec < from {
				return nil
			}
			// The first Offset entries of the record the replay stopped in
			// were sent.
			offset := 0
			if s.index == prog.Segment && rec == prog.Record {
				offset = prog.Offset
			}
			var lost int64
			i := -1
			for _, st := range streams {
				for _, e := range st.entries {
					i++
					if i < offset {
						continue
					}
					if e.Timestamp.Before(start) {
						continue
					}
					if !r.selector.Matches(st.labels, e.Line) {
						continue
					}
					if replayedBefore(earlier, name, m.Incarnation, s.index, rec, i, st.labels, e) {
						if !counting {
							c.metrics.skippedEntries.WithLabelValues(name).Inc()
						}
						continue
					}
					if counting {
						lost++
						continue
					}

					err := c.send(ctx, r, name, prog, st.labels, e)
					if errors.Is(err, errReplayCapped) {
						prog.Capped, prog.Offset = true, i
						return err
					}
					if err != nil {
						prog.Offset = i
						return fmt.Errorf("%w: %w", errReplaySend, err)
					}
				}
			}
			if counting {
				if lost > 0 {
					if prog.Lost == nil {
						prog.Lost = map[string]int64{}
					}
					prog.Lost[reasonReplayMaxBytes] += lost
				}
				prog.CountSegment, prog.CountRecord = s.index, rec+1
			} else {
				prog.Record, prog.Offset = rec+1, 0
			}
			save(false)
			return nil
		})

		switch {
		case err == nil:
		case errors.Is(err, errReplayCapped):
			save(true)
			return true, nil
		case errors.Is(err, errReplaySend):
			// The retry resumes at the entry that failed.
			return counting, err
		case errors.Is(err, os.ErrNotExist):
			// The segment was removed after it was listed, so the replay
			// misses what it captured.
			lose(s.mtime)
		case ctx.Err() != nil:
			return counting, err
		default:
			c.metrics.unreadableSegments.WithLabelValues(name).Inc()
			c.opts.Logger.Warn("skipping the unreadable rest of a segment", "partition", name, "segment", s.index, "err", err)
		}
		moveTo(s.index+1, 0)
	}
	if seg < prog.Cut {
		// The segments from seg up to the cut were removed before the replay
		// read them.
		lose(p.getMeta().EvictedThrough)
	}
	return counting, nil
}

// generationCoverage is what an earlier generation of an activation covered
// in a partition.
type generationCoverage struct {
	handoff  time.Time
	coverage time.Time
}

// previousCoverage returns what the newest earlier generation of r's
// activation covered in partition, or nil if none reached it.
func previousCoverage(earlier []*replayState, r *replayState, partition string, incarnation int64) *generationCoverage {
	var best *replayState
	for _, o := range earlier {
		if o.Identity != r.Identity || o.Generation >= r.Generation {
			continue
		}
		op := o.Partitions[partition]
		if op == nil || op.CoverageStart.IsZero() || !sameIncarnation(op.Incarnation, incarnation) {
			continue
		}
		if best == nil || o.Generation > best.Generation {
			best = o
		}
	}
	if best == nil {
		return nil
	}
	return &generationCoverage{handoff: best.Handoff, coverage: best.Partitions[partition].CoverageStart}
}

func latest(times ...time.Time) time.Time {
	var out time.Time
	for _, t := range times {
		if t.After(out) {
			out = t
		}
	}
	return out
}

// send rate limits and forwards one replayed entry.
func (c *Component) send(ctx context.Context, r *replayState, partition string, prog *partitionProgress, lbls model.LabelSet, e push.Entry) error {
	size := entrySize(lbls, e)
	if r.ReplayedBytes+int64(size) > c.replayMaxBytes.Load() {
		return errReplayCapped
	}
	if err := c.limiter.WaitN(ctx, min(size, c.limiter.Burst())); err != nil {
		return err
	}

	meta := make(push.LabelsAdapter, 0, len(e.StructuredMetadata)+2)
	meta = append(meta, e.StructuredMetadata...)
	meta = append(meta, push.LabelAdapter{Name: ReplayedMetadataName, Value: partition})
	if r.ID != "" {
		i := slices.IndexFunc(meta, func(l push.LabelAdapter) bool { return l.Name == ActivationMetadataName })
		if i >= 0 {
			meta[i].Value = r.ID
		} else {
			meta = append(meta, push.LabelAdapter{Name: ActivationMetadataName, Value: r.ID})
		}
	}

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
	prog.ReplayedEntries++
	c.metrics.flushedEntries.WithLabelValues(partition).Inc()
	c.metrics.flushedBytes.WithLabelValues(partition).Add(float64(size))
	return nil
}

// replayedBefore reports whether an earlier replay already sent the entry at
// index entry of record rec of segment seg of partition, whose current
// incarnation is incarnation.
func replayedBefore(earlier []*replayState, partition string, incarnation int64, seg, rec, entry int, lbls model.LabelSet, e push.Entry) bool {
	for _, o := range earlier {
		op := o.Partitions[partition]
		if op == nil || op.Cut < 0 || seg >= op.Cut || !sameIncarnation(op.Incarnation, incarnation) {
			continue
		}
		if !op.Done && !sentBefore(op, seg, rec, entry) {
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

// sentBefore reports whether an unfinished replay already passed the entry
// at index entry of record rec of segment seg. A replay that stopped in the
// middle of a record sent its first Offset entries.
func sentBefore(op *partitionProgress, seg, rec, entry int) bool {
	switch {
	case seg != op.Segment:
		return seg < op.Segment
	case rec != op.Record:
		return rec < op.Record
	default:
		return entry < op.Offset
	}
}

// cutPartition writes pending entries and closes the active segment of p. It
// returns the index of the first segment written after the cut.
func (c *Component) cutPartition(p *partition) (int, error) {
	c.captureMu.Lock()
	defer c.captureMu.Unlock()
	c.flushAll(c.ws)
	return p.snapshot()
}

// waitRead waits until replay_rate_limit allows reading n bytes of segments.
func (c *Component) waitRead(ctx context.Context, n int64) error {
	for n > 0 {
		k := min(n, int64(c.limiter.Burst()))
		if err := c.limiter.WaitN(ctx, int(k)); err != nil {
			return err
		}
		n -= k
	}
	return nil
}
