package appenders

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb/tsdbutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/util/testappender"
)

func TestPassthrough_Append(t *testing.T) {
	collecting := testappender.NewCollectingAppender()
	samplesForwarded := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "test_samples_forwarded",
		Help: "Test samples forwarded",
	})
	a := NewPassthrough(collecting, 0, nil, samplesForwarded)

	testLabels := labels.FromStrings("metric", "test_metric", "job", "test_job")
	timestamp := time.Now().UnixMilli()
	value := 42.0

	// Test Append
	ref, err := a.Append(storage.SeriesRef(100), testLabels, timestamp, value)
	require.NoError(t, err)
	assert.Equal(t, storage.SeriesRef(100), ref)

	samples := collecting.CollectedSamples()
	require.Len(t, samples, 1)

	sample := samples[testLabels.String()]
	require.NotNil(t, sample)
	assert.Equal(t, timestamp, sample.Timestamp)
	assert.Equal(t, value, sample.Value)
	assert.Equal(t, testLabels, sample.Labels)

	expected := `
		# HELP test_samples_forwarded Test samples forwarded
		# TYPE test_samples_forwarded counter
		test_samples_forwarded 1
	`
	err = testutil.CollectAndCompare(samplesForwarded, strings.NewReader(expected), "test_samples_forwarded")
	require.NoError(t, err)
}

func TestPassthrough_AppendError(t *testing.T) {
	// Create a failing appender
	failingAppender := &failingAppender{}

	samplesForwarded := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "test_samples_forwarded",
		Help: "Test samples forwarded",
	})
	a := NewPassthrough(failingAppender, 0, nil, samplesForwarded)

	testLabels := labels.FromStrings("metric", "test_metric")
	timestamp := time.Now().UnixMilli()
	value := 42.0

	_, err := a.Append(storage.SeriesRef(100), testLabels, timestamp, value)
	require.Error(t, err)

	expected := `
		# HELP test_samples_forwarded Test samples forwarded
		# TYPE test_samples_forwarded counter
		test_samples_forwarded 0
	`
	err = testutil.CollectAndCompare(samplesForwarded, strings.NewReader(expected), "test_samples_forwarded")
	require.NoError(t, err)
}

func TestPassthrough_AppendHistogram(t *testing.T) {
	collecting := testappender.NewCollectingAppender()

	a := NewPassthrough(collecting, 0, nil, nil)

	testLabels := labels.FromStrings("histogram", "test_histogram")
	timestamp := time.Now().UnixMilli()

	// Create a test histogram
	h := &histogram.Histogram{
		Count:  10,
		Sum:    100.5,
		Schema: 1,
	}

	// Test AppendHistogram
	ref, err := a.AppendHistogram(storage.SeriesRef(200), testLabels, timestamp, h, nil)
	require.NoError(t, err)
	assert.Equal(t, storage.SeriesRef(200), ref)

	// Verify histogram was forwarded
	histograms := collecting.CollectedHistograms()
	require.Len(t, histograms, 1)

	histSample := histograms[testLabels.String()]
	require.NotNil(t, histSample)
	assert.Equal(t, timestamp, histSample.Timestamp)
	assert.Equal(t, testLabels, histSample.Labels)
	assert.Equal(t, h, histSample.Histogram)
	assert.Nil(t, histSample.FloatHistogram)
}

func TestPassthrough_UpdateMetadata(t *testing.T) {
	collecting := testappender.NewCollectingAppender()

	a := NewPassthrough(collecting, 0, nil, nil)

	testLabels := labels.FromStrings("metric", "test_metric")
	testMetadata := metadata.Metadata{
		Type: "counter",
		Help: "Test counter metric",
		Unit: "seconds",
	}

	// Test UpdateMetadata
	ref, err := a.UpdateMetadata(storage.SeriesRef(300), testLabels, testMetadata)
	require.NoError(t, err)
	assert.Equal(t, storage.SeriesRef(300), ref)

	// Verify metadata was forwarded
	m := collecting.CollectedMetadata()
	require.Len(t, m, 1)

	metadataEntry := m[testLabels.String()]
	assert.Equal(t, testMetadata, metadataEntry)
}

func TestPassthrough_Commit(t *testing.T) {
	collecting := testappender.NewCollectingAppender()

	samplesForwarded := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "test_samples_forwarded",
		Help: "Test samples forwarded",
	})
	writeLatency := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "test_write_latency",
		Help: "Test write latency",
	})
	a := NewPassthrough(collecting, 0, writeLatency, samplesForwarded)

	testLabels := labels.FromStrings("metric", "test_metric")
	timestamp := time.Now().UnixMilli()
	_, err := a.Append(storage.SeriesRef(100), testLabels, timestamp, 42.0)
	require.NoError(t, err)

	err = a.Commit()
	require.NoError(t, err)

	// Verify histogram recorded exactly one observation
	count := testutil.CollectAndCount(writeLatency, "test_write_latency")
	assert.Equal(t, 1, count, "should have recorded one latency observation")
}

func TestPassthrough_Rollback(t *testing.T) {
	collecting := testappender.NewCollectingAppender()

	samplesForwarded := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "test_samples_forwarded",
		Help: "Test samples forwarded",
	})
	writeLatency := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "test_write_latency",
		Help: "Test write latency",
	})
	a := NewPassthrough(collecting, 0, writeLatency, samplesForwarded)

	testLabels := labels.FromStrings("metric", "test_metric")
	timestamp := time.Now().UnixMilli()
	_, err := a.Append(storage.SeriesRef(100), testLabels, timestamp, 42.0)
	require.NoError(t, err)

	err = a.Rollback()
	require.NoError(t, err)

	// Verify histogram recorded exactly one observation
	count := testutil.CollectAndCount(writeLatency, "test_write_latency")
	assert.Equal(t, 1, count, "should have recorded one latency observation")
}

func TestPassthrough_AppendExemplar(t *testing.T) {
	collecting := testappender.NewCollectingAppender()

	a := NewPassthrough(collecting, 0, nil, nil)

	testLabels := labels.FromStrings("metric", "test_metric")
	testExemplar := exemplar.Exemplar{
		Labels: labels.FromStrings("trace_id", "12345"),
		Value:  1.0,
		Ts:     time.Now().UnixMilli(),
	}

	// The collecting appender ignores exemplars and returns the ref it gets, so
	// this checks that passthrough forwards the call and the ref.
	ref, err := a.AppendExemplar(storage.SeriesRef(400), testLabels, testExemplar)
	require.NoError(t, err)
	require.Equal(t, storage.SeriesRef(400), ref)
}

// failingAppender is a test appender that always returns an error on Append
type failingAppender struct{}

func (f *failingAppender) Append(ref storage.SeriesRef, _ labels.Labels, _ int64, _ float64) (storage.SeriesRef, error) {
	return ref, errors.New("append failed")
}

func (f *failingAppender) Commit() error {
	return nil
}

func (f *failingAppender) Rollback() error {
	return nil
}

func (f *failingAppender) SetOptions(*storage.AppendOptions) {}

func (f *failingAppender) AppendExemplar(ref storage.SeriesRef, _ labels.Labels, _ exemplar.Exemplar) (storage.SeriesRef, error) {
	return ref, errors.New("append exemplar failed")
}

func (f *failingAppender) AppendHistogram(ref storage.SeriesRef, _ labels.Labels, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	return ref, errors.New("append histogram failed")
}

func (f *failingAppender) AppendHistogramSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	return ref, errors.New("append histogram st zero failed")
}

func (f *failingAppender) UpdateMetadata(ref storage.SeriesRef, _ labels.Labels, _ metadata.Metadata) (storage.SeriesRef, error) {
	return ref, errors.New("update metadata failed")
}

func (f *failingAppender) AppendSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64) (storage.SeriesRef, error) {
	return ref, errors.New("append st zero failed")
}

func TestPassthroughV2_ZerosDeadRefs(t *testing.T) {
	child := &mockAppenderV2{}
	app := NewPassthroughV2(child, 10, newTestHistogram(), newTestCounter())

	lbls := labels.FromStrings("job", "test")
	_, err := app.Append(9, lbls, 0, 1, 1, nil, nil, storage.AppendV2Options{})
	require.NoError(t, err)
	_, err = app.Append(10, lbls, 0, 1, 1, nil, nil, storage.AppendV2Options{})
	require.NoError(t, err)

	require.Equal(t, []storage.SeriesRef{0, 10}, child.appendRefs)
}

func TestPassthroughV2_CountsFloatSamples(t *testing.T) {
	partialErr := &storage.AppendPartialError{ExemplarErrors: []storage.ExemplarError{{Err: storage.ErrOutOfOrderExemplar}}}
	hardErr := errors.New("append failed")

	for _, tc := range []struct {
		name          string
		h             *histogram.Histogram
		childErr      error
		expectedCount float64
	}{
		{name: "float sample", expectedCount: 1},
		{name: "float sample with exemplar errors", childErr: partialErr, expectedCount: 1},
		{name: "failed float sample", childErr: hardErr, expectedCount: 0},
		// Histograms aren't counted, to match the V1 passthrough.
		{name: "histogram sample", h: tsdbutil.GenerateTestHistogram(1), expectedCount: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			child := &mockAppenderV2{err: tc.childErr}
			samplesForwarded := newTestCounter()
			app := NewPassthroughV2(child, 0, newTestHistogram(), samplesForwarded)

			_, err := app.Append(0, labels.FromStrings("job", "test"), 0, 1, 1, tc.h, nil, storage.AppendV2Options{})
			require.ErrorIs(t, err, tc.childErr)
			require.Equal(t, tc.expectedCount, testutil.ToFloat64(samplesForwarded))
		})
	}
}

func TestPassthroughV2_CommitAndRollback(t *testing.T) {
	child := &mockAppenderV2{}
	app := NewPassthroughV2(child, 0, newTestHistogram(), newTestCounter())
	require.NoError(t, app.Commit())
	require.NoError(t, app.Rollback())
	require.Equal(t, 1, child.commitCalls)
	require.Equal(t, 1, child.rollbackCalls)
}

func TestPassthroughV2_AppendExemplars(t *testing.T) {
	lbls := labels.FromStrings("job", "test")
	exemplars := []exemplar.Exemplar{{Value: 1, Ts: 10, HasTs: true}}

	t.Run("zeros dead refs like Append", func(t *testing.T) {
		child := &mockAppenderV2{}
		app := NewPassthroughV2(child, 10, newTestHistogram(), newTestCounter()).(storage.ExemplarAppenderV2)

		_, err := app.AppendExemplars(9, lbls, exemplars)
		require.NoError(t, err)
		_, err = app.AppendExemplars(10, lbls, exemplars)
		require.NoError(t, err)

		require.Equal(t, []storage.SeriesRef{0, 10}, child.exemplarRefs)
	})

	t.Run("partial errors from the child are returned", func(t *testing.T) {
		partialErr := &storage.AppendPartialError{ExemplarErrors: []storage.ExemplarError{{Index: 1, Err: storage.ErrOutOfOrderExemplar}}}
		child := &mockAppenderV2{exemplarErr: partialErr}
		app := NewPassthroughV2(child, 0, newTestHistogram(), newTestCounter()).(storage.ExemplarAppenderV2)

		_, err := app.AppendExemplars(1, lbls, exemplars)
		var got *storage.AppendPartialError
		require.ErrorAs(t, err, &got)
		require.Equal(t, partialErr.ExemplarErrors, got.ExemplarErrors)
	})

	t.Run("child without exemplar support", func(t *testing.T) {
		app := NewPassthroughV2(&noExemplarAppenderV2{AppenderV2: &mockAppenderV2{}}, 0, newTestHistogram(), newTestCounter()).(storage.ExemplarAppenderV2)

		_, err := app.AppendExemplars(1, lbls, exemplars)
		require.ErrorContains(t, err, "does not support appending exemplars")
	})
}
