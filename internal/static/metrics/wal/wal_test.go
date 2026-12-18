package wal

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb"
	"github.com/prometheus/prometheus/tsdb/chunks"
	"github.com/prometheus/prometheus/tsdb/record"
	"github.com/prometheus/prometheus/tsdb/tsdbutil"
	"github.com/prometheus/prometheus/tsdb/wlog"
	"github.com/prometheus/prometheus/util/compression"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/util"
)

func TestStorage_InvalidSeries(t *testing.T) {
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	app := s.Appender(t.Context())

	// Samples
	_, err = app.Append(0, labels.Labels{}, 0, 0)
	require.Error(t, err, "should reject empty labels")

	_, err = app.Append(0, labels.FromStrings("a", "1", "a", "2"), 0, 0)
	require.Error(t, err, "should reject duplicate labels")

	// Sanity check: valid series
	sRef, err := app.Append(0, labels.FromStrings("a", "1"), 0, 0)
	require.NoError(t, err, "should not reject valid series")

	// Exemplars
	_, err = app.AppendExemplar(0, labels.EmptyLabels(), exemplar.Exemplar{})
	require.Error(t, err, "should reject unknown series ref")

	e := exemplar.Exemplar{Labels: labels.FromStrings("a", "1", "a", "2")}
	_, err = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	require.ErrorIs(t, err, tsdb.ErrInvalidExemplar, "should reject duplicate labels")

	e = exemplar.Exemplar{Labels: labels.FromStrings("a_somewhat_long_trace_id", "nYJSNtFrFTY37VR7mHzEE/LIDt7cdAQcuOzFajgmLDAdBSRHYPDzrxhMA4zz7el8naI/AoXFv9/e/G0vcETcIoNUi3OieeLfaIRQci2oa")}
	_, err = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	require.ErrorIs(t, err, storage.ErrExemplarLabelLength, "should reject too long label length")

	// Sanity check: valid exemplars
	e = exemplar.Exemplar{Labels: labels.FromStrings("a", "1"), Value: 20, Ts: 10, HasTs: true}
	_, err = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	require.NoError(t, err, "should not reject valid exemplars")
}

func TestStorage(t *testing.T) {
	walDir := t.TempDir()

	onNotify := util.NewWaitTrigger()
	notifier := &fakeNotifier{NotitfyFunc: onNotify.Trigger}

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()
	s.SetNotifier(notifier)

	app := s.Appender(t.Context())

	// Write some samples
	payload := buildMixedTypeSeries(0)
	for _, metric := range payload {
		metric.Write(t, app)
	}

	require.NoError(t, app.Commit())

	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	names := []string{}
	for _, series := range collector.series {
		names = append(names, series.Labels.Get("__name__"))
	}
	require.Equal(t, payload.SeriesNames(), names)

	expectedSamples, expectedHistograms, expectedFloatHistograms := payload.ExpectedSamples()
	actualSamples := collector.samples
	sort.Sort(byRefSample(actualSamples))
	require.Equal(t, expectedSamples, actualSamples)

	actualHistograms := collector.histograms
	sort.Sort(byRefHistogramSample(actualHistograms))
	require.Equal(t, expectedHistograms, actualHistograms)

	actualFloatHistograms := collector.floatHistograms
	sort.Sort(byRefFloatHistogramSample(actualFloatHistograms))
	require.Equal(t, expectedFloatHistograms, actualFloatHistograms)

	expectedExemplars := payload.ExpectedExemplars()
	actualExemplars := collector.exemplars
	sort.Sort(byRefExemplar(actualExemplars))
	require.Equal(t, expectedExemplars, actualExemplars)
}

func TestStorage_RepeatedCommitWithMetadata(t *testing.T) {
	walDir := t.TempDir()

	onNotify := util.NewWaitTrigger()
	notifier := &fakeNotifier{NotitfyFunc: onNotify.Trigger}

	reg := prometheus.NewRegistry()
	s, err := NewStorage(logging.NewSlogNop(), reg, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()
	s.SetNotifier(notifier)

	app := s.Appender(t.Context())

	// Keep track of the information going into the WAL so we can verify it later.
	// When we check the "actual" data in commit 2, we need to also include the information from commit 1.
	expectedSamples := []record.RefSample{}
	expectedHistograms := []record.RefHistogramSample{}
	expectedFloatHistograms := []record.RefFloatHistogramSample{}

	for i := 0; i < 4; i++ {
		t.Run(fmt.Sprintf("Commit %d", i), func(t *testing.T) {
			// Write some samples
			payload := buildMixedTypeSeries(int64(i * 100))

			for _, metric := range payload {
				metric.Write(t, app)
			}

			require.NoError(t, app.Commit())

			collector := walDataCollector{}
			replayer := walReplayer{w: &collector}
			require.NoError(t, replayer.Replay(s.wal.Dir()))

			names := []string{}
			for _, series := range collector.series {
				names = append(names, series.Labels.Get("__name__"))
			}
			require.Equal(t, payload.SeriesNames(), names)

			commit1Samples, commit1Histograms, commit1FloatHistograms := payload.ExpectedSamples()

			expectedSamples = append(expectedSamples, commit1Samples...)
			expectedHistograms = append(expectedHistograms, commit1Histograms...)
			expectedFloatHistograms = append(expectedFloatHistograms, commit1FloatHistograms...)

			actualSamples := collector.samples
			require.Equal(t, expectedSamples, actualSamples)

			actualHistograms := collector.histograms
			require.Equal(t, expectedHistograms, actualHistograms)

			actualFloatHistograms := collector.floatHistograms
			require.Equal(t, expectedFloatHistograms, actualFloatHistograms)

			// TODO: Verify exemplars were written
			// expectedExemplars := payload.ExpectedExemplars()
			// actualExemplars := collector.exemplars
			// sort.Sort(byRefExemplar(actualExemplars))
			// require.Equal(t, expectedExemplars, actualExemplars)

			// Verify metadata was written.
			// The amount of metadata is always the same after every Commit(), because only the first Commit() added metadata.
			// TODO: Actually the metadata should be len(payload). Fix the issue causing it to be 2*len(payload).
			require.Len(t, collector.metadata, 2*len(payload), "Expected metadata for each series")

			// Build a map from Ref to series name for type verification
			refToName := make(map[chunks.HeadSeriesRef]string)
			for _, s := range collector.series {
				refToName[s.Ref] = s.Labels.Get("__name__")
			}

			// Expected types based on series name
			expectedTypes := map[string]uint8{
				"float_series":      record.GetMetricType("gauge"),
				"integer histogram": record.GetMetricType("histogram"),
				"float histogram":   record.GetMetricType("histogram"),
				"integer NHCB":      record.GetMetricType("histogram"),
				"float NHCB":        record.GetMetricType("histogram"),
			}

			for _, meta := range collector.metadata {
				name := refToName[meta.Ref]
				expectedType, ok := expectedTypes[name]
				require.True(t, ok, "Unknown series name: %s", name)
				require.Equal(t, expectedType, meta.Type, "Wrong metric type for %s", name)
				require.Equal(t, "bytes", meta.Unit)
				require.NotEmpty(t, meta.Help)
			}

			require.NoError(t, onNotify.Wait(time.Minute), "Expected Notify to be called")
		})
	}

	expectedMetrics := `# HELP prometheus_remote_write_wal_metadata_updates_total Total number of metadata updates sent through the WAL
# TYPE prometheus_remote_write_wal_metadata_updates_total counter
prometheus_remote_write_wal_metadata_updates_total 10
# HELP prometheus_remote_write_wal_samples_appended_total Total number of samples appended to the WAL
# TYPE prometheus_remote_write_wal_samples_appended_total counter
prometheus_remote_write_wal_samples_appended_total 40
`

	err = testutil.GatherAndCompare(
		reg,
		strings.NewReader(expectedMetrics),
		"prometheus_remote_write_wal_metadata_updates_total",
		"prometheus_remote_write_wal_samples_appended_total",
	)
	require.NoError(t, err)
}

func TestStorage_Rollback(t *testing.T) {
	walDir := t.TempDir()
	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, s.Close())
	})

	app := s.Appender(t.Context())

	payload := buildSeries([]string{"foo", "bar", "baz", "blerg"})
	for _, metric := range payload {
		metric.Write(t, app)
	}

	require.NoError(t, app.Rollback())

	var collector walDataCollector

	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	require.Len(t, collector.series, 4, "Series records should be written on Rollback")
	require.Len(t, collector.samples, 0, "Samples should not be written on rollback")
	require.Len(t, collector.exemplars, 0, "Exemplars should not be written on rollback")
	require.Len(t, collector.histograms, 0, "Histograms should not be written on rollback")
	require.Len(t, collector.floatHistograms, 0, "Native histograms should not be written on rollback")
}

// TestAppenderBufferResetAfterWALWriteError verifies that a failed wal.Log
// call does not return a dirty buffer to the pool, which would splice the
// next commit's record onto the tail of the failed one. It forces the
// failure by closing the underlying WAL directly (bypassing Storage.Close,
// which would set walClosed and make log/logSeries return early).
func TestAppenderBufferResetAfterWALWriteError(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(*appender)
		log     func(*appender) error
	}{
		{
			name: "log",
			prepare: func(a *appender) {
				a.pendingSamples = append(a.pendingSamples, record.RefSample{Ref: 1, T: 1, V: 1})
				a.sampleSeries = append(a.sampleSeries, &memSeries{ref: 1})
			},
			log: func(a *appender) error {
				return a.log()
			},
		},
		{
			name: "logSeries",
			prepare: func(a *appender) {
				a.pendingSeries = append(a.pendingSeries, record.RefSeries{
					Ref:    1,
					Labels: labels.FromStrings("__name__", "test_metric"),
				})
			},
			log: func(a *appender) error {
				return a.logSeries()
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s, err := NewStorage(logging.NewSlogNop(), nil, t.TempDir())
			require.NoError(t, err)

			app := s.Appender(t.Context()).(*appender)
			test.prepare(app)

			require.NoError(t, s.wal.Close())

			for range 100 {
				s.bufPool.New = func() any {
					return make([]byte, 0, 1024)
				}
				require.Error(t, test.log(app))

				// A pool may discard buffers, especially under -race. Disable New so
				// a fresh buffer cannot satisfy the assertion.
				s.bufPool.New = nil
				buf := s.bufPool.Get()
				if buf == nil {
					continue
				}
				require.Empty(t, buf.([]byte))
				return
			}
			t.Fatal("no buffer returned from pool after 100 attempts")
		})
	}
}

func TestStorage_DuplicateExemplarsIgnored(t *testing.T) {
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	app := s.Appender(t.Context())

	sRef, err := app.Append(0, labels.FromStrings("a", "1"), 0, 0)
	require.NoError(t, err, "should not reject valid series")

	// If the Labels, Value or Timestamp are different than the last exemplar,
	// then a new one should be appended; Otherwise, it should be skipped.
	e := exemplar.Exemplar{Labels: labels.FromStrings("a", "1"), Value: 20, Ts: 10, HasTs: true}
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)

	e.Labels = labels.FromStrings("b", "2")
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)

	e.Value = 42
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)

	e.Ts = 25
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)

	e.Ts = 24
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)

	require.NoError(t, app.Commit())
	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	// We had 11 calls to AppendExemplar but only 4 of those should have gotten through.
	require.Equal(t, 4, len(collector.exemplars))
}

func TestStorage_ExistingWAL(t *testing.T) {
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)

	app := s.Appender(t.Context())
	payload := buildSeries([]string{"foo", "bar", "baz", "blerg"})

	// Write half of the samples.
	for _, metric := range payload[0 : len(payload)/2] {
		metric.Write(t, app)
	}

	require.NoError(t, app.Commit())
	require.NoError(t, s.Close())

	// We need to wait a little bit for the previous store to finish
	// flushing.
	time.Sleep(time.Millisecond * 150)

	// Create a new storage, write the other half of samples.
	s, err = NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	// Verify that the storage picked up existing series when it
	// replayed the WAL.
	for series := range s.series.iterator().Channel() {
		require.Greater(t, series.lastTs, int64(0), "series timestamp not updated")
	}

	app = s.Appender(t.Context())

	for _, metric := range payload[len(payload)/2:] {
		metric.Write(t, app)
	}

	require.NoError(t, app.Commit())

	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	names := []string{}
	for _, series := range collector.series {
		names = append(names, series.Labels.Get("__name__"))
	}
	require.Equal(t, payload.SeriesNames(), names)

	expectedSamples, _, _ := payload.ExpectedSamples()
	actualSamples := collector.samples
	sort.Sort(byRefSample(actualSamples))
	require.Equal(t, expectedSamples, actualSamples)

	expectedExemplars := payload.ExpectedExemplars()
	actualExemplars := collector.exemplars
	sort.Sort(byRefExemplar(actualExemplars))
	require.Equal(t, expectedExemplars, actualExemplars)
}

// TestStorage_ExistingWAL_Replay covers what a reopened Storage recovers from
// the WAL. Every case goes through NewStorage rather than the test-only
// walReplayer, which decodes record types loadWAL does not and so hides gaps
// between what the appender writes and what replay accepts.
func TestStorage_ExistingWAL_Replay(t *testing.T) {
	tests := []struct {
		name    string
		payload func() seriesList
		// checkpoint forces enough segments that Truncate writes a checkpoint,
		// which carries series and metadata records forward.
		checkpoint bool
		// extraCommit runs against the same Storage after the payload commit.
		extraCommit func(t *testing.T, s *Storage, payload seriesList)
		// injectAfterClose writes directly to the WAL once the Storage is closed,
		// for records the appender cannot produce.
		injectAfterClose func(t *testing.T, walDir string, payload seriesList)
		verify           func(t *testing.T, s *Storage, payload seriesList)
	}{
		{
			name:       "plain samples",
			payload:    func() seriesList { return buildSeries([]string{"foo", "bar", "baz", "blerg"}) },
			checkpoint: true,
			verify: func(t *testing.T, s *Storage, payload seriesList) {
				require.Equal(t, uint64(len(payload)), s.nextRef.Load(), "cached ref ID should be equal to the number of series written")
			},
		},
		{
			name:    "mixed types with metadata",
			payload: func() seriesList { return buildMixedTypeSeries(0) },
			verify:  requireMetadataReplayed,
		},
		{
			name:       "mixed types with metadata, after checkpoint",
			payload:    func() seriesList { return buildMixedTypeSeries(0) },
			checkpoint: true,
			verify:     requireMetadataReplayed,
		},
		{
			name:    "custom buckets histograms only",
			payload: func() seriesList { return buildCustomBucketsSeries(0) },
			extraCommit: func(t *testing.T, s *Storage, payload seriesList) {
				// A plain sample in its own commit after the custom-buckets-only
				// one, which is the commit that used to write an empty record.
				app := s.Appender(t.Context())
				lbls := labels.FromStrings("__name__", payload[0].name)
				_, err := app.Append(*payload[0].ref, lbls, 500, 5)
				require.NoError(t, err)
				require.NoError(t, app.Commit())
			},
			verify: func(t *testing.T, s *Storage, payload seriesList) {
				series := s.series.GetByID(chunks.HeadSeriesRef(*payload[0].ref))
				require.NotNil(t, series, "series should have survived replay")
				require.Equal(t, int64(500), series.lastTs, "sample committed after the custom-buckets-only commit should have survived replay")
			},
		},
		{
			// A record type loadWAL does not know must not cost us the records
			// that follow it. Alloy v1.11.0 through v1.19.2 wrote such records.
			name:    "unknown record type",
			payload: func() seriesList { return buildSeries([]string{"foo"}) },
			injectAfterClose: func(t *testing.T, walDir string, payload seriesList) {
				w, err := wlog.New(nil, nil, SubDirectory(walDir), compression.Snappy)
				require.NoError(t, err)

				var enc record.Encoder
				ref := chunks.HeadSeriesRef(*payload[0].ref)
				// The unknown record has to precede a real one, or there is
				// nothing left for replay to lose.
				require.NoError(t, w.Log([]byte{99}))
				require.NoError(t, w.Log(enc.Samples([]record.RefSample{{Ref: ref, T: 900, V: 9}}, nil)))
				require.NoError(t, w.Close())
			},
			verify: func(t *testing.T, s *Storage, payload seriesList) {
				series := s.series.GetByID(chunks.HeadSeriesRef(*payload[0].ref))
				require.NotNil(t, series, "series %q missing after replay", payload[0].name)
				require.Equal(t, int64(900), series.lastTs, "sample written after the unknown record should have survived replay")
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			walDir := t.TempDir()
			payload := tc.payload()

			s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
			require.NoError(t, err)

			app := s.Appender(t.Context())
			for _, metric := range payload {
				metric.Write(t, app)
			}
			require.NoError(t, app.Commit())

			if tc.extraCommit != nil {
				tc.extraCommit(t, s, payload)
			}

			if tc.checkpoint {
				for i := 0; i < 5; i++ {
					_, err := s.wal.NextSegmentSync()
					require.NoError(t, err)
				}
				// A mint of 0 keeps every series active so it lands in the checkpoint.
				require.NoError(t, s.Truncate(0))
			}

			require.NoError(t, s.Close())
			// We need to wait a little bit for the previous store to finish flushing.
			time.Sleep(time.Millisecond * 150)

			if tc.injectAfterClose != nil {
				tc.injectAfterClose(t, walDir, payload)
			}

			s, err = NewStorage(logging.NewSlogNop(), nil, walDir)
			require.NoError(t, err)
			defer func() {
				require.NoError(t, s.Close())
			}()

			tc.verify(t, s, payload)
		})
	}
}

// requireMetadataReplayed asserts every series in the payload came back from
// replay with the metadata it was written with.
func requireMetadataReplayed(t *testing.T, s *Storage, payload seriesList) {
	t.Helper()

	for _, p := range payload {
		expected := p.samples[len(p.samples)-1].meta
		require.NotNil(t, expected, "fixture series %q carries no metadata", p.name)

		series := s.series.GetByID(chunks.HeadSeriesRef(*p.ref))
		require.NotNil(t, series, "series %q missing after replay", p.name)
		require.NotNil(t, series.meta, "series %q lost its metadata on replay", p.name)
		require.Equal(t, *expected, *series.meta, "series %q", p.name)
	}
}

func TestStorage_Truncate(t *testing.T) {
	// Same as before but now do the following:
	// after writing all the data, forcefully create 4 more segments,
	// then do a truncate of a timestamp for _some_ of the data.
	// then read data back in. Expect to only get the latter half of data.
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	app := s.Appender(t.Context())

	payload := buildSeries([]string{"foo", "bar", "baz", "blerg"})

	for _, metric := range payload {
		metric.Write(t, app)
	}

	require.NoError(t, app.Commit())

	// Forcefully create a bunch of new segments so when we truncate
	// there's enough segments to be considered for truncation.
	for i := 0; i < 5; i++ {
		_, err := s.wal.NextSegmentSync()
		require.NoError(t, err)
	}

	// Truncate half of the samples, keeping only the second sample
	// per series.
	keepTs := payload[len(payload)-1].samples[0].ts + 1
	err = s.Truncate(keepTs)
	require.NoError(t, err)

	payload = payload.Filter(func(s sample) bool {
		return s.ts >= keepTs
	}, func(e exemplar.Exemplar) bool {
		return e.HasTs && e.Ts >= keepTs
	})
	expectedSamples, _, _ := payload.ExpectedSamples()
	expectedExemplars := payload.ExpectedExemplars()

	// Read back the WAL, collect series and samples.
	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	names := []string{}
	for _, series := range collector.series {
		names = append(names, series.Labels.Get("__name__"))
	}
	require.Equal(t, payload.SeriesNames(), names)

	actualSamples := collector.samples
	sort.Sort(byRefSample(actualSamples))
	require.Equal(t, expectedSamples, actualSamples)

	actualExemplars := collector.exemplars
	sort.Sort(byRefExemplar(actualExemplars))
	require.Equal(t, expectedExemplars, actualExemplars)
}

func TestStorage_HandlesDuplicateSeriesRefsByHash(t *testing.T) {
	// Ensure the WAL can handle duplicate SeriesRefs by hash when being loaded.
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)

	app := s.Appender(t.Context())

	var payload seriesList
	for i, metricName := range []string{"foo", "bar", "baz", "blerg"} {
		payload = append(payload, &series{
			name: metricName,
			samples: []sample{
				{int64(i), float64(i * 10.0), nil, nil, nil},
				{int64(i * 10), float64(i * 100.0), nil, nil, nil},
			},
		})
	}

	originalSeriesRefs := make([]chunks.HeadSeriesRef, 0, len(payload))
	for _, metric := range payload {
		metric.Write(t, app)
		originalSeriesRefs = append(originalSeriesRefs, chunks.HeadSeriesRef(*metric.ref))
	}
	require.NoError(t, app.Commit())

	// Forcefully create a bunch of new segments so when we truncate
	// there's enough segments to be considered for truncation.
	for i := 0; i < 3; i++ {
		_, err := s.wal.NextSegmentSync()
		require.NoError(t, err)
	}
	// Series are still active
	require.Equal(t, 4.0, testutil.ToFloat64(s.metrics.numActiveSeries))

	// Force GC of all the series, but they will stay in the checkpoint
	keepTs := payload[len(payload)-1].samples[1].ts + 1
	err = s.Truncate(keepTs)
	require.NoError(t, err)
	// No more active series because they were GC'ed with Truncate
	require.Equal(t, 0.0, testutil.ToFloat64(s.metrics.numActiveSeries))

	// Publish new samples that will create new SeriesRefs for the same labels.
	duplicateSeriesRefs := make([]chunks.HeadSeriesRef, 0, len(payload))
	for _, metric := range payload {
		metric.samples = metric.samples[1:]
		metric.samples[0].ts = metric.samples[0].ts * 10
		metric.Write(t, app)

		duplicateSeriesRefs = append(duplicateSeriesRefs, chunks.HeadSeriesRef(*metric.ref))
	}
	require.NoError(t, app.Commit())
	// We should be back to 4 active series now
	require.Equal(t, 4.0, testutil.ToFloat64(s.metrics.numActiveSeries))

	// Close the WAL before we have a chance to remove the first RefIDs
	require.NoError(t, s.Close())

	s, err = NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)

	// There should only be 4 active series after we reload the WAL
	assert.Equal(t, 4.0, testutil.ToFloat64(s.metrics.numActiveSeries))
	// The original SeriesRefs should be in series
	for _, ref := range originalSeriesRefs {
		assert.NotNil(t, s.series.GetByID(ref))
	}

	// The duplicated SeriesRefs should be considered deleted
	for _, ref := range duplicateSeriesRefs {
		assert.Contains(t, s.deleted, ref)
	}

	require.NoError(t, s.Close())
}

func TestStorage_TruncateAfterClose(t *testing.T) {
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)

	require.NoError(t, s.Close())
	require.Error(t, ErrWALClosed, s.Truncate(0))
}

func TestStorage_Corruption(t *testing.T) {
	walDir := t.TempDir()

	// Write a corrupt segment
	err := os.Mkdir(filepath.Join(walDir, "wal"), 0755)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(walDir, "wal", "00000000"), []byte("hello world"), 0644)
	require.NoError(t, err)

	// The storage should be initialized correctly anyway.
	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	require.NotNil(t, s)

	require.NoError(t, s.Close())
}

func TestGlobalReferenceID_Normal(t *testing.T) {
	walDir := t.TempDir()

	s, _ := NewStorage(logging.NewSlogNop(), nil, walDir)
	defer s.Close()
	app := s.Appender(t.Context())
	l := labels.New(labels.Label{
		Name:  "__name__",
		Value: "label1",
	})
	ref, err := app.Append(0, l, time.Now().UnixMilli(), 0.1)
	_ = app.Commit()
	require.NoError(t, err)
	require.True(t, ref == 1)
	ref2, err := app.Append(0, l, time.Now().UnixMilli(), 0.1)
	require.NoError(t, err)
	require.True(t, ref2 == 1)

	l2 := labels.New(labels.Label{
		Name:  "__name__",
		Value: "label2",
	})
	ref3, err := app.Append(0, l2, time.Now().UnixMilli(), 0.1)
	require.NoError(t, err)
	require.True(t, ref3 == 2)
}

func TestDBAllowOOOSamples(t *testing.T) {
	walDir := t.TempDir()

	s, err := NewStorage(logging.NewSlogNop(), nil, walDir)
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	app := s.Appender(t.Context())

	// Write some samples
	payload := buildSeries([]string{"foo", "bar", "baz"})
	for _, metric := range payload {
		metric.Write(t, app)
	}

	require.NoError(t, app.Commit())

	for _, metric := range payload {
		// We want to set the timestamp to before using this offset.
		// This should no longer trigger an out of order.
		metric.WriteOOO(t, app, 10_000)
	}
}

func TestStorage_DiscardOutOfOrder(t *testing.T) {
	discard := &storage.AppendOptions{DiscardOutOfOrder: true}

	tests := []struct {
		name     string
		opts     *storage.AppendOptions
		ts       int64
		rejected bool
	}{
		{name: "older sample is rejected", opts: discard, ts: 50, rejected: true},
		{name: "sample at the last timestamp is rejected", opts: discard, ts: 100, rejected: true},
		{name: "newer sample is accepted", opts: discard, ts: 150},
		{name: "older sample is accepted without the option", opts: &storage.AppendOptions{}, ts: 50},
		{name: "older sample is accepted with nil options", opts: nil, ts: 50},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, err := NewStorage(logging.NewSlogNop(), nil, t.TempDir())
			require.NoError(t, err)
			defer func() {
				require.NoError(t, s.Close())
			}()

			floatLset := labels.FromStrings("__name__", "test_total")
			histLset := labels.FromStrings("__name__", "test_hist")
			fhLset := labels.FromStrings("__name__", "test_float_hist")

			app := s.Appender(t.Context())
			floatRef, err := app.Append(0, floatLset, 100, 1)
			require.NoError(t, err)
			histRef, err := app.AppendHistogram(0, histLset, 100, tsdbutil.GenerateTestHistogram(1), nil)
			require.NoError(t, err)
			fhRef, err := app.AppendHistogram(0, fhLset, 100, nil, tsdbutil.GenerateTestFloatHistogram(1))
			require.NoError(t, err)
			require.NoError(t, app.Commit())

			// The scrape loop sets the option around staleness markers. The
			// option is deliberately left set at Commit, as the V1-to-V2 adapter
			// does, so that the reset in Commit is what clears it.
			app = s.Appender(t.Context())
			app.SetOptions(tc.opts)
			_, floatErr := app.Append(floatRef, floatLset, tc.ts, math.Float64frombits(value.StaleNaN))
			_, histErr := app.AppendHistogram(histRef, histLset, tc.ts, &histogram.Histogram{Sum: math.Float64frombits(value.StaleNaN)}, nil)
			_, fhErr := app.AppendHistogram(fhRef, fhLset, tc.ts, nil, &histogram.FloatHistogram{Sum: math.Float64frombits(value.StaleNaN)})
			require.NoError(t, app.Commit())

			if tc.rejected {
				require.ErrorIs(t, floatErr, storage.ErrOutOfOrderSample)
				require.ErrorIs(t, histErr, storage.ErrOutOfOrderSample)
				require.ErrorIs(t, fhErr, storage.ErrOutOfOrderSample)
			} else {
				require.NoError(t, floatErr)
				require.NoError(t, histErr)
				require.NoError(t, fhErr)
			}

			// The option must not carry over to the next appender from the pool.
			// sync.Pool may hand back a different appender, so check the flag on
			// the appender itself after Commit and after Rollback, and then check
			// the behaviour on whatever appender comes next.
			require.False(t, app.(*appender).discardOutOfOrder, "option still set after Commit")
			app = s.Appender(t.Context())
			app.SetOptions(&storage.AppendOptions{DiscardOutOfOrder: true})
			require.True(t, app.(*appender).discardOutOfOrder)
			require.NoError(t, app.Rollback())
			require.False(t, app.(*appender).discardOutOfOrder, "option still set after Rollback")
			app = s.Appender(t.Context())
			_, err = app.Append(floatRef, floatLset, 10, 2)
			require.NoError(t, err)
			require.NoError(t, app.Commit())

			collector := walDataCollector{}
			replayer := walReplayer{w: &collector}
			require.NoError(t, replayer.Replay(s.wal.Dir()))

			wantFloats, wantHists, wantFloatHists := 3, 2, 2
			if tc.rejected {
				wantFloats, wantHists, wantFloatHists = 2, 1, 1
			}
			require.Len(t, collector.samples, wantFloats)
			require.Len(t, collector.histograms, wantHists)
			require.Len(t, collector.floatHistograms, wantFloatHists)
		})
	}
}

func BenchmarkAppendExemplar(b *testing.B) {
	walDir := b.TempDir()

	s, _ := NewStorage(logging.NewSlogNop(), nil, walDir)
	defer s.Close()
	app := s.Appender(b.Context())
	sRef, _ := app.Append(0, labels.FromStrings("a", "1"), 0, 0)
	e := exemplar.Exemplar{Labels: labels.FromStrings("a", "1"), Value: 20, Ts: 10, HasTs: true}

	b.StartTimer()
	for i := 0; i < b.N; i++ {
		e.Ts = int64(i)
		_, _ = app.AppendExemplar(sRef, labels.EmptyLabels(), e)
	}
	b.StopTimer()

	// Actually use appended exemplars in case they get eliminated
	_ = app.Commit()
}

func BenchmarkCreateSeries(b *testing.B) {
	walDir := b.TempDir()

	s, _ := NewStorage(logging.NewSlogNop(), nil, walDir)
	defer s.Close()

	app := s.Appender(b.Context()).(*appender)
	lbls := make([]labels.Labels, b.N)

	for i, l := range labelsForTest("benchmark", b.N) {
		lbls[i] = labels.New(l...)
	}

	b.ResetTimer()

	for _, l := range lbls {
		app.getOrCreate(l)
	}
}

// Create series for tests.
func labelsForTest(lName string, seriesCount int) [][]labels.Label {
	var s [][]labels.Label

	for i := 0; i < seriesCount; i++ {
		lset := []labels.Label{
			{Name: "a", Value: lName},
			{Name: "instance", Value: "localhost" + strconv.Itoa(i)},
			{Name: "job", Value: "prometheus"},
		}
		s = append(s, lset)
	}

	return s
}

func BenchmarkStripeSeriesSize(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		newStripeSeries(stripeSeriesSize)
	}
}

// Type is float histograms if fh!=nil,
// otherwise integer histogram if h!=nil,
// otherwise float.
// TODO: Refactor this so there are different data structures for different metric types.
// Each should implement an Append function similarly to the helper structs in
// /internal/component/prometheus/remote_write/remote_write_test.go
type sample struct {
	ts   int64
	val  float64
	h    *histogram.Histogram
	fh   *histogram.FloatHistogram
	meta *metadata.Metadata
}

type series struct {
	name      string
	samples   []sample
	exemplars []exemplar.Exemplar

	ref *storage.SeriesRef
}

func (s *series) Write(t *testing.T, app storage.Appender) {
	t.Helper()

	lbls := labels.FromMap(map[string]string{"__name__": s.name})

	appendFunc := func(ref storage.SeriesRef, s sample) (storage.SeriesRef, error) {
		if s.h != nil || s.fh != nil {
			return app.AppendHistogram(ref, lbls, s.ts, s.h, s.fh)
		}
		return app.Append(ref, lbls, s.ts, s.val)
	}

	offset := 0
	if s.ref == nil {
		// Write first sample to get ref ID
		ref, err := appendFunc(0, s.samples[0])
		require.NoError(t, err)

		if s.samples[0].meta != nil {
			//TODO: Use the ref
			_, err := app.UpdateMetadata(ref, lbls, *s.samples[0].meta)
			require.NoError(t, err)
		}

		s.ref = &ref
		offset = 1
	}

	// Write other data points with AddFast
	for _, sample := range s.samples[offset:] {
		ref, err := appendFunc(*s.ref, sample)
		// The ref we had changed stop using the old value
		if *s.ref != ref {
			s.ref = &ref
		}
		require.NoError(t, err)

		if sample.meta != nil {
			//TODO: Use the ref
			_, err := app.UpdateMetadata(ref, lbls, *sample.meta)
			require.NoError(t, err)
		}
	}

	sRef := *s.ref
	for _, exemplar := range s.exemplars {
		var err error
		sRef, err = app.AppendExemplar(sRef, labels.EmptyLabels(), exemplar)
		require.NoError(t, err)
	}
}

func (s *series) WriteOOO(t *testing.T, app storage.Appender, tsOffset int64) {
	t.Helper()

	lbls := labels.FromMap(map[string]string{"__name__": s.name})

	offset := 0
	if s.ref == nil {
		// Write first sample to get ref ID
		ref, err := app.Append(0, lbls, s.samples[0].ts-tsOffset, s.samples[0].val)
		require.NoError(t, err)

		s.ref = &ref
		offset = 1
	}

	// Write other data points with AddFast
	for _, sample := range s.samples[offset:] {
		_, err := app.Append(*s.ref, lbls, sample.ts-tsOffset, sample.val)
		require.NoError(t, err)
	}
}

type seriesList []*series

// Filter creates a new seriesList with series filtered by a sample
// keep predicate function.
func (s seriesList) Filter(fn func(s sample) bool, fnExemplar func(e exemplar.Exemplar) bool) seriesList {
	var ret seriesList

	for _, entry := range s {
		var (
			samples   []sample
			exemplars []exemplar.Exemplar
		)

		for _, sample := range entry.samples {
			if fn(sample) {
				samples = append(samples, sample)
			}
		}

		for _, e := range entry.exemplars {
			if fnExemplar(e) {
				exemplars = append(exemplars, e)
			}
		}

		if len(samples) > 0 && len(exemplars) > 0 {
			ret = append(ret, &series{
				name:      entry.name,
				ref:       entry.ref,
				samples:   samples,
				exemplars: exemplars,
			})
		}
	}

	return ret
}

func (s seriesList) SeriesNames() []string {
	names := make([]string, 0, len(s))
	for _, series := range s {
		names = append(names, series.name)
	}
	return names
}

// ExpectedSamples returns the list of expected samples, sorted by ref ID and timestamp
func (s seriesList) ExpectedSamples() (expect []record.RefSample, expectHistogram []record.RefHistogramSample, expectFloatHistogram []record.RefFloatHistogramSample) {
	for _, series := range s {
		for _, sample := range series.samples {
			switch {
			case sample.fh != nil:
				expectFloatHistogram = append(expectFloatHistogram, record.RefFloatHistogramSample{
					Ref: chunks.HeadSeriesRef(*series.ref),
					T:   sample.ts,
					FH:  sample.fh,
				})
			case sample.h != nil:
				expectHistogram = append(expectHistogram, record.RefHistogramSample{
					Ref: chunks.HeadSeriesRef(*series.ref),
					T:   sample.ts,
					H:   sample.h,
				})
			default:
				expect = append(expect, record.RefSample{
					Ref: chunks.HeadSeriesRef(*series.ref),
					T:   sample.ts,
					V:   sample.val,
				})
			}
		}
	}
	sort.Sort(byRefSample(expect))
	sort.Sort(byRefHistogramSample(expectHistogram))
	sort.Sort(byRefFloatHistogramSample(expectFloatHistogram))
	return expect, expectHistogram, expectFloatHistogram
}

// ExpectedExemplars returns the list of expected exemplars, sorted by ref ID and timestamp
func (s seriesList) ExpectedExemplars() []record.RefExemplar {
	expect := []record.RefExemplar{}
	for _, series := range s {
		for _, exemplar := range series.exemplars {
			expect = append(expect, record.RefExemplar{
				Ref:    chunks.HeadSeriesRef(*series.ref),
				T:      exemplar.Ts,
				V:      exemplar.Value,
				Labels: exemplar.Labels,
			})
		}
	}
	sort.Sort(byRefExemplar(expect))
	return expect
}

func buildSeries(nameSlice []string) seriesList {
	s := make(seriesList, 0, len(nameSlice))
	for i, n := range nameSlice {
		i++
		s = append(s, &series{
			name:    n,
			samples: []sample{{int64(i), float64(i * 10.0), nil, nil, nil}, {int64(i * 10), float64(i * 100.0), nil, nil, nil}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(i * 10.0), Ts: int64(i), HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(i * 100.0), Ts: int64(i * 10), HasTs: true},
			},
		})
	}
	return s
}

func buildMixedTypeSeries(baseTs int64) seriesList {
	return seriesList{
		{
			name: "float_series",
			samples: []sample{
				{baseTs + 1, 10.0, nil, nil, &metadata.Metadata{Type: "gauge", Help: "Test metric for float_series", Unit: "bytes"}},
				{baseTs + 10, 100.0, nil, nil, &metadata.Metadata{Type: "gauge", Help: "Test metric for float_series", Unit: "bytes"}}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(10.0), Ts: baseTs + 1, HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(100.0), Ts: baseTs + 10, HasTs: true},
			},
		},
		// From now on I put -1 into the float to be different from default 0.
		// Since we should be reading back the histograms, we should never see
		// the -1.
		{
			name: "integer histogram",
			samples: []sample{
				{baseTs + 2, -1, tsdbutil.GenerateTestHistogram(1), nil, &metadata.Metadata{Type: "histogram", Help: "Test metric for integer histogram", Unit: "bytes"}},
				{baseTs + 20, -1, tsdbutil.GenerateTestHistogram(100), nil, &metadata.Metadata{Type: "histogram", Help: "Test metric for integer histogram", Unit: "bytes"}}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(10.0), Ts: baseTs + 2, HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(100.0), Ts: baseTs + 20, HasTs: true},
			},
		},
		{
			name: "float histogram",
			samples: []sample{
				{baseTs + 3, -1, nil, tsdbutil.GenerateTestFloatHistogram(1), &metadata.Metadata{Type: "histogram", Help: "Test metric for float histogram", Unit: "bytes"}},
				{baseTs + 30, -1, nil, tsdbutil.GenerateTestFloatHistogram(100), &metadata.Metadata{Type: "histogram", Help: "Test metric for float histogram", Unit: "bytes"}}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(10.0), Ts: baseTs + 3, HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(100.0), Ts: baseTs + 30, HasTs: true},
			},
		},
		{
			name: "integer NHCB",
			samples: []sample{
				{baseTs + 2, -1, tsdbutil.GenerateTestCustomBucketsHistogram(1), nil, &metadata.Metadata{Type: "histogram", Help: "Test metric for integer NHCB", Unit: "bytes"}},
				{baseTs + 20, -1, tsdbutil.GenerateTestCustomBucketsHistogram(100), nil, &metadata.Metadata{Type: "histogram", Help: "Test metric for integer NHCB", Unit: "bytes"}}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(10.0), Ts: baseTs + 2, HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(100.0), Ts: baseTs + 20, HasTs: true},
			},
		},
		{
			name: "float NHCB",
			samples: []sample{
				{baseTs + 3, -1, nil, tsdbutil.GenerateTestCustomBucketsFloatHistogram(1), &metadata.Metadata{Type: "histogram", Help: "Test metric for float NHCB", Unit: "bytes"}},
				{baseTs + 30, -1, nil, tsdbutil.GenerateTestCustomBucketsFloatHistogram(100), &metadata.Metadata{Type: "histogram", Help: "Test metric for float NHCB", Unit: "bytes"}}},
			exemplars: []exemplar.Exemplar{
				{Labels: labels.FromStrings("foobar", "barfoo"), Value: float64(10.0), Ts: baseTs + 3, HasTs: true},
				{Labels: labels.FromStrings("lorem", "ipsum"), Value: float64(100.0), Ts: baseTs + 30, HasTs: true},
			},
		},
	}
}

// buildCustomBucketsSeries returns a payload whose histograms all use custom
// buckets, so committing it encodes no plain histogram record at all.
func buildCustomBucketsSeries(baseTs int64) seriesList {
	return seriesList{
		{
			name: "custom_buckets_series",
			samples: []sample{
				{baseTs + 1, -1, tsdbutil.GenerateTestCustomBucketsHistogram(1), nil, nil},
				{baseTs + 10, -1, tsdbutil.GenerateTestCustomBucketsHistogram(100), nil, nil}},
		},
	}
}

type byRefSample []record.RefSample

func (b byRefSample) Len() int      { return len(b) }
func (b byRefSample) Swap(i, j int) { b[i], b[j] = b[j], b[i] }
func (b byRefSample) Less(i, j int) bool {
	if b[i].Ref == b[j].Ref {
		return b[i].T < b[j].T
	}
	return b[i].Ref < b[j].Ref
}

type byRefHistogramSample []record.RefHistogramSample

func (b byRefHistogramSample) Len() int      { return len(b) }
func (b byRefHistogramSample) Swap(i, j int) { b[i], b[j] = b[j], b[i] }
func (b byRefHistogramSample) Less(i, j int) bool {
	if b[i].Ref == b[j].Ref {
		return b[i].T < b[j].T
	}
	return b[i].Ref < b[j].Ref
}

type byRefFloatHistogramSample []record.RefFloatHistogramSample

func (b byRefFloatHistogramSample) Len() int      { return len(b) }
func (b byRefFloatHistogramSample) Swap(i, j int) { b[i], b[j] = b[j], b[i] }
func (b byRefFloatHistogramSample) Less(i, j int) bool {
	if b[i].Ref == b[j].Ref {
		return b[i].T < b[j].T
	}
	return b[i].Ref < b[j].Ref
}

type byRefExemplar []record.RefExemplar

func (b byRefExemplar) Len() int      { return len(b) }
func (b byRefExemplar) Swap(i, j int) { b[i], b[j] = b[j], b[i] }
func (b byRefExemplar) Less(i, j int) bool {
	if b[i].Ref == b[j].Ref {
		return b[i].T < b[j].T
	}
	return b[i].Ref < b[j].Ref
}

type fakeNotifier struct {
	NotitfyFunc func()
}

func (fn *fakeNotifier) Notify() {
	if fn.NotitfyFunc != nil {
		fn.NotitfyFunc()
	}
}

func TestStorage_AppendSTZeroSample(t *testing.T) {
	s, err := NewStorage(logging.NewSlogNop(), nil, t.TempDir())
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	lset := labels.FromStrings("__name__", "test_total")

	// Batch 1: first appearance - the zero sample at the start timestamp is emitted.
	app := s.Appender(t.Context())
	ref, err := app.AppendSTZeroSample(0, lset, 100, 50)
	require.NoError(t, err)
	_, err = app.Append(ref, lset, 100, 5)
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	// Batch 2: same start timestamp - the zero sample is out of order and skipped.
	app = s.Appender(t.Context())
	_, err = app.AppendSTZeroSample(ref, lset, 200, 50)
	require.ErrorIs(t, err, storage.ErrOutOfOrderST)
	_, err = app.Append(ref, lset, 200, 6)
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	// Batch 3: the start timestamp advances (a counter reset) - a new zero sample is emitted.
	app = s.Appender(t.Context())
	_, err = app.AppendSTZeroSample(ref, lset, 300, 250)
	require.NoError(t, err)
	_, err = app.Append(ref, lset, 300, 7)
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	// A start timestamp at or after the sample's timestamp is rejected.
	app = s.Appender(t.Context())
	_, err = app.AppendSTZeroSample(ref, lset, 400, 400)
	require.ErrorIs(t, err, storage.ErrSTNewerThanSample)
	require.NoError(t, app.Rollback())

	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	type sample struct {
		T int64
		V float64
	}
	got := make([]sample, 0, len(collector.samples))
	for _, smpl := range collector.samples {
		got = append(got, sample{smpl.T, smpl.V})
	}
	sort.Slice(got, func(i, j int) bool { return got[i].T < got[j].T })
	require.Equal(t, []sample{
		{50, 0}, // injected zero at the initial start timestamp
		{100, 5},
		{200, 6},
		{250, 0}, // injected zero at the reset start timestamp
		{300, 7},
	}, got)
}

func TestStorage_AppendHistogramSTZeroSample(t *testing.T) {
	s, err := NewStorage(logging.NewSlogNop(), nil, t.TempDir())
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	lset := labels.FromStrings("__name__", "test_histogram")

	// First appearance - the zero histogram at the start timestamp is emitted.
	app := s.Appender(t.Context())
	ref, err := app.AppendHistogramSTZeroSample(0, lset, 100, 50, tsdbutil.GenerateTestHistogram(1), nil)
	require.NoError(t, err)
	_, err = app.AppendHistogram(ref, lset, 100, tsdbutil.GenerateTestHistogram(1), nil)
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	// Same start timestamp on the next batch is out of order and skipped.
	app = s.Appender(t.Context())
	_, err = app.AppendHistogramSTZeroSample(ref, lset, 200, 50, tsdbutil.GenerateTestHistogram(2), nil)
	require.ErrorIs(t, err, storage.ErrOutOfOrderST)
	require.NoError(t, app.Commit())

	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	require.Len(t, collector.histograms, 2)
	sort.Sort(byRefHistogramSample(collector.histograms))

	// The injected histogram is an empty counter-reset marker at the start timestamp.
	zero := collector.histograms[0]
	require.Equal(t, int64(50), zero.T)
	require.Equal(t, histogram.CounterReset, zero.H.CounterResetHint)
	require.Zero(t, zero.H.Count)
	require.Equal(t, int64(100), collector.histograms[1].T)
}

// Samples older than the last committed timestamp of their series must not be
// written to the WAL, otherwise they are forwarded to the remote and rejected.
func TestStorage_OutOfOrderSamplesNotLogged(t *testing.T) {
	s, err := NewStorage(logging.NewSlogNop(), nil, t.TempDir())
	require.NoError(t, err)
	defer func() {
		require.NoError(t, s.Close())
	}()

	floatSeries := labels.FromStrings("__name__", "test_float")
	histSeries := labels.FromStrings("__name__", "test_histogram")
	floatHistSeries := labels.FromStrings("__name__", "test_float_histogram")

	app := s.Appender(t.Context())
	_, err = app.Append(0, floatSeries, 200, 1)
	require.NoError(t, err)
	_, err = app.AppendHistogram(0, histSeries, 200, tsdbutil.GenerateTestHistogram(1), nil)
	require.NoError(t, err)
	_, err = app.AppendHistogram(0, floatHistSeries, 200, nil, tsdbutil.GenerateTestFloatHistogram(1))
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	// Older than the committed timestamp: dropped. The in-order sample of the
	// same series in the same batch is kept.
	app = s.Appender(t.Context())
	_, err = app.Append(0, floatSeries, 100, 2)
	require.NoError(t, err)
	_, err = app.Append(0, floatSeries, 300, 3)
	require.NoError(t, err)
	_, err = app.Append(0, floatSeries, 250, 4) // older than 300 from this batch
	require.NoError(t, err)
	_, err = app.AppendHistogram(0, histSeries, 100, tsdbutil.GenerateTestHistogram(2), nil)
	require.NoError(t, err)
	_, err = app.AppendHistogram(0, floatHistSeries, 100, nil, tsdbutil.GenerateTestFloatHistogram(2))
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	require.Equal(t, 4.0, testutil.ToFloat64(s.metrics.totalOutOfOrderSamples))

	collector := walDataCollector{}
	replayer := walReplayer{w: &collector}
	require.NoError(t, replayer.Replay(s.wal.Dir()))

	var floatTs []int64
	for _, smpl := range collector.samples {
		floatTs = append(floatTs, smpl.T)
	}
	sort.Slice(floatTs, func(i, j int) bool { return floatTs[i] < floatTs[j] })
	require.Equal(t, []int64{200, 300}, floatTs)

	require.Len(t, collector.histograms, 1)
	require.Equal(t, int64(200), collector.histograms[0].T)
	require.Len(t, collector.floatHistograms, 1)
	require.Equal(t, int64(200), collector.floatHistograms[0].T)
}
