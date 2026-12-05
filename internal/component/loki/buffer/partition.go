package buffer

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/alecthomas/units"
	"github.com/prometheus/prometheus/tsdb/wlog"
	"github.com/prometheus/prometheus/util/compression"
)

const (
	// pageSize mirrors the unexported wlog page size. Segment sizes must be a
	// multiple of it.
	pageSize = 32 * 1024

	minSegmentSize = 4 * pageSize
	maxSegmentSize = 4 * int(units.MiB)
)

var errPartitionClosed = errors.New("partition is closed")

// segmentSizeFor picks a segment size small enough that evicting a single
// segment doesn't drop a large share of a partition.
func segmentSizeFor(maxBytes units.Base2Bytes) int {
	s := int(maxBytes / 8)
	s -= s % pageSize
	return min(max(s, minSegmentSize), maxSegmentSize)
}

// batchBytesFor bounds the size of a single record so it always fits in a
// segment.
func batchBytesFor(segmentSize int) int {
	return min(256*1024, segmentSize/4)
}

// partition is a ring buffer of log entries backed by a wlog in its own
// directory. Old data is removed a whole segment at a time.
//
// A segment's modification time is the time of its last write. The wlog
// writes zero padding when it closes a segment, so every place that closes a
// segment restores the modification time afterwards.
type partition struct {
	name        string
	dir         string
	logger      *slog.Logger
	segmentSize int
	batchBytes  int

	mu     sync.Mutex
	cfg    PartitionArguments
	wl     *wlog.WL
	closed bool
	buf    []byte
	meta   partitionMeta
}

func openPartition(logger *slog.Logger, dir string, cfg PartitionArguments) (*partition, error) {
	segmentSize := segmentSizeFor(cfg.MaxBytes)
	wl, err := wlog.NewSize(logger, nil, dir, segmentSize, compression.Snappy)
	if err != nil {
		return nil, fmt.Errorf("open partition %q: %w", cfg.Name, err)
	}
	return &partition{
		name:        cfg.Name,
		dir:         dir,
		logger:      logger,
		segmentSize: segmentSize,
		batchBytes:  batchBytesFor(segmentSize),
		cfg:         cfg,
		wl:          wl,
	}, nil
}

// partitionMetaFor returns what the partition at dir holds when no saved
// metadata exists. A partition that already has data has held it at least
// since its oldest segment was last written.
func partitionMetaFor(dir string, now time.Time) partitionMeta {
	segs, err := listSegments(dir)
	if err == nil && len(segs) > 0 && segs[0].size > 0 && segs[0].mtime.Before(now) {
		return partitionMeta{CreatedAt: segs[0].mtime}
	}
	return partitionMeta{CreatedAt: now}
}

func (p *partition) getMeta() partitionMeta {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.meta
}

func (p *partition) setMeta(m partitionMeta) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.meta = m
}

func (p *partition) noteEvictedLocked(mtime time.Time) {
	if mtime.After(p.meta.EvictedThrough) {
		p.meta.EvictedThrough = mtime
	}
}

func (p *partition) config() PartitionArguments {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cfg
}

func (p *partition) setConfig(cfg PartitionArguments) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.cfg = cfg
}

// append writes b to the partition as a single record.
func (p *partition) append(b *batch) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errPartitionClosed
	}
	p.buf = encodeRecord(b, p.buf)
	return p.wl.Log(p.buf)
}

type segmentInfo struct {
	index int
	size  int64
	mtime time.Time
}

// segments lists the segments of the partition, oldest first.
func (p *partition) segments() ([]segmentInfo, error) {
	return listSegments(p.dir)
}

func listSegments(dir string) ([]segmentInfo, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	segs := make([]segmentInfo, 0, len(files))
	for _, f := range files {
		k, err := strconv.Atoi(f.Name())
		if err != nil {
			continue
		}
		fi, err := f.Info()
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, err
		}
		segs = append(segs, segmentInfo{index: k, size: fi.Size(), mtime: fi.ModTime()})
	}
	slices.SortFunc(segs, func(a, b segmentInfo) int { return a.index - b.index })
	return segs, nil
}

// cutLocked closes the active segment if it holds data and returns the index
// of the segment new writes go to. Every segment below that index is closed.
// p.mu must be held.
func (p *partition) cutLocked() (int, error) {
	segs, err := p.segments()
	if err != nil {
		return 0, err
	}
	if len(segs) == 0 {
		return 0, errors.New("partition has no segments")
	}
	active := segs[len(segs)-1]
	if active.size == 0 {
		return active.index, nil
	}

	next, err := p.wl.NextSegmentSync()
	if err != nil {
		return 0, err
	}
	p.restoreMtime(active)
	return next, nil
}

func (p *partition) restoreMtime(s segmentInfo) {
	name := wlog.SegmentName(p.dir, s.index)
	if err := os.Chtimes(name, s.mtime, s.mtime); err != nil {
		p.logger.Debug("failed to restore segment modification time", "segment", name, "err", err)
	}
}

// snapshot closes the active segment so that every entry written so far is
// in a closed segment below the returned index.
func (p *partition) snapshot() (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errPartitionClosed
	}
	return p.cutLocked()
}

// evict removes the oldest segments while the partition holds more than
// max_bytes, and every segment whose last write is older than max_age. It
// returns the number of bytes left on disk.
func (p *partition) evict(now time.Time) (int64, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return 0, errPartitionClosed
	}

	segs, err := p.segments()
	if err != nil {
		return 0, err
	}
	if len(segs) == 0 {
		return 0, nil
	}

	// The active segment can't be removed. If it only holds expired data,
	// close it so it can be.
	if active := segs[len(segs)-1]; active.size > 0 && now.Sub(active.mtime) > p.cfg.MaxAge {
		if _, err := p.cutLocked(); err != nil {
			return 0, err
		}
		if segs, err = p.segments(); err != nil {
			return 0, err
		}
	}

	var total int64
	for _, s := range segs {
		total += s.size
	}

	keepFrom := -1
	var evicted time.Time
	for i := 0; i < len(segs)-1; i++ {
		s := segs[i]
		if total > int64(p.cfg.MaxBytes) || now.Sub(s.mtime) > p.cfg.MaxAge {
			total -= s.size
			keepFrom = segs[i+1].index
			if s.mtime.After(evicted) {
				evicted = s.mtime
			}
			continue
		}
		break
	}

	if keepFrom >= 0 {
		if err := p.wl.Truncate(keepFrom); err != nil {
			return total, err
		}
		p.noteEvictedLocked(evicted)
	}
	return total, nil
}

// oldestClosed returns the oldest segment that isn't being written to.
func (p *partition) oldestClosed() (segmentInfo, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return segmentInfo{}, false
	}
	segs, err := p.segments()
	if err != nil || len(segs) < 2 {
		return segmentInfo{}, false
	}
	return segs[0], true
}

// dropThrough removes segment s and every segment before it. Segment s must
// be the oldest closed segment.
func (p *partition) dropThrough(s segmentInfo) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errPartitionClosed
	}
	if err := p.wl.Truncate(s.index + 1); err != nil {
		return err
	}
	p.noteEvictedLocked(s.mtime)
	return nil
}

// truncate removes the segments below index before.
func (p *partition) truncate(before int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errPartitionClosed
	}
	return p.wl.Truncate(before)
}

// close flushes and closes the partition. It's safe to call more than once.
func (p *partition) close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil
	}
	p.closed = true

	segs, listErr := p.segments()
	if err := p.wl.Close(); err != nil {
		return err
	}
	if listErr == nil && len(segs) > 0 && segs[len(segs)-1].size > 0 {
		p.restoreMtime(segs[len(segs)-1])
	}
	return nil
}

// remove closes the partition and deletes its data.
func (p *partition) remove() error {
	if err := p.close(); err != nil {
		p.logger.Warn("failed to close removed partition", "partition", p.name, "err", err)
	}
	return os.RemoveAll(p.dir)
}

// readSegment calls fn for every record in segment k of dir, in order. The
// index passed to fn counts records from the start of the segment. It
// returns os.ErrNotExist if the segment was evicted.
func readSegment(dir string, k int, fn func(rec int, streams []stream) error) error {
	seg, err := wlog.OpenReadSegment(wlog.SegmentName(dir, k))
	if err != nil {
		return err
	}
	r := wlog.NewSegmentBufReader(seg)
	defer r.Close()

	reader := wlog.NewReader(r)
	for i := 0; reader.Next(); i++ {
		streams, err := decodeRecord(reader.Record())
		if err != nil {
			return fmt.Errorf("decode record %d of segment %d: %w", i, k, err)
		}
		if err := fn(i, streams); err != nil {
			return err
		}
	}
	return reader.Err()
}
