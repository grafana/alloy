package wal

// This code is copied from
// prometheus/prometheus@920ee7f99dea5a774a22419f53600ff133abda9a, with only
// minor changes for metric names.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb"
	"github.com/prometheus/prometheus/tsdb/chunks"
	"github.com/prometheus/prometheus/tsdb/record"
	"github.com/prometheus/prometheus/tsdb/wlog"
	"github.com/prometheus/prometheus/util/compression"
	"github.com/prometheus/prometheus/util/zeropool"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
	"github.com/grafana/alloy/internal/util"
)

// Upstream prometheus implementation https://github.com/prometheus/prometheus/blob/main/tsdb/agent/db.go
// 	based on the prometheus tsdb head wal https://github.com/prometheus/prometheus/blob/main/tsdb/head_wal.go

// ErrWALClosed is an error returned when a WAL operation can't run because the
// storage has already been closed.
var ErrWALClosed = fmt.Errorf("WAL storage closed")

type storageMetrics struct {
	r prometheus.Registerer

	numActiveSeries         prometheus.Gauge
	numDeletedSeries        prometheus.Gauge
	totalOutOfOrderSamples  prometheus.Counter
	totalCreatedSeries      prometheus.Counter
	totalRemovedSeries      prometheus.Counter
	totalAppendedSamples    prometheus.Counter
	totalAppendedExemplars  prometheus.Counter
	totalAppendedMetadata   prometheus.Counter
	walTotalReplayDuration  prometheus.Gauge
	walTruncateDuration     prometheus.Summary
	walCorruptionsTotal     prometheus.Counter
	checkpointDeleteFail    prometheus.Counter
	checkpointDeleteTotal   prometheus.Counter
	checkpointCreationFail  prometheus.Counter
	checkpointCreationTotal prometheus.Counter
}

func newStorageMetrics(r prometheus.Registerer) *storageMetrics {
	m := storageMetrics{r: r}
	m.numActiveSeries = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "prometheus_remote_write_wal_storage_active_series",
		Help: "Current number of active series being tracked by the WAL storage",
	})

	m.numDeletedSeries = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "prometheus_remote_write_wal_storage_deleted_series",
		Help: "Current number of series marked for deletion from memory",
	})

	m.totalOutOfOrderSamples = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_out_of_order_samples_total",
		Help: "Total number of out of order samples ingestion failed attempts.",
	})

	m.totalCreatedSeries = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_storage_created_series_total",
		Help: "Total number of created series appended to the WAL",
	})

	m.totalRemovedSeries = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_storage_removed_series_total",
		Help: "Total number of created series removed from the WAL",
	})

	m.totalAppendedSamples = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_samples_appended_total",
		Help: "Total number of samples appended to the WAL",
	})

	m.totalAppendedExemplars = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_exemplars_appended_total",
		Help: "Total number of exemplars appended to the WAL",
	})

	m.totalAppendedMetadata = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_metadata_updates_total",
		Help: "Total number of metadata updates sent through the WAL",
	})

	m.walTotalReplayDuration = prometheus.NewGauge(prometheus.GaugeOpts{
		Name: "prometheus_remote_write_data_replay_duration_seconds",
		Help: "Time taken to replay the data on disk.",
	})

	m.walTruncateDuration = prometheus.NewSummary(prometheus.SummaryOpts{
		Name: "prometheus_remote_write_wal_truncate_duration_seconds",
		Help: "Duration of WAL truncation.",
	})

	m.walCorruptionsTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_corruptions_total",
		Help: "Total number of WAL corruptions.",
	})

	m.checkpointDeleteFail = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_checkpoint_deletions_failed_total",
		Help: "Total number of checkpoint deletions that failed.",
	})

	m.checkpointDeleteTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_checkpoint_deletions_total",
		Help: "Total number of checkpoint deletions attempted.",
	})

	m.checkpointCreationFail = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_checkpoint_creations_failed_total",
		Help: "Total number of checkpoint creations that failed.",
	})

	m.checkpointCreationTotal = prometheus.NewCounter(prometheus.CounterOpts{
		Name: "prometheus_remote_write_wal_checkpoint_creations_total",
		Help: "Total number of checkpoint creations attempted.",
	})

	if r != nil {
		m.numActiveSeries = util.MustRegisterOrGet(r, m.numActiveSeries).(prometheus.Gauge)
		m.numDeletedSeries = util.MustRegisterOrGet(r, m.numDeletedSeries).(prometheus.Gauge)
		m.totalOutOfOrderSamples = util.MustRegisterOrGet(r, m.totalOutOfOrderSamples).(prometheus.Counter)
		m.totalCreatedSeries = util.MustRegisterOrGet(r, m.totalCreatedSeries).(prometheus.Counter)
		m.totalRemovedSeries = util.MustRegisterOrGet(r, m.totalRemovedSeries).(prometheus.Counter)
		m.totalAppendedSamples = util.MustRegisterOrGet(r, m.totalAppendedSamples).(prometheus.Counter)
		m.totalAppendedExemplars = util.MustRegisterOrGet(r, m.totalAppendedExemplars).(prometheus.Counter)
		m.totalAppendedMetadata = util.MustRegisterOrGet(r, m.totalAppendedMetadata).(prometheus.Counter)
		m.walTotalReplayDuration = util.MustRegisterOrGet(r, m.walTotalReplayDuration).(prometheus.Gauge)
		m.walTruncateDuration = util.MustRegisterOrGet(r, m.walTruncateDuration).(prometheus.Summary)
		m.walCorruptionsTotal = util.MustRegisterOrGet(r, m.walCorruptionsTotal).(prometheus.Counter)
		m.checkpointDeleteFail = util.MustRegisterOrGet(r, m.checkpointDeleteFail).(prometheus.Counter)
		m.checkpointDeleteTotal = util.MustRegisterOrGet(r, m.checkpointDeleteTotal).(prometheus.Counter)
		m.checkpointCreationFail = util.MustRegisterOrGet(r, m.checkpointCreationFail).(prometheus.Counter)
		m.checkpointCreationTotal = util.MustRegisterOrGet(r, m.checkpointCreationTotal).(prometheus.Counter)
	}

	return &m
}

func (m *storageMetrics) Unregister() {
	if m.r == nil {
		return
	}
	cs := []prometheus.Collector{
		m.numActiveSeries,
		m.numDeletedSeries,
		m.totalOutOfOrderSamples,
		m.totalCreatedSeries,
		m.totalRemovedSeries,
		m.totalAppendedSamples,
		m.totalAppendedExemplars,
		m.totalAppendedMetadata,
		m.walTotalReplayDuration,
		m.walTruncateDuration,
		m.walCorruptionsTotal,
		m.checkpointDeleteFail,
		m.checkpointDeleteTotal,
		m.checkpointCreationFail,
		m.checkpointCreationTotal,
	}
	for _, c := range cs {
		m.r.Unregister(c)
	}
}

// Storage implements storage.Storage, and just writes to the WAL.
type Storage struct {
	// Embed Queryable/ChunkQueryable for compatibility, but don't actually implement it.
	storage.Queryable
	storage.ChunkQueryable

	// Operations against the WAL must be protected by a mutex so it doesn't get
	// closed in the middle of an operation. Other operations are concurrency-safe, so we
	// use a RWMutex to allow multiple usages of the WAL at once. If the WAL is closed, all
	// operations that change the WAL must fail.
	walMtx    sync.RWMutex
	walClosed bool

	path   string
	wal    *wlog.WL
	logger *slog.Logger

	appenderPool sync.Pool
	bufPool      sync.Pool

	// These pools are only used during WAL replay and are reset at the end.
	// NOTE: Adjust resetWALReplayResources() upon changes to the pools.
	walReplaySeriesPool          zeropool.Pool[[]record.RefSeries]
	walReplaySamplesPool         zeropool.Pool[[]record.RefSample]
	walReplayHistogramsPool      zeropool.Pool[[]record.RefHistogramSample]
	walReplayFloatHistogramsPool zeropool.Pool[[]record.RefFloatHistogramSample]
	walReplayMetadataPool        zeropool.Pool[[]record.RefMetadata]

	nextRef *atomic.Uint64
	series  *stripeSeries
	deleted map[chunks.HeadSeriesRef]int // Deleted series, and what WAL segment they must be kept until.

	metrics *storageMetrics

	notifier wlog.WriteNotified
}

// stripeSeriesSize is the number of stripes to use for series locking. A larger number allows for more concurrent writes without
// concerns for lock contention, but allocates a static amount of memory for each remote write component in use. This value is
// 4x smaller than the current default for prometheus TSDB. There are discussions about dropping it even further in,
// https://github.com/prometheus/prometheus/issues/17100. This value is likely still too high for our use case, but we
// cannot easily test for lock contention we will play it safe and keep it higher for now.
var stripeSeriesSize = 4096

// NewStorage makes a new Storage.
func NewStorage(logger *slog.Logger, registerer prometheus.Registerer, path string) (*Storage, error) {
	w, err := wlog.NewSize(logger, registerer, SubDirectory(path), wlog.DefaultSegmentSize, compression.Snappy)
	if err != nil {
		return nil, err
	}

	storage := &Storage{
		path:    path,
		wal:     w,
		logger:  logger,
		deleted: map[chunks.HeadSeriesRef]int{},
		series:  newStripeSeries(stripeSeriesSize),
		metrics: newStorageMetrics(registerer),
		nextRef: atomic.NewUint64(0),
	}

	storage.bufPool.New = func() any {
		b := make([]byte, 0, 1024)
		return b
	}

	storage.appenderPool.New = func() any {
		return &appender{
			w:                      storage,
			pendingSeries:          make([]record.RefSeries, 0, 100),
			pendingSamples:         make([]record.RefSample, 0, 100),
			pendingHistograms:      make([]record.RefHistogramSample, 0, 100),
			pendingFloatHistograms: make([]record.RefFloatHistogramSample, 0, 100),
			pendingExamplars:       make([]record.RefExemplar, 0, 10),
			pendingMetadata:        make([]record.RefMetadata, 0, 10),
		}
	}

	if err := storage.replayWAL(); err != nil {
		storage.logger.Warn("encountered WAL read error, attempting repair", "err", err)

		var ce *wlog.CorruptionErr
		if ok := errors.As(err, &ce); !ok {
			return nil, err
		}
		if err := w.Repair(ce); err != nil {
			// if repair fails, truncate everything in WAL
			storage.logger.Warn("WAL repair failed, truncating!", "err", err)
			if e := w.Truncate(math.MaxInt); e != nil {
				storage.logger.Error("WAL truncate failure", "err", e)
				return nil, fmt.Errorf("truncate corrupted WAL: %w", e)
			}
			if e := wlog.DeleteCheckpoints(w.Dir(), math.MaxInt); e != nil {
				return nil, fmt.Errorf("delete WAL checkpoints: %w", e)
			}
			return nil, fmt.Errorf("repair corrupted WAL: %w", err)
		}
	}

	return storage, nil
}

func (w *Storage) replayWAL() error {
	w.walMtx.RLock()
	defer w.walMtx.RUnlock()
	defer w.resetWALReplayResources()
	start := time.Now()

	if w.walClosed {
		return ErrWALClosed
	}

	w.logger.Info("replaying WAL, this may take a while", "dir", w.wal.Dir())
	dir, startFrom, err := wlog.LastCheckpoint(w.wal.Dir())
	if err != nil && !errors.Is(err, record.ErrNotFound) {
		return fmt.Errorf("find last checkpoint: %w", err)
	}

	duplicateRefToValidRef := map[chunks.HeadSeriesRef]chunks.HeadSeriesRef{}
	if err == nil {
		sr, err := wlog.NewSegmentsReader(dir)
		if err != nil {
			return fmt.Errorf("open checkpoint: %w", err)
		}
		defer func() {
			if err := sr.Close(); err != nil {
				w.logger.Warn("error while closing the wal segments reader", "err", err)
			}
		}()

		// A corrupted checkpoint is a hard error for now and requires user
		// intervention. There's likely little data that can be recovered anyway.
		if err := w.loadWAL(wlog.NewReader(sr), duplicateRefToValidRef, startFrom); err != nil {
			return fmt.Errorf("backfill checkpoint: %w", err)
		}
		startFrom++
		w.logger.Info("WAL checkpoint loaded")
	}

	// Find the last segment.
	_, lastSegment, err := wlog.Segments(w.wal.Dir())
	if err != nil {
		return fmt.Errorf("finding WAL segments: %w", err)
	}

	// Backfill segments from the most recent checkpoint onwards.
	for i := startFrom; i <= lastSegment; i++ {
		s, err := wlog.OpenReadSegment(wlog.SegmentName(w.wal.Dir(), i))
		if err != nil {
			return fmt.Errorf("open WAL segment %d: %w", i, err)
		}

		sr := wlog.NewSegmentBufReader(s)
		err = w.loadWAL(wlog.NewReader(sr), duplicateRefToValidRef, i)
		if err := sr.Close(); err != nil {
			w.logger.Warn("error while closing the wal segments reader", "err", err)
		}
		if err != nil {
			return err
		}
		w.logger.Info("WAL segment loaded", "segment", i, "maxSegment", lastSegment)
	}

	walReplayDuration := time.Since(start)
	w.metrics.walTotalReplayDuration.Set(walReplayDuration.Seconds())

	return nil
}

func (w *Storage) resetWALReplayResources() {
	w.walReplaySeriesPool = zeropool.Pool[[]record.RefSeries]{}
	w.walReplaySamplesPool = zeropool.Pool[[]record.RefSample]{}
	w.walReplayHistogramsPool = zeropool.Pool[[]record.RefHistogramSample]{}
	w.walReplayFloatHistogramsPool = zeropool.Pool[[]record.RefFloatHistogramSample]{}
	w.walReplayMetadataPool = zeropool.Pool[[]record.RefMetadata]{}
}

// loadWAL reads the WAL and populates the in-memory series.
// duplicateRefToValidRef tracks SeriesRefs that are duplicates by their labels, and maps them to the valid SeriesRef
// that should be used instead. Duplicate SeriesRefs for the same labels can happen when a series is gc'ed from memory
// but has not been fully removed from the WAL via a wlog.Checkpoint yet.
func (w *Storage) loadWAL(r *wlog.Reader, duplicateRefToValidRef map[chunks.HeadSeriesRef]chunks.HeadSeriesRef, currentSegmentOrCheckpoint int) (err error) {
	var (
		syms    = labels.NewSymbolTable() // One table for the whole WAL.
		dec     = record.NewDecoder(syms, w.logger)
		lastRef = chunks.HeadSeriesRef(w.nextRef.Load())

		decoded = make(chan any, 10)
		errCh   = make(chan error, 1)
	)

	go func() {
		defer close(decoded)
		for r.Next() {
			rec := r.Record()
			switch dec.Type(rec) {
			case record.Series:
				series := w.walReplaySeriesPool.Get()[:0]
				series, err = dec.Series(rec, series)
				if err != nil {
					errCh <- &wlog.CorruptionErr{
						Err:     fmt.Errorf("decode series: %w", err),
						Segment: r.Segment(),
						Offset:  r.Offset(),
					}
					return
				}
				decoded <- series
			case record.Samples:
				// TODO(x1unix): add "record.SamplesV2" when Prometheus will be upgraded.
				samples := w.walReplaySamplesPool.Get()[:0]
				samples, err = dec.Samples(rec, samples)
				if err != nil {
					errCh <- &wlog.CorruptionErr{
						Err:     fmt.Errorf("decode samples: %w", err),
						Segment: r.Segment(),
						Offset:  r.Offset(),
					}
					return
				}
				decoded <- samples
			case record.HistogramSamples, record.CustomBucketsHistogramSamples:
				histograms := w.walReplayHistogramsPool.Get()[:0]
				histograms, err = dec.HistogramSamples(rec, histograms)
				if err != nil {
					errCh <- &wlog.CorruptionErr{
						Err:     fmt.Errorf("decode histogram samples: %w", err),
						Segment: r.Segment(),
						Offset:  r.Offset(),
					}
					return
				}
				decoded <- histograms
			case record.FloatHistogramSamples, record.CustomBucketsFloatHistogramSamples:
				floatHistograms := w.walReplayFloatHistogramsPool.Get()[:0]
				floatHistograms, err = dec.FloatHistogramSamples(rec, floatHistograms)
				if err != nil {
					errCh <- &wlog.CorruptionErr{
						Err:     fmt.Errorf("decode float histogram samples: %w", err),
						Segment: r.Segment(),
						Offset:  r.Offset(),
					}
					return
				}
				decoded <- floatHistograms
			case record.Metadata:
				meta := w.walReplayMetadataPool.Get()[:0]
				meta, err = dec.Metadata(rec, meta)
				if err != nil {
					errCh <- &wlog.CorruptionErr{
						Err:     fmt.Errorf("decode metadata: %w", err),
						Segment: r.Segment(),
						Offset:  r.Offset(),
					}
					return
				}
				decoded <- meta
			case record.Tombstones, record.Exemplars:
				// We don't care about decoding tombstones or exemplars
				// TODO: If decide to decode exemplars, we should make sure to prepopulate
				// stripeSeries.exemplars in the next block by using setLatestExemplar.
				continue
			default:
				// Unknown record type, probably from a newer version. Treating it as
				// corruption would discard the rest of the WAL.
			}
		}
	}()

	var nonExistentSeriesRefs atomic.Uint64

	for d := range decoded {
		switch v := d.(type) {
		case []record.RefSeries:
			for _, s := range v {
				// Make sure we don't try to reuse a Ref that already exists in the WAL.
				if s.Ref > lastRef {
					lastRef = s.Ref
				}

				series := &memSeries{ref: s.Ref, lset: s.Labels, lastTs: 0}
				series, created := w.series.GetOrSet(s.Labels.Hash(), series)

				if !created {
					// We don't need to check if entry.Ref exists / if the value is not series.ref because GetOrSet
					// enforces that the same labels will always get the same Ref. If we did not create a new ref
					// the only possible ref it should ever be in the WAL is series.ref.
					duplicateRefToValidRef[s.Ref] = series.ref

					// We want to track the largest segment where we encountered the duplicate ref, so we can ensure
					// it remains in the checkpoint until we get past that segment.
					if w.deleted[s.Ref] <= currentSegmentOrCheckpoint {
						w.deleted[s.Ref] = currentSegmentOrCheckpoint
					}
				} else {
					w.metrics.numActiveSeries.Inc()
					w.metrics.totalCreatedSeries.Inc()
				}
			}
			for i := range v { // Zero out to avoid retaining label data.
				v[i].Labels = labels.EmptyLabels()
			}
			w.walReplaySeriesPool.Put(v[:0])
		case []record.RefSample:
			for _, s := range v {
				if ref, ok := duplicateRefToValidRef[s.Ref]; ok {
					// We want to track the largest segment where we encountered the duplicate ref, so we can ensure
					// it remains in the checkpoint until we get past that segment.
					if w.deleted[s.Ref] <= currentSegmentOrCheckpoint {
						w.deleted[s.Ref] = currentSegmentOrCheckpoint
					}
					s.Ref = ref
				}

				series := w.series.GetByID(s.Ref)
				if series == nil {
					nonExistentSeriesRefs.Inc()
					continue
				}

				// Update the lastTs for the series if this sample is newer
				if s.T > series.lastTs {
					series.lastTs = s.T
				}
			}

			w.walReplaySamplesPool.Put(v)
		case []record.RefHistogramSample:
			for _, entry := range v {
				if ref, ok := duplicateRefToValidRef[entry.Ref]; ok {
					// We want to track the largest segment where we encountered the duplicate ref, so we can ensure
					// it remains in the checkpoint until we get past that segment.
					if w.deleted[entry.Ref] <= currentSegmentOrCheckpoint {
						w.deleted[entry.Ref] = currentSegmentOrCheckpoint
					}
					entry.Ref = ref
				}
				series := w.series.GetByID(entry.Ref)
				if series == nil {
					nonExistentSeriesRefs.Inc()
					continue
				}

				// Update the lastTs for the series if this sample is newer
				if entry.T > series.lastTs {
					series.lastTs = entry.T
				}
			}
			clear(v) // Zero out to avoid retaining histogram data.
			w.walReplayHistogramsPool.Put(v[:0])
		case []record.RefFloatHistogramSample:
			for _, entry := range v {
				if ref, ok := duplicateRefToValidRef[entry.Ref]; ok {
					// We want to track the largest segment where we encountered the duplicate ref, so we can ensure
					// it remains in the checkpoint until we get past that segment.
					if w.deleted[entry.Ref] <= currentSegmentOrCheckpoint {
						w.deleted[entry.Ref] = currentSegmentOrCheckpoint
					}
					entry.Ref = ref
				}
				series := w.series.GetByID(entry.Ref)
				if series == nil {
					nonExistentSeriesRefs.Inc()
					continue
				}

				// Update the lastTs for the series if this sample is newer
				if entry.T > series.lastTs {
					series.lastTs = entry.T
				}
			}
			clear(v) // Zero out to avoid retaining histogram data.
			w.walReplayFloatHistogramsPool.Put(v[:0])
		case []record.RefMetadata:
			// Metadata is replayed unconditionally to preserve what was written to
			// the WAL, matching TSDB Head replay.
			for _, entry := range v {
				if ref, ok := duplicateRefToValidRef[entry.Ref]; ok {
					// We want to track the largest segment where we encountered the duplicate ref, so we can ensure
					// it remains in the checkpoint until we get past that segment.
					if w.deleted[entry.Ref] <= currentSegmentOrCheckpoint {
						w.deleted[entry.Ref] = currentSegmentOrCheckpoint
					}
					entry.Ref = ref
				}
				series := w.series.GetByID(entry.Ref)
				if series == nil {
					nonExistentSeriesRefs.Inc()
					continue
				}

				series.meta = &metadata.Metadata{Type: record.ToMetricType(entry.Type), Unit: entry.Unit, Help: entry.Help}
			}
			clear(v) // Zero out to avoid retaining metadata strings.
			w.walReplayMetadataPool.Put(v[:0])
		default:
			panic(fmt.Errorf("unexpected decoded type: %T", d))
		}
	}

	if v := nonExistentSeriesRefs.Load(); v > 0 {
		w.logger.Warn("found sample referencing non-existing series", "skipped_series", v)
	}

	w.nextRef.Store(uint64(lastRef))

	select {
	case err := <-errCh:
		return err
	default:
		if r.Err() != nil {
			return fmt.Errorf("read records: %w", r.Err())
		}
		return nil
	}
}

// SetNotifier sets the notifier for the WAL storage. SetNotifier must only be
// called before data is written to the WAL.
func (w *Storage) SetNotifier(n wlog.WriteNotified) {
	w.notifier = n
}

// Directory returns the path where the WAL storage is held.
func (w *Storage) Directory() string {
	return w.path
}

// Appender returns a new appender against the storage.
func (w *Storage) Appender(_ context.Context) storage.Appender {
	return w.appenderPool.Get().(storage.Appender)
}

// AppenderV2 implements storage.Storage. The WAL has no native AppenderV2, so
// this adapts its V1 appender.
func (w *Storage) AppenderV2(ctx context.Context) storage.AppenderV2 {
	return adapter.AppenderV1AsV2(w.Appender(ctx))
}

// StartTime always returns 0, nil. It is implemented for compatibility with
// Prometheus, but is unused in the agent.
func (*Storage) StartTime() (int64, error) {
	return 0, nil
}

// Truncate removes all data from the WAL prior to the timestamp specified by
// mint.
func (w *Storage) Truncate(mint int64) error {
	w.walMtx.RLock()
	defer w.walMtx.RUnlock()

	if w.walClosed {
		return ErrWALClosed
	}

	start := time.Now()

	// Garbage collect series that haven't received an update since mint.
	w.gc(mint)
	w.logger.Info("series GC completed", "duration", time.Since(start))

	first, last, err := wlog.Segments(w.wal.Dir())
	if err != nil {
		return fmt.Errorf("get segment range: %w", err)
	}

	// Start a new segment, so low ingestion volume instance don't have more WAL
	// than needed.
	_, err = w.wal.NextSegment()
	if err != nil {
		return fmt.Errorf("next segment: %w", err)
	}

	last-- // Never consider last segment for checkpoint.
	if last < 0 {
		return nil // no segments yet.
	}

	// The lower two thirds of segments should contain mostly obsolete samples.
	// If we have less than two segments, it's not worth checkpointing yet.
	last = first + (last-first)*2/3
	if last <= first {
		return nil
	}

	keep := func(id chunks.HeadSeriesRef) bool {
		if w.series.GetByID(id) != nil {
			return true
		}

		seg, ok := w.deleted[id]
		return ok && seg > last
	}

	w.metrics.checkpointCreationTotal.Inc()

	// Start-timestamp (ST) native storage is an experimental, off-by-default
	// upstream feature. TODO: expose it as config, matching how upstream
	// documents the feature flag:
	// https://prometheus.io/docs/prometheus/latest/feature_flags/#start-timestamp-st-native-storage
	const enableSTStorage = false
	// Alloy does not read the min valid time record, so skip writing it.
	const writeMinValidTime = false

	if _, err = wlog.Checkpoint(w.logger, w.wal, first, last, keep, mint, enableSTStorage, writeMinValidTime); err != nil {
		w.metrics.checkpointCreationFail.Inc()
		var cerr *wlog.CorruptionErr
		if errors.As(err, &cerr) {
			w.metrics.walCorruptionsTotal.Inc()
		}
		return fmt.Errorf("create checkpoint: %w", err)
	}
	if err := w.wal.Truncate(last + 1); err != nil {
		// If truncating fails, we'll just try again at the next checkpoint.
		// Leftover segments will just be ignored in the future if there's a checkpoint
		// that supersedes them.
		w.logger.Error("truncating segments failed", "err", err)
	}

	// The checkpoint is written and segments before it is truncated, so we no
	// longer need to track deleted series that are before it.
	for ref, segment := range w.deleted {
		if segment <= last {
			delete(w.deleted, ref)
			w.metrics.totalRemovedSeries.Inc()
		}
	}
	w.metrics.numDeletedSeries.Set(float64(len(w.deleted)))

	w.metrics.checkpointDeleteTotal.Inc()
	if err := wlog.DeleteCheckpoints(w.wal.Dir(), last); err != nil {
		// Leftover old checkpoints do not cause problems down the line beyond
		// occupying disk space.
		// They will just be ignored since a higher checkpoint exists.
		w.logger.Error("delete old checkpoints", "err", err)
		w.metrics.checkpointDeleteFail.Inc()
	}

	w.metrics.walTruncateDuration.Observe(time.Since(start).Seconds())

	w.logger.Info("WAL checkpoint complete",
		"first", first, "last", last, "duration", time.Since(start))
	return nil
}

// gc removes data before the minimum timestamp from the head.
func (w *Storage) gc(mint int64) {
	deleted := w.series.gc(mint)
	w.metrics.numActiveSeries.Sub(float64(len(deleted)))

	_, last, _ := wlog.Segments(w.wal.Dir())

	// We want to keep series records for any newly deleted series
	// until we've passed the last recorded segment. This prevents
	// the WAL having samples for series records that no longer exist.
	for ref := range deleted {
		w.deleted[ref] = last
	}

	w.metrics.numDeletedSeries.Set(float64(len(w.deleted)))
}

// Close closes the storage and all its underlying resources.
func (w *Storage) Close() error {
	w.walMtx.Lock()
	defer w.walMtx.Unlock()

	if w.walClosed {
		return fmt.Errorf("already closed")
	}
	w.walClosed = true

	if w.metrics != nil {
		w.metrics.Unregister()
	}
	return w.wal.Close()
}

type appender struct {
	w                      *Storage
	pendingSeries          []record.RefSeries
	pendingSamples         []record.RefSample
	pendingExamplars       []record.RefExemplar
	pendingHistograms      []record.RefHistogramSample
	pendingFloatHistograms []record.RefFloatHistogramSample
	pendingMetadata        []record.RefMetadata

	// Pointers to the series referenced by each element of pendingSamples.
	// Series lock is not held on elements.
	sampleSeries []*memSeries

	// Pointers to the series referenced by each element of pendingHistograms.
	// Series lock is not held on elements.
	histogramSeries []*memSeries

	// Pointers to the series referenced by each element of pendingFloatHistograms.
	// Series lock is not held on elements.
	floatHistogramSeries []*memSeries

	// Pointers to the series referenced by each element of pendingMetadata.
	// Series lock is not held on elements.
	metadataSeries []*memSeries

	// Set through SetOptions. The scrape loop sets it for staleness markers,
	// which must be dropped if the series already has a newer sample.
	discardOutOfOrder bool
}

var _ storage.Appender = (*appender)(nil)

func (a *appender) Append(ref storage.SeriesRef, l labels.Labels, t int64, v float64) (storage.SeriesRef, error) {
	series := a.w.series.GetByID(chunks.HeadSeriesRef(ref))
	if series == nil {
		var err error
		series, err = a.getOrCreate(l)
		if err != nil {
			return 0, err
		}
	}

	series.Lock()
	defer series.Unlock()

	if a.shouldDiscardOutOfOrder(series, t) {
		return 0, storage.ErrOutOfOrderSample
	}

	// NOTE(rfratto): always modify pendingSamples and sampleSeries together.
	a.pendingSamples = append(a.pendingSamples, record.RefSample{
		Ref: series.ref,
		T:   t,
		V:   v,
	})
	a.sampleSeries = append(a.sampleSeries, series)

	a.w.metrics.totalAppendedSamples.Inc()
	return storage.SeriesRef(series.ref), nil
}

func (a *appender) getOrCreate(l labels.Labels) (*memSeries, error) {
	// Ensure no empty or duplicate labels have gotten through. This mirrors the
	// equivalent validation code in the TSDB's headAppender.
	l = l.WithoutEmpty()
	if l.IsEmpty() {
		return nil, fmt.Errorf("empty labelset: %w", tsdb.ErrInvalidSample)
	}

	if lbl, dup := l.HasDuplicateLabelNames(); dup {
		return nil, fmt.Errorf("label name %q is not unique: %w", lbl, tsdb.ErrInvalidSample)
	}

	hash := l.Hash()

	series := a.w.series.GetByHash(hash, l)
	if series != nil {
		return series, nil
	}

	ref := chunks.HeadSeriesRef(a.w.nextRef.Inc())
	series = &memSeries{ref: ref, lset: l, lastTs: math.MinInt64}
	a.w.series.Set(hash, series)

	a.pendingSeries = append(a.pendingSeries, record.RefSeries{
		Ref:    series.ref,
		Labels: l,
	})

	a.w.metrics.numActiveSeries.Inc()
	a.w.metrics.totalCreatedSeries.Inc()

	return series, nil
}

func (a *appender) AppendExemplar(ref storage.SeriesRef, _ labels.Labels, e exemplar.Exemplar) (storage.SeriesRef, error) {
	readRef := chunks.HeadSeriesRef(ref)

	s := a.w.series.GetByID(readRef)
	if s == nil {
		return 0, fmt.Errorf("unknown series ref when trying to add exemplar: %d", readRef)
	}

	// Ensure no empty labels have gotten through.
	e.Labels = e.Labels.WithoutEmpty()

	// NOTE: prometheus moved exemplar validation into appenderBase.validateExemplar() to share logic with AppenderV2.
	if lbl, dup := e.Labels.HasDuplicateLabelNames(); dup {
		return 0, fmt.Errorf("label name %q is not unique: %w", lbl, tsdb.ErrInvalidExemplar)
	}

	// Exemplar label length does not include chars involved in text rendering such as quotes
	// equals sign, or commas. See definition of const ExemplarMaxLabelLength.
	labelSetLen := 0
	err := e.Labels.Validate(func(l labels.Label) error {
		labelSetLen += utf8.RuneCountInString(l.Name)
		labelSetLen += utf8.RuneCountInString(l.Value)

		if labelSetLen > exemplar.ExemplarMaxLabelSetLength {
			return storage.ErrExemplarLabelLength
		}
		return nil
	})
	if err != nil {
		return 0, err
	}

	// Check for duplicate vs last stored exemplar for this series, and discard those.
	// Otherwise, record the current exemplar as the latest.
	// Prometheus' TSDB returns 0 when encountering duplicates, so we do the same here.
	// TODO(@tpaschalis) The case of OOO exemplars is currently unique to
	// Native Histograms. Prometheus is tracking a (possibly different) fix to
	// this, we should revisit once they've settled on a solution.
	// https://github.com/prometheus/prometheus/issues/12971
	prevExemplar := a.w.series.GetLatestExemplar(s.ref)
	if prevExemplar != nil && (prevExemplar.Equals(e) || prevExemplar.Ts > e.Ts) {
		// Duplicate, don't return an error but don't accept the exemplar.
		return 0, nil
	}
	a.w.series.SetLatestExemplar(s.ref, &e)

	a.pendingExamplars = append(a.pendingExamplars, record.RefExemplar{
		Ref:    readRef,
		T:      e.Ts,
		V:      e.Value,
		Labels: e.Labels,
	})

	a.w.metrics.totalAppendedExemplars.Inc()
	return storage.SeriesRef(s.ref), nil
}

func (a *appender) AppendHistogram(ref storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram) (storage.SeriesRef, error) {
	if h != nil {
		if err := h.Validate(); err != nil {
			return 0, err
		}
	}

	if fh != nil {
		if err := fh.Validate(); err != nil {
			return 0, err
		}
	}

	series := a.w.series.GetByID(chunks.HeadSeriesRef(ref))
	if series == nil {
		var err error
		series, err = a.getOrCreate(l)
		if err != nil {
			return 0, err
		}
	}

	series.Lock()
	defer series.Unlock()

	if a.shouldDiscardOutOfOrder(series, t) {
		return 0, storage.ErrOutOfOrderSample
	}

	switch {
	case h != nil:
		// NOTE(rfratto): always modify pendingHistograms and histogramSeries
		// together.
		a.pendingHistograms = append(a.pendingHistograms, record.RefHistogramSample{
			Ref: series.ref,
			T:   t,
			H:   h,
		})
		a.histogramSeries = append(a.histogramSeries, series)
	case fh != nil:
		// NOTE(rfratto): always modify pendingFloatHistograms and
		// floatHistogramSeries together.
		a.pendingFloatHistograms = append(a.pendingFloatHistograms, record.RefFloatHistogramSample{
			Ref: series.ref,
			T:   t,
			FH:  fh,
		})
		a.floatHistogramSeries = append(a.floatHistogramSeries, series)
	}

	a.w.metrics.totalAppendedSamples.Inc()
	return storage.SeriesRef(series.ref), nil
}

// AppendSTZeroSample appends a synthetic zero sample at the start timestamp st
// ahead of the real sample at t, marking the point at which the cumulative
// series started or was reset. The zero sample is logged as an ordinary sample,
// so it is forwarded over both remote write 1.0 and 2.0.
func (a *appender) AppendSTZeroSample(ref storage.SeriesRef, l labels.Labels, t, st int64) (storage.SeriesRef, error) {
	if st >= t {
		return 0, storage.ErrSTNewerThanSample
	}

	series := a.w.series.GetByID(chunks.HeadSeriesRef(ref))
	if series == nil {
		var err error
		series, err = a.getOrCreate(l)
		if err != nil {
			return 0, err
		}
	}

	series.Lock()
	defer series.Unlock()

	// Skip the zero sample if the start timestamp is not strictly newer than the
	// last sample committed for this series; appending it would be out of order.
	// This is the common case: long-lived counters keep reporting the same start
	// timestamp on every push, so the zero sample is only emitted once - when the
	// series first appears or when its start timestamp advances (a counter
	// reset). lastTs is updated on Commit, so it reflects the last committed
	// batch.
	if st <= series.lastTs {
		return storage.SeriesRef(series.ref), storage.ErrOutOfOrderST
	}

	a.pendingSamples = append(a.pendingSamples, record.RefSample{
		Ref: series.ref,
		T:   st,
		V:   0,
	})
	a.sampleSeries = append(a.sampleSeries, series)

	a.w.metrics.totalAppendedSamples.Inc()
	return storage.SeriesRef(series.ref), nil
}

func (a *appender) UpdateMetadata(ref storage.SeriesRef, labels labels.Labels, meta metadata.Metadata) (storage.SeriesRef, error) {
	// Ensure the series exists by id or by labels before we try to update metadata.
	series := a.w.series.GetByID(chunks.HeadSeriesRef(ref))
	if series == nil {
		series = a.w.series.GetByHash(labels.Hash(), labels)
		if series != nil {
			ref = storage.SeriesRef(series.ref)
		}
	}
	if series == nil {
		return 0, fmt.Errorf("unknown series when trying to add metadata with SeriesRef: %d and labels: %s", ref, labels)
	}

	series.Lock()
	// TODO: If the WAL is empty, then on the very first commit
	// hasNewMetadata will always be true repeatedly for the same metadata.
	// This is because series.meta is still nil - it's only set after the first commit.
	// Fix this here and in the upstream Prometheus WAL.
	hasNewMetadata := series.meta == nil || *series.meta != meta
	series.Unlock()

	if hasNewMetadata {
		a.pendingMetadata = append(a.pendingMetadata, record.RefMetadata{
			Ref:  chunks.HeadSeriesRef(ref),
			Type: record.GetMetricType(meta.Type),
			Unit: meta.Unit,
			Help: meta.Help,
		})
		a.metadataSeries = append(a.metadataSeries, series)
		a.w.metrics.totalAppendedMetadata.Inc()
	}
	return ref, nil
}

// SetOptions applies to the samples appended after it is called. Out-of-order
// samples are accepted by default; DiscardOutOfOrder rejects them.
func (a *appender) SetOptions(opts *storage.AppendOptions) {
	a.discardOutOfOrder = opts != nil && opts.DiscardOutOfOrder
}

// shouldDiscardOutOfOrder reports whether a sample at t must be rejected
// because DiscardOutOfOrder is set and t is not after the last committed
// sample of the series. It returns false for an out-of-order sample when
// DiscardOutOfOrder is unset. Prometheus agent mode makes the same check
// when it has no out-of-order window. The caller must hold the series lock.
func (a *appender) shouldDiscardOutOfOrder(series *memSeries, t int64) bool {
	if !a.discardOutOfOrder || t > series.lastTs {
		return false
	}
	a.w.metrics.totalOutOfOrderSamples.Inc()
	return true
}

// AppendHistogramSTZeroSample appends a synthetic empty histogram at the start
// timestamp st ahead of the real histogram at t, marking a counter reset. Only
// the histogram's shape fields are replicated to avoid needless chunk creation
// downstream. See AppendSTZeroSample for the gating rationale.
func (a *appender) AppendHistogramSTZeroSample(ref storage.SeriesRef, l labels.Labels, t, st int64, h *histogram.Histogram, fh *histogram.FloatHistogram) (storage.SeriesRef, error) {
	if st >= t {
		return 0, storage.ErrSTNewerThanSample
	}

	series := a.w.series.GetByID(chunks.HeadSeriesRef(ref))
	if series == nil {
		var err error
		series, err = a.getOrCreate(l)
		if err != nil {
			return 0, err
		}
	}

	series.Lock()
	defer series.Unlock()

	if st <= series.lastTs {
		return storage.SeriesRef(series.ref), storage.ErrOutOfOrderST
	}

	switch {
	case h != nil:
		a.pendingHistograms = append(a.pendingHistograms, record.RefHistogramSample{
			Ref: series.ref,
			T:   st,
			H: &histogram.Histogram{
				// The zero sample represents a counter reset by definition.
				CounterResetHint: histogram.CounterReset,
				Schema:           h.Schema,
				ZeroThreshold:    h.ZeroThreshold,
				CustomValues:     h.CustomValues,
			},
		})
		a.histogramSeries = append(a.histogramSeries, series)
	case fh != nil:
		a.pendingFloatHistograms = append(a.pendingFloatHistograms, record.RefFloatHistogramSample{
			Ref: series.ref,
			T:   st,
			FH: &histogram.FloatHistogram{
				CounterResetHint: histogram.CounterReset,
				Schema:           fh.Schema,
				ZeroThreshold:    fh.ZeroThreshold,
				CustomValues:     fh.CustomValues,
			},
		})
		a.floatHistogramSeries = append(a.floatHistogramSeries, series)
	}

	a.w.metrics.totalAppendedSamples.Inc()
	return storage.SeriesRef(series.ref), nil
}

// Commit submits the collected samples and purges the batch.
func (a *appender) Commit() error {
	if err := a.log(); err != nil {
		return err
	}

	if a.w.notifier != nil {
		a.w.notifier.Notify()
	}

	a.clearData()
	a.w.appenderPool.Put(a)
	return nil
}

func (a *appender) log() error {
	a.w.walMtx.RLock()
	defer a.w.walMtx.RUnlock()

	if a.w.walClosed {
		return ErrWALClosed
	}

	var encoder record.Encoder
	buf := a.w.bufPool.Get().([]byte)
	defer func() {
		a.w.bufPool.Put(buf[:0]) //nolint:staticcheck
	}()

	if len(a.pendingSeries) > 0 {
		buf = encoder.Series(a.pendingSeries, buf)
		if err := a.w.wal.Log(buf); err != nil {
			return err
		}
		buf = buf[:0]
	}

	// Metadata needs to be written after series but before samples so we have a valid series ref for the metadata data
	// and that series ref can be associated to samples for metadata.
	if len(a.pendingMetadata) > 0 {
		buf = encoder.Metadata(a.pendingMetadata, buf)
		if err := a.w.wal.Log(buf); err != nil {
			return err
		}
		buf = buf[:0]
	}

	// Drop samples that are older than the last timestamp of their series. They
	// would be rejected by the remote, so they must not reach the WAL.
	lastTs := make(map[*memSeries]int64)
	var dropped int
	samples, sampleSeries := dropOutOfOrder(a.pendingSamples, a.sampleSeries, func(s record.RefSample) int64 { return s.T }, lastTs, &dropped)
	histograms, histogramSeries := dropOutOfOrder(a.pendingHistograms, a.histogramSeries, func(s record.RefHistogramSample) int64 { return s.T }, lastTs, &dropped)
	floatHistograms, floatHistogramSeries := dropOutOfOrder(a.pendingFloatHistograms, a.floatHistogramSeries, func(s record.RefFloatHistogramSample) int64 { return s.T }, lastTs, &dropped)
	a.w.metrics.totalOutOfOrderSamples.Add(float64(dropped))

	if len(samples) > 0 {
		buf = encoder.Samples(samples, buf)
		if err := a.w.wal.Log(buf); err != nil {
			return err
		}
		buf = buf[:0]
	}

	if len(histograms) > 0 {
		var customBucketsHistograms []record.RefHistogramSample
		buf, customBucketsHistograms = encoder.HistogramSamples(histograms, buf)
		if len(buf) > 0 {
			if err := a.w.wal.Log(buf); err != nil {
				return err
			}
			buf = buf[:0]
		}
		if len(customBucketsHistograms) > 0 {
			buf = encoder.CustomBucketsHistogramSamples(customBucketsHistograms, buf)
			if err := a.w.wal.Log(buf); err != nil {
				return fmt.Errorf("log custom buckets histograms: %w", err)
			}
			buf = buf[:0]
		}
	}

	if len(floatHistograms) > 0 {
		var customBucketsFloatHistograms []record.RefFloatHistogramSample
		buf, customBucketsFloatHistograms = encoder.FloatHistogramSamples(floatHistograms, buf)
		if len(buf) > 0 {
			if err := a.w.wal.Log(buf); err != nil {
				return err
			}
			buf = buf[:0]
		}
		if len(customBucketsFloatHistograms) > 0 {
			buf = encoder.CustomBucketsFloatHistogramSamples(customBucketsFloatHistograms, buf)
			if err := a.w.wal.Log(buf); err != nil {
				return fmt.Errorf("log custom buckets histograms: %w", err)
			}
			buf = buf[:0]
		}
	}

	// Exemplars should be logged after samples (float/native histogram/etc),
	// otherwise it might happen that we send the exemplars in a remote write
	// batch before the samples, which in turn means the exemplar is rejected
	// for missing series, since series are created due to samples.
	if len(a.pendingExamplars) > 0 {
		buf = encoder.Exemplars(a.pendingExamplars, buf)
		if err := a.w.wal.Log(buf); err != nil {
			return err
		}
		buf = buf[:0]
	}

	var series *memSeries
	for i, s := range samples {
		series = sampleSeries[i]
		if !series.updateTimestamp(s.T) {
			a.w.metrics.totalOutOfOrderSamples.Inc()
		}
	}
	for i, s := range histograms {
		series = histogramSeries[i]
		if !series.updateTimestamp(s.T) {
			a.w.metrics.totalOutOfOrderSamples.Inc()
		}
	}
	for i, s := range floatHistograms {
		series = floatHistogramSeries[i]
		if !series.updateTimestamp(s.T) {
			a.w.metrics.totalOutOfOrderSamples.Inc()
		}
	}
	for i, m := range a.pendingMetadata {
		series = a.metadataSeries[i]
		series.Lock()
		series.meta = &metadata.Metadata{Type: record.ToMetricType(m.Type), Unit: m.Unit, Help: m.Help}
		series.Unlock()
	}

	return nil
}

// dropOutOfOrder returns the samples, and the series they belong to, that are
// not older than the last timestamp of their series. lastTs tracks the latest
// timestamp seen per series in the current batch and is shared between sample
// types. The input slices are not modified, so a failed Commit can be retried.
func dropOutOfOrder[S any](pending []S, series []*memSeries, ts func(S) int64, lastTs map[*memSeries]int64, dropped *int) ([]S, []*memSeries) {
	var (
		kept       []S
		keptSeries []*memSeries
	)
	for i, s := range pending {
		ms := series[i]
		last, ok := lastTs[ms]
		if !ok {
			ms.Lock()
			last = ms.lastTs
			ms.Unlock()
		}
		if t := ts(s); t >= last {
			lastTs[ms] = t
		} else {
			*dropped++
			if kept == nil {
				kept = append(make([]S, 0, len(pending)), pending[:i]...)
				keptSeries = append(make([]*memSeries, 0, len(pending)), series[:i]...)
			}
			continue
		}
		if kept != nil {
			kept = append(kept, s)
			keptSeries = append(keptSeries, ms)
		}
	}
	if kept == nil {
		return pending, series
	}
	return kept, keptSeries
}

// clearData clears all pending data.
func (a *appender) clearData() {
	a.pendingSeries = a.pendingSeries[:0]
	a.pendingSamples = a.pendingSamples[:0]
	a.pendingHistograms = a.pendingHistograms[:0]
	a.pendingFloatHistograms = a.pendingFloatHistograms[:0]
	a.pendingExamplars = a.pendingExamplars[:0]
	a.pendingMetadata = a.pendingMetadata[:0]
	a.sampleSeries = a.sampleSeries[:0]
	a.histogramSeries = a.histogramSeries[:0]
	a.floatHistogramSeries = a.floatHistogramSeries[:0]
	a.metadataSeries = a.metadataSeries[:0]
	a.discardOutOfOrder = false
}

func (a *appender) Rollback() error {
	// Series are created in-memory regardless of rollback. This means we must
	// log them to the WAL, otherwise subsequent commits may reference a series
	// which was never written to the WAL.
	if err := a.logSeries(); err != nil {
		return err
	}

	a.clearData()
	a.w.appenderPool.Put(a)
	return nil
}

// logSeries logs only pending series records to the WAL.
func (a *appender) logSeries() error {
	a.w.walMtx.RLock()
	defer a.w.walMtx.RUnlock()

	if a.w.walClosed {
		return ErrWALClosed
	}

	if len(a.pendingSeries) > 0 {
		var encoder record.Encoder
		buf := a.w.bufPool.Get().([]byte)
		defer func() {
			a.w.bufPool.Put(buf[:0]) //nolint:staticcheck
		}()

		buf = encoder.Series(a.pendingSeries, buf)
		if err := a.w.wal.Log(buf); err != nil {
			return err
		}
		buf = buf[:0]
	}

	return nil
}
