package convert

import (
	"errors"
	"sync"
	"time"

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

	id storage.SeriesRef // id returned by storage.AppenderV2.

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

// writeOptions carries what is appended together with a series' sample.
type writeOptions struct {
	// st is the start timestamp of the sample. 0 means unknown. The appender
	// decides how to store it, for example by injecting a zero sample.
	st int64
	// h and fh are set instead of the series' float value for native histograms.
	h  *histogram.Histogram
	fh *histogram.FloatHistogram
	// exemplars of the sample.
	exemplars []exemplar.Exemplar
	// md is attached to the sample, together with the name of its metric family.
	// It is nil if metadata is disabled.
	md *memoryMetadata
}

// WriteTo appends the sample of the series to app, together with the start
// timestamp, exemplars and metadata of o. This is one AppenderV2 call.
func (series *memorySeries) WriteTo(app storage.AppenderV2, ts time.Time, o writeOptions) error {
	series.Lock()
	defer series.Unlock()

	// Inject the zero sample at most once per start timestamp, so multiple data
	// points of the same series in one batch don't each emit a duplicate zero.
	st := o.st
	if st != 0 && st <= series.lastZeroST {
		st = 0
	}

	opts := storage.AppendV2Options{Exemplars: o.exemplars}
	if o.md != nil {
		// AppenderV2 wants the metadata with every sample, even if it did not change.
		opts.MetricFamilyName = o.md.Name
		opts.Metadata = o.md.Get()
	}

	newID, err := app.Append(series.id, series.labels, st, timestamp.FromTime(ts), series.value, o.h, o.fh, opts)
	// A partial error means the sample was written but some exemplars were not.
	if err != nil && !errors.Is(err, &storage.AppendPartialError{}) {
		return err
	}

	if newID != series.id {
		series.id = newID
	}
	if st != 0 {
		series.lastZeroST = st
	}

	return err
}

type memoryMetadata struct {
	sync.Mutex

	Name string

	lastSeen time.Time
	metadata metadata.Metadata
}

// Get returns the metadata.
func (md *memoryMetadata) Get() metadata.Metadata {
	md.Lock()
	defer md.Unlock()
	return md.metadata
}

// Update updates the metadata used by md.
func (md *memoryMetadata) Update(m metadata.Metadata) {
	md.Lock()
	defer md.Unlock()

	md.lastSeen = time.Now()
	md.metadata = m
}
