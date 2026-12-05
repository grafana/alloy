package buffer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/alecthomas/units"
	"github.com/natefinch/atomic"
	"github.com/prometheus/common/model"
	uatomic "go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
)

const (
	spoolDir        = "forward"
	spoolCursorFile = "forward.json"

	// spoolMaxBytes bounds the disk space used by entries waiting to be
	// forwarded.
	spoolMaxBytes = 256 * units.MiB

	// spoolPartitionLabel carries the partition of a spooled entry. It is
	// removed before the entry is forwarded.
	spoolPartitionLabel model.LabelName = "__loki_buffer_partition__"

	// spoolActivationLabel carries the label of the activation a spooled
	// entry is forwarded for. It is removed before the entry is forwarded.
	spoolActivationLabel model.LabelName = "__loki_buffer_activation__"
)

var errSpoolFull = errors.New("forward spool is full")

// spoolMode says what flushSpool does when the spool is full.
type spoolMode int

const (
	// spoolDrop drops the entries.
	spoolDrop spoolMode = iota
	// spoolKeep keeps the entries in the batch to try again later.
	spoolKeep
	// spoolForce writes the entries anyway.
	spoolForce
)

// liveEntry is an entry to forward because it matches a live activation.
// activation is the label the activation is counted under.
type liveEntry struct {
	partition  string
	activation string
	entry      loki.Entry
}

// forward hands e to the forwarder without blocking the writer. If the live
// queue is full, e waits in the spool on disk instead. c.captureMu must be
// held.
func (c *Component) forward(ws *writerState, partition, activation string, lbls model.LabelSet, e loki.Entry) {
	fwd := e
	fwd.Labels = lbls
	select {
	case c.live <- liveEntry{partition: partition, activation: activation, entry: fwd}:
	default:
		ws.spool.add(spoolLabels(lbls, partition, activation), e.Entry)
		if ws.spool.bytes >= c.spool.p.batchBytes {
			c.flushWriterSpool(ws)
		}
	}
}

// flushWriterSpool hands the writer's pending spool batch to the live queue
// while it has room, and writes the rest to the spool. If the spool can't
// take them, because it is full or writing fails, and block_on_overflow is
// set, the entries stay pending in memory and the writer stops taking new
// entries until the forwarder makes room.
func (c *Component) flushWriterSpool(ws *writerState) {
	mode := spoolDrop
	switch {
	case ws.final:
		mode = spoolForce
	case c.blockOnOverflow.Load():
		mode = spoolKeep
	}
	c.moveToLive(ws.spool)
	c.spool.full.Store(!c.flushSpool(ws.spool, mode))
}

// moveToLive moves entries from b to the live queue while it has room.
func (c *Component) moveToLive(b *batch) {
	if b.len() == 0 || len(c.live) == cap(c.live) {
		return
	}

	rest := newBatch()
	full := false
	for _, s := range b.streams {
		lbls, partition, activation := splitSpoolLabels(s.labels)
		for _, e := range s.entries {
			if !full {
				select {
				case c.live <- liveEntry{partition: partition, activation: activation, entry: loki.NewEntry(lbls.Clone(), e)}:
					continue
				default:
					full = true
				}
			}
			rest.add(s.labels, e)
		}
	}
	*b = *rest
}

func spoolLabels(lbls model.LabelSet, partition, activation string) model.LabelSet {
	out := lbls.Clone()
	out[spoolPartitionLabel] = model.LabelValue(partition)
	if activation != "" {
		out[spoolActivationLabel] = model.LabelValue(activation)
	}
	return out
}

func splitSpoolLabels(lbls model.LabelSet) (model.LabelSet, string, string) {
	out := make(model.LabelSet, len(lbls))
	for k, v := range lbls {
		if k != spoolPartitionLabel && k != spoolActivationLabel {
			out[k] = v
		}
	}
	return out, string(lbls[spoolPartitionLabel]), string(lbls[spoolActivationLabel])
}

// flushSpool appends b to the spool and resets it. It returns false if the
// spool can't take b and mode is spoolKeep, in which case b is kept as it is.
func (c *Component) flushSpool(b *batch, mode spoolMode) bool {
	if b.len() == 0 {
		return true
	}

	// Entries to forward matter more than buffered history, so they may take
	// space from any partition.
	c.makeRoom(c.spool.p.dir, c.spool.p.segmentSize, c.partitionList())

	counts := entriesBySource(b)
	err := c.spool.append(b, mode == spoolForce)
	if err != nil && mode == spoolKeep {
		if !errors.Is(err, errSpoolFull) {
			c.noteDiskError(err)
			c.warns.warn(c.opts.Logger, "spool-write", "failed to write entries to the forward spool, keeping them in memory", "err", err)
		}
		return false
	}
	defer b.reset()

	reason := ""
	switch {
	case err == nil:
		for src, n := range counts {
			c.metrics.spooledEntries.WithLabelValues(src.partition).Add(float64(n))
		}
		select {
		case c.spoolSignal <- struct{}{}:
		default:
		}
		return true
	case errors.Is(err, errSpoolFull):
		reason = reasonSpoolFull
	case errors.Is(err, syscall.ENOSPC):
		reason = reasonDiskFull
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "spool-drop", "dropping entries to forward: the disk is full", "err", err)
	default:
		reason = reasonWriteError
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "spool-drop", "dropping entries to forward: failed to write them to the forward spool", "err", err)
	}
	for src, n := range counts {
		c.metrics.droppedEntries.WithLabelValues(src.partition, reason).Add(float64(n))
		if src.activation != "" {
			c.store.addForwardLost(src.activation, src.partition, reason, int64(n))
		}
	}
	return true
}

type entrySource struct {
	partition  string
	activation string
}

func entriesBySource(b *batch) map[entrySource]int {
	counts := make(map[entrySource]int, 1)
	for _, s := range b.streams {
		src := entrySource{partition: string(s.labels[spoolPartitionLabel]), activation: string(s.labels[spoolActivationLabel])}
		counts[src] += len(s.entries)
	}
	return counts
}

// spoolLive moves the entries left in the live queue to the spool. Run calls
// it after the forwarder stopped, so they are forwarded on the next run.
func (c *Component) spoolLive() {
	b := newBatch()
	for range len(c.live) {
		le := <-c.live
		b.add(spoolLabels(le.entry.Labels, le.partition, le.activation), le.entry.Entry)
	}
	c.flushSpool(b, spoolForce)
}

// drainForward forwards entries still waiting in the spool and the live
// queue for up to the forward_drain_timeout, so they arrive before a stop
// instead of after the next start. Run calls it after the forwarder stopped
// and before it spools the rest.
func (c *Component) drainForward() {
	timeout := time.Duration(c.forwardDrainTimeout.Load())
	if timeout <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	defer c.flushForwarded()

	// Everything sent here also stays on disk, so it is forwarded again
	// after a restart if the destination didn't get it before the stop.
	if err := c.forwardSpooled(ctx, false); err != nil {
		return
	}
	kept := newBatch()
	defer c.flushSpool(kept, spoolForce)
	for {
		select {
		case le := <-c.live:
			kept.add(spoolLabels(le.entry.Labels, le.partition, le.activation), le.entry.Entry)
			if err := c.fanout.Send(ctx, le.entry); err != nil {
				return
			}
			c.countForwarded(le.partition, le.activation, le.entry)
		default:
			return
		}
	}
}

// runForwarder sends entries that match a live activation to forward_to,
// first from the spool and then from the live queue. It runs apart from the
// writer, so a slow receiver only makes entries wait.
func (c *Component) runForwarder(ctx context.Context) {
	ticker := time.NewTicker(flushInterval)
	defer ticker.Stop()
	defer c.flushForwarded()

	for {
		if err := c.forwardSpooled(ctx, true); err != nil {
			return
		}

		select {
		case <-ctx.Done():
			return
		case le := <-c.live:
			if c.spool.full.Load() {
				// The writer is waiting for room for entries it holds.
				select {
				case c.roomFreed <- struct{}{}:
				default:
				}
			}
			// NOTE: the only error we can get is context.Canceled.
			if err := c.fanout.Send(ctx, le.entry); err != nil {
				// Keep the entry for the next run. A receiver that got it
				// before the error gets it again.
				b := newBatch()
				b.add(spoolLabels(le.entry.Labels, le.partition, le.activation), le.entry.Entry)
				c.flushSpool(b, spoolForce)
				return
			}
			c.countForwarded(le.partition, le.activation, le.entry)
		case <-c.spoolSignal:
		case <-ticker.C:
			c.flushForwarded()
		}
	}
}

func (c *Component) countForwarded(partition, activation string, e loki.Entry) {
	c.metrics.forwardedEntries.WithLabelValues(partition).Inc()
	c.metrics.forwardedBytes.WithLabelValues(partition).Add(float64(e.Size()))
	if activation != "" {
		if c.fwdPending == nil {
			c.fwdPending = map[entrySource]int64{}
		}
		c.fwdPending[entrySource{partition: partition, activation: activation}]++
	}
}

// flushForwarded adds the forwarded entries counted since the last call to
// the store.
func (c *Component) flushForwarded() {
	for src, n := range c.fwdPending {
		c.store.addForwarded(src.activation, src.partition, n)
	}
	clear(c.fwdPending)
}

// forwardSpooled sends every spooled entry that wasn't sent yet. Unless
// advance is set, it leaves them in the spool to be sent again on the next
// run. It only returns an error when ctx is canceled.
func (c *Component) forwardSpooled(ctx context.Context, advance bool) error {
	s := c.spool
	if advance && (time.Now().Before(s.retryAt) || !s.pending.Swap(false)) {
		return nil
	}

	failed := func(err error) error {
		// Try again later rather than for every forwarded entry.
		s.pending.Store(true)
		s.retryAt = time.Now().Add(flushInterval)
		c.noteDiskError(err)
		c.warns.warn(c.opts.Logger, "spool-read", "failed to read the forward spool", "err", err)
		return nil
	}
	cut, err := s.p.snapshot()
	if err != nil {
		return failed(err)
	}
	segs, err := s.p.segments()
	if err != nil {
		return failed(err)
	}

	cur := s.cursor
	for _, seg := range segs {
		if seg.index >= cut {
			break
		}
		if seg.index < cur.Segment {
			continue
		}
		if seg.index > cur.Segment {
			cur = spoolCursor{Segment: seg.index}
		}

		err := readSegment(s.p.dir, seg.index, func(rec int, streams []stream) error {
			if rec < cur.Record {
				return nil
			}
			for _, st := range streams {
				lbls, partition, activation := splitSpoolLabels(st.labels)
				for _, e := range st.entries {
					entry := loki.NewEntry(lbls.Clone(), e)
					if err := c.fanout.Send(ctx, entry); err != nil {
						return err
					}
					c.countForwarded(partition, activation, entry)
				}
			}
			cur.Record = rec + 1
			if advance {
				s.cursor = cur
				s.saveCursor(c.opts.Logger, false)
			}
			return nil
		})

		switch {
		case ctx.Err() != nil:
			// Send what is left on the next run.
			s.pending.Store(true)
			return ctx.Err()
		case err != nil && !errors.Is(err, os.ErrNotExist):
			c.warns.warn(c.opts.Logger, "spool-corrupt", "skipping the unreadable rest of a forward spool segment", "segment", seg.index, "err", err)
		}

		cur = spoolCursor{Segment: seg.index + 1}
		if !advance {
			continue
		}
		s.cursor = cur
		s.saveCursor(c.opts.Logger, true)
		if err := s.p.truncate(seg.index + 1); err != nil {
			c.warns.warn(c.opts.Logger, "spool-truncate", "failed to remove forwarded spool segments", "err", err)
		}
		select {
		case c.roomFreed <- struct{}{}:
		default:
		}
	}
	return nil
}

// spool holds entries to forward that don't fit in the live queue, or that
// were still waiting at shutdown, so a slow receiver or a restart doesn't
// lose them.
type spool struct {
	p          *partition
	cursorPath string

	// pending is set when the spool may hold entries that weren't sent.
	pending uatomic.Bool

	// full is set while the writer holds entries that fit neither the live
	// queue nor the spool.
	full uatomic.Bool

	// maxBytes bounds the size of the spool on disk.
	maxBytes uatomic.Int64

	// cursor, lastSave and retryAt are owned by the forwarder while it runs.
	cursor   spoolCursor
	lastSave time.Time
	retryAt  time.Time
}

// spoolCursor points at the next spooled record to send.
type spoolCursor struct {
	Segment int `json:"segment"`
	Record  int `json:"record"`
}

func openSpool(logger *slog.Logger, dataPath string) (*spool, error) {
	p, err := openPartition(logger, filepath.Join(dataPath, spoolDir), PartitionArguments{Name: spoolDir, MaxBytes: spoolMaxBytes})
	if err != nil {
		return nil, err
	}
	s := &spool{p: p, cursorPath: filepath.Join(dataPath, spoolCursorFile)}
	s.maxBytes.Store(int64(spoolMaxBytes))

	b, err := os.ReadFile(s.cursorPath)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		logger.Warn("failed to read the forward spool cursor, forwarding the whole spool again", "err", err)
	default:
		if err := json.Unmarshal(b, &s.cursor); err != nil {
			logger.Warn("failed to parse the forward spool cursor, forwarding the whole spool again", "err", err)
			s.cursor = spoolCursor{}
		}
	}

	// Entries from a previous run may still be waiting.
	s.pending.Store(true)
	return s, nil
}

// append writes b to the spool. Unless ignoreLimit is set, it returns
// errSpoolFull instead if the spool reached maxBytes.
func (s *spool) append(b *batch, ignoreLimit bool) error {
	if !ignoreLimit {
		segs, err := s.p.segments()
		if err != nil {
			return err
		}
		var size int64
		for _, seg := range segs {
			size += seg.size
		}
		if size >= s.maxBytes.Load() {
			return errSpoolFull
		}
	}

	if err := s.p.append(b); err != nil {
		return err
	}
	s.pending.Store(true)
	return nil
}

// saveCursor writes the cursor to disk, at most once per progressSaveInterval
// unless force is set.
func (s *spool) saveCursor(logger *slog.Logger, force bool) {
	if !force && time.Since(s.lastSave) < progressSaveInterval {
		return
	}
	s.lastSave = time.Now()

	b, err := json.Marshal(s.cursor)
	if err == nil {
		err = atomic.WriteFile(s.cursorPath, bytes.NewReader(b))
	}
	if err != nil {
		logger.Warn("failed to save the forward spool cursor", "err", err)
	}
}

func (s *spool) close() {
	s.saveCursor(s.p.logger, true)
	if err := s.p.close(); err != nil {
		s.p.logger.Warn("failed to close the forward spool", "err", err)
	}
}
