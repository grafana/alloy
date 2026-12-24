package wal

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/tsdb/chunks"
	"github.com/prometheus/prometheus/tsdb/record"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/loki/util"
)

const (
	minimumCleanSegmentsEvery = time.Second
	maximumCleanSegmentsEvery = 5 * time.Minute
)

// CleanupEventSubscriber is an interface that objects that want to receive events from the wal Writer can implement. After
// they can subscribe to events by adding themselves as subscribers on the Writer with writer.SubscribeCleanup.
type CleanupEventSubscriber interface {
	WriteCleanup
}

// WriteEventSubscriber is an interface that objects that want to receive an event when Writer writes to the WAL can
// implement, and later subscribe to the Writer via writer.SubscribeWrite.
type WriteEventSubscriber interface {
	// NotifyWrite allows others to be notifier when Writer writes to the underlying WAL.
	NotifyWrite()
}

// Writer writes log entries to a write-ahead log. It is also responsible for the WAL's segments,
// removing those older than the configured maximum age and notifying subscribers when it does.
type Writer struct {
	logger *slog.Logger
	cfg    Config
	wg     sync.WaitGroup
	wal    WAL

	// mut is held for reading by writes and for writing by Stop, so Stop waits
	// for in-flight writes and no write starts after it.
	mut     sync.RWMutex
	stopped bool

	cleanupSubscribersLock sync.RWMutex
	cleanupSubscribers     []CleanupEventSubscriber

	writeSubscribersLock sync.RWMutex
	writeSubscribers     []WriteEventSubscriber

	metrics *WriterMetrics

	done chan struct{}
}

// NewWriter creates a new Writer.
func NewWriter(logger *slog.Logger, metrics *WriterMetrics, wl WAL, cfg Config) *Writer {
	return &Writer{
		logger:  logger,
		wg:      sync.WaitGroup{},
		cfg:     cfg,
		wal:     wl,
		done:    make(chan struct{}),
		metrics: metrics,
	}
}

func (wrt *Writer) Start() {
	// WAL cleanup routine that cleans old segments
	wrt.wg.Go(func() {
		// By cleaning every 10th of the configured threshold for considering a segment old, we are allowing a maximum slip
		// of 10%. If the configured time is 1 hour, that'd be 6 minutes. The interval is also capped, so that a very
		// large max_segment_age doesn't translate into very long periods without cleanup: since the ticker is
		// recreated on every start, frequent restarts would otherwise keep postponing the first cleanup indefinitely.
		triggerEvery := cleanupInterval(wrt.cfg.MaxSegmentAge)

		// Segments may have expired while the writer wasn't running, e.g. across restarts, so clean up
		// right away instead of waiting for the first tick.
		wrt.logger.Debug("Running wal old segments cleanup")
		if err := wrt.cleanSegments(wrt.cfg.MaxSegmentAge); err != nil {
			wrt.logger.Error("Error cleaning old segments", "err", err)
		}

		trigger := time.NewTicker(triggerEvery)
		defer trigger.Stop()
		for {
			select {
			case <-trigger.C:
				wrt.logger.Debug("Running wal old segments cleanup")
				if err := wrt.cleanSegments(wrt.cfg.MaxSegmentAge); err != nil {
					wrt.logger.Error("Error cleaning old segments", "err", err)
				}
			case <-wrt.done:
				return
			}
		}
	})
}

// cleanupInterval returns how often the WAL cleanup routine runs for the given
// maximum segment age. Cleaning at a tenth of the configured age allows a
// maximum slip of 10%, while the bounds keep the cleanup frequent enough both
// for very small and very large configured ages.
func cleanupInterval(maxSegmentAge time.Duration) time.Duration {
	triggerEvery := maxSegmentAge / 10
	if triggerEvery < minimumCleanSegmentsEvery {
		triggerEvery = minimumCleanSegmentsEvery
	}
	if triggerEvery > maximumCleanSegmentsEvery {
		triggerEvery = maximumCleanSegmentsEvery
	}
	return triggerEvery
}

func (wrt *Writer) WriteEntry(entry loki.Entry) error {
	wrt.mut.RLock()
	defer wrt.mut.RUnlock()

	if wrt.stopped {
		return loki.ErrConsumerStopped
	}

	rec := getRecord()
	defer putRecord(rec)

	appendStreamToRecord(
		loki.NewStreamWithCreatedUnixMicro(entry.Labels, entry.Created(), entry.Entry),
		rec,
	)

	if err := wrt.wal.Log(rec); err != nil {
		wrt.metrics.failures.Inc()
		return err
	}

	// FIXME(kalleep): This is meant to track delay from writer to watcher, but entry timestamps
	// are not write times. They can be old or out of order, e.g. when tailing an old file or
	// when loki.process sets them from the log line.
	wrt.metrics.lastWrittenTimestamp.WithLabelValues().Set(float64(entry.Timestamp.Unix()))

	wrt.writeSubscribersLock.RLock()
	for _, s := range wrt.writeSubscribers {
		s.NotifyWrite()
	}
	wrt.writeSubscribersLock.RUnlock()

	return nil
}

func (wrt *Writer) WriteBatch(batch loki.Batch) error {
	wrt.mut.RLock()
	defer wrt.mut.RUnlock()

	if wrt.stopped {
		return loki.ErrConsumerStopped
	}

	if batch.EntryLen() == 0 {
		return nil
	}

	rec := getRecord()
	defer putRecord(rec)

	var maxSeenTimestamp time.Time

	for _, stream := range batch.Streams() {
		appendStreamToRecord(stream, rec)
		for _, e := range stream.Entries {
			if e.Timestamp.After(maxSeenTimestamp) {
				maxSeenTimestamp = e.Timestamp
			}
		}
	}

	if err := wrt.wal.Log(rec); err != nil {
		wrt.metrics.failures.Inc()
		return err
	}

	// FIXME(kalleep): This is meant to track delay from writer to watcher, but entry timestamps
	// are not write times. They can be old or out of order, e.g. when tailing an old file or
	// when loki.process sets them from the log line.
	wrt.metrics.lastWrittenTimestamp.WithLabelValues().Set(float64(maxSeenTimestamp.Unix()))

	wrt.writeSubscribersLock.RLock()
	for _, s := range wrt.writeSubscribers {
		s.NotifyWrite()
	}
	wrt.writeSubscribersLock.RUnlock()

	return nil
}

func (wrt *Writer) Stop() {
	wrt.mut.Lock()
	defer wrt.mut.Unlock()
	wrt.stopped = true

	// Stop cleaner routine and wait for it to stop.
	close(wrt.done)
	wrt.wg.Wait()
}

// cleanSegments will remove segments older than maxAge from the WAL directory. If there's just one segment, none will be
// deleted since it's likely there's active readers on it. In case there's multiple segments, each will be deleted if:
// - It's not the last (highest numbered) segment
// - It's last modified date is older than the max allowed age
func (wrt *Writer) cleanSegments(maxAge time.Duration) error {
	maxModifiedAt := time.Now().Add(-maxAge)
	walDir := wrt.wal.Dir()
	segments, err := listSegments(walDir)
	if err != nil {
		return fmt.Errorf("error reading segments in wal directory: %w", err)
	}
	// Only clean if there's more than one segment
	if len(segments) <= 1 {
		return nil
	}
	// find the most recent, or head segment to avoid cleaning it up
	lastSegment := -1
	maxReclaimed := -1
	for _, segment := range segments {
		if lastSegment < segment.number {
			lastSegment = segment.number
		}
	}
	for _, segment := range segments {
		if segment.lastModified.Before(maxModifiedAt) && segment.number != lastSegment {
			// segment is older than allowed age, cleaning up
			if err := os.Remove(filepath.Join(walDir, segment.name)); err != nil {
				wrt.logger.Error("Error old wal segment", "err", err, "segmentNum", segment.number)
			}
			wrt.logger.Debug("Deleted old wal segment", "segmentNum", segment.number)
			wrt.metrics.reclaimedOldSegmentsSpaceCounter.WithLabelValues().Add(float64(segment.size))
			// keep track of the largest segment number reclaimed
			if segment.number > maxReclaimed {
				maxReclaimed = segment.number
			}
		}
	}
	// if we reclaimed at least one segment, notify all subscribers
	if maxReclaimed != -1 {
		wrt.cleanupSubscribersLock.RLock()
		defer wrt.cleanupSubscribersLock.RUnlock()
		for _, subscriber := range wrt.cleanupSubscribers {
			subscriber.SeriesReset(maxReclaimed)
		}
		wrt.metrics.lastReclaimedSegment.WithLabelValues().Set(float64(maxReclaimed))
	}
	return nil
}

// SubscribeCleanup adds a new CleanupEventSubscriber that will receive cleanup events.
func (wrt *Writer) SubscribeCleanup(subscriber CleanupEventSubscriber) {
	wrt.cleanupSubscribersLock.Lock()
	defer wrt.cleanupSubscribersLock.Unlock()
	wrt.cleanupSubscribers = append(wrt.cleanupSubscribers, subscriber)
}

// SubscribeWrite adds a new WriteEventSubscriber that will receive write events.
func (wrt *Writer) SubscribeWrite(subscriber WriteEventSubscriber) {
	wrt.writeSubscribersLock.Lock()
	defer wrt.writeSubscribersLock.Unlock()
	wrt.writeSubscribers = append(wrt.writeSubscribers, subscriber)
}

type segmentRef struct {
	name         string
	number       int
	size         int64
	lastModified time.Time
}

// listSegments list wal segments under the given directory, alongside with some file system information for each.
func listSegments(dir string) (refs []segmentRef, err error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	// the following will attempt to get segments info in a best effort manner, omitting file if error
	for _, f := range files {
		fn := f.Name()
		k, err := strconv.Atoi(fn)
		if err != nil {
			continue
		}
		fileInfo, err := f.Info()
		if err != nil {
			continue
		}
		refs = append(refs, segmentRef{
			name:         fn,
			number:       k,
			lastModified: fileInfo.ModTime(),
			size:         fileInfo.Size(),
		})
	}
	sort.Slice(refs, func(i, j int) bool {
		return refs[i].number < refs[j].number
	})
	for i := 0; i < len(refs)-1; i++ {
		if refs[i].number+1 != refs[i+1].number {
			return nil, fmt.Errorf("segments are not sequential")
		}
	}
	return refs, nil
}

func appendStreamToRecord(stream loki.Stream, r *Record) {
	lbls := labels.FromMap(util.ModelLabelSetToMap(stream.Labels))
	fp, _ := lbls.HashWithoutLabels(nil, []string(nil)...)
	ref := chunks.HeadSeriesRef(fp)

	r.Series = append(r.Series, record.RefSeries{
		Ref:    ref,
		Labels: lbls,
	})
	r.RefEntries = append(r.RefEntries, RefEntries{
		Created: stream.Created(),
		Ref:     ref,
		Entries: stream.Entries,
	})
}
