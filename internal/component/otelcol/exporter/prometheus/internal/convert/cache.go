package convert

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/model/timestamp"
	"github.com/prometheus/prometheus/storage"
)

// memorySeries is an in-memory series mapped from an OpenTelemetry Collector
// data point.
type memorySeries struct {
	// We shouldn't need an RWMutex here because there should only ever be
	// exactly one goroutine for each memory series, since each series is
	// intended to be unique.
	sync.Mutex

	labels   labels.Labels     // Labels used for writing.
	metadata map[string]string // Extra (optional) metadata used for conversion.

	id storage.SeriesRef // id returned by storage.Appender.

	timestamp time.Time // Timestamp used for out-of-order detection.
	lastSeen  time.Time // Timestamp used for garbage collection.

	lastZeroST int64 // Start timestamp of the last injected zero sample; injects it at most once per start timestamp.

	exemplarTimestamp time.Time // Timestamp used for exemplars out-of-order detection.

	value float64 // Value used for writing.
}

func newMemorySeries(metadata map[string]string, labels labels.Labels) *memorySeries {
	return &memorySeries{
		metadata: metadata,
		labels:   labels,
	}
}

// Metadata returns a metadata value by key.
func (series *memorySeries) Metadata(key string) string {
	if series.metadata == nil {
		return ""
	}
	return series.metadata[key]
}

// Timestamp returns the current timestamp of this series.
func (series *memorySeries) Timestamp() time.Time {
	series.Lock()
	defer series.Unlock()
	return series.timestamp
}

// SetTimestamp updates the current timestamp of this series.
func (series *memorySeries) SetTimestamp(newTime time.Time) {
	// TODO(rfratto): does this need to be a CAS-style function instead?
	series.Lock()
	defer series.Unlock()
	series.timestamp = newTime
}

func (series *memorySeries) SetExemplarTimestamp(newTime time.Time) {
	series.Lock()
	defer series.Unlock()
	series.exemplarTimestamp = newTime
}

func (series *memorySeries) ExemplarTimestamp() time.Time {
	series.Lock()
	defer series.Unlock()
	return series.exemplarTimestamp
}

// LastSeen returns the timestamp when this series was last seen.
func (series *memorySeries) LastSeen() time.Time {
	series.Lock()
	defer series.Unlock()
	return series.lastSeen
}

// Ping updates the last seen timestamp of this series.
func (series *memorySeries) Ping() {
	series.Lock()
	defer series.Unlock()
	series.lastSeen = time.Now()
}

// Value gets the current value of this series.
func (series *memorySeries) Value() float64 {
	series.Lock()
	defer series.Unlock()
	return series.value
}

// SetValue updates the current value of this series.
func (series *memorySeries) SetValue(newValue float64) {
	// TODO(rfratto): does this need to be a CAS-style function instead?
	series.Lock()
	defer series.Unlock()
	series.value = newValue
}

// writeOptions describe what is written together with the sample of a series.
type writeOptions struct {
	// st is the start timestamp of the sample. 0 means unknown.
	st int64
	// h and fh are set for native histograms, instead of the float value of the
	// series.
	h  *histogram.Histogram
	fh *histogram.FloatHistogram
	// exemplars of the sample.
	exemplars []exemplar.Exemplar
	// skipSample is set if the sample is out of order, i.e. older than the newest
	// sample already written for the series, and must not be written.
	// Its start timestamp and exemplars are still written.
	skipSample bool

	// log and logArgs report the errors of the start timestamp and the exemplars.
	log     *slog.Logger
	logArgs []any
}

// WriteTo appends the sample of the series to app, together with its start
// timestamp and exemplars, in this order.
func (series *memorySeries) WriteTo(app storage.Appender, ts time.Time, o writeOptions) error {
	series.Lock()
	defer series.Unlock()

	t := timestamp.FromTime(ts)
	isHistogram := o.h != nil || o.fh != nil

	// The appender rejects start timestamps that are not strictly older than the
	// sample (ErrSTNewerThanSample) or that would be out of order (ErrOutOfOrderST).
	// Both are expected - the latter is the steady-state case for long-lived
	// counters - and are not logged.
	err := series.writeSTZeroSample(app, t, o)
	if err != nil && !errors.Is(err, storage.ErrOutOfOrderST) && !errors.Is(err, storage.ErrSTNewerThanSample) {
		msg := "failed to inject start-timestamp zero sample"
		if isHistogram {
			msg = "failed to inject start-timestamp zero histogram"
		}
		o.log.Debug(msg, "series", series.labels.String(), "err", err)
	}

	var sampleErr error
	switch {
	case o.skipSample:
		// Out of order: no sample, but the exemplars below are still written.
	case isHistogram:
		_, sampleErr = app.AppendHistogram(series.id, series.labels, t, o.h, o.fh)
		if sampleErr != nil {
			// The exemplars of a native histogram follow its sample.
			return sampleErr
		}
	default:
		var newID storage.SeriesRef
		newID, sampleErr = app.Append(series.id, series.labels, t, series.value)
		if sampleErr == nil && newID != series.id {
			series.id = newID
		}
	}

	for _, e := range o.exemplars {
		if _, err := app.AppendExemplar(series.id, series.labels, e); err != nil {
			o.log.Error("failed to add exemplar", append(o.logArgs, "err", err)...)
		}
	}

	return sampleErr
}

// writeSTZeroSample appends a synthetic zero sample (or an empty histogram, if
// o has one) at the start timestamp of o ahead of the sample at t. It injects it
// at most once per start timestamp, so multiple data points of the same series
// in one batch don't each emit a duplicate zero. The caller must hold the lock.
func (series *memorySeries) writeSTZeroSample(app storage.Appender, t int64, o writeOptions) error {
	if o.st == 0 || o.st <= series.lastZeroST {
		return nil
	}

	var (
		newID storage.SeriesRef
		err   error
	)
	if o.h != nil || o.fh != nil {
		newID, err = app.AppendHistogramSTZeroSample(series.id, series.labels, t, o.st, o.h, o.fh)
	} else {
		newID, err = app.AppendSTZeroSample(series.id, series.labels, t, o.st)
	}
	if err != nil {
		return err
	}

	if newID != series.id {
		series.id = newID
	}
	series.lastZeroST = o.st

	return nil
}

type memoryMetadata struct {
	sync.Mutex

	// ID returned by the underlying storage.Appender.
	ID   storage.SeriesRef
	Name string

	lastSeen time.Time
	metadata metadata.Metadata

	// Used for determining when a write needs to occur.
	lastWrite, lastUpdate time.Time
}

// WriteTo writes the metadata to app if the metadata has changed since the
// last update, otherwise WriteTo is a no-op.
func (md *memoryMetadata) WriteTo(app storage.Appender, ts time.Time) error {
	md.Lock()
	defer md.Unlock()

	if !md.lastWrite.Before(md.lastUpdate) {
		return nil
	}

	labels := labels.FromStrings(model.MetricNameLabel, md.Name)

	ref, err := app.UpdateMetadata(md.ID, labels, md.metadata)
	if err != nil {
		return err
	}
	if ref != md.ID {
		md.ID = ref
	}

	md.lastWrite = md.lastUpdate
	return nil
}

// Update updates the metadata used by md. The next call to WriteTo will write
// the new metadata only if m is different from the last metadata stored.
func (md *memoryMetadata) Update(m metadata.Metadata) {
	md.Lock()
	defer md.Unlock()

	md.lastSeen = time.Now()

	// Metadata hasn't changed; don't do anything.
	if m == md.metadata {
		return
	}

	md.metadata = m
	md.lastUpdate = time.Now()
}
