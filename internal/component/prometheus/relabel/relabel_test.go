package relabel

import (
	"fmt"
	"math"
	"testing"
	"time"

	prom "github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/testappender"
	"github.com/grafana/alloy/syntax"
)

func TestUpdateReset(t *testing.T) {
	relabeller := generateRelabel(t)
	lbls := labels.FromStrings("__address__", "localhost")
	relabeller.relabel(0, lbls)
	require.True(t, relabeller.cache.len() == 1)
	require.NoError(t, relabeller.Update(Arguments{
		CacheSize:            100000,
		MetricRelabelConfigs: []*alloy_relabel.Config{},
	}))
	require.True(t, relabeller.cache.len() == 0)
}

func TestValidator(t *testing.T) {
	cases := []struct {
		name    string
		args    Arguments
		wantErr string
	}{
		{name: "default LRU", args: Arguments{CacheSize: 1}},
		{name: "TTL only", args: Arguments{CacheSize: 0, CacheTTL: 5 * time.Minute}},
		{name: "negative size", args: Arguments{CacheSize: -1}, wantErr: "max_cache_size must be >= 0"},
		{name: "negative ttl", args: Arguments{CacheSize: 1, CacheTTL: -time.Second}, wantErr: "cache_ttl must be >= 0"},
		{name: "both set", args: Arguments{CacheSize: 100, CacheTTL: time.Minute}, wantErr: "mutually exclusive"},
		{name: "neither set", args: Arguments{}, wantErr: "one of max_cache_size or cache_ttl must be set"},
		{name: "ttl too short", args: Arguments{CacheSize: 0, CacheTTL: 30 * time.Second}, wantErr: "at least"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.args.Validate()
			if tc.wantErr == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestNil(t *testing.T) {
	fanout := prometheus.NewInterceptor(nil,
		prometheus.WithAppendHook(func(ref storage.SeriesRef, _ labels.Labels, _ int64, _ float64, _ storage.Appender) (storage.SeriesRef, error) {
			require.True(t, false)
			return ref, nil
		}),
		prometheus.WithHistogramHook(func(ref storage.SeriesRef, _ labels.Labels, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram, _ storage.Appender) (storage.SeriesRef, error) {
			require.True(t, false)
			return ref, nil
		}),
		prometheus.WithSTZeroSampleHook(func(ref storage.SeriesRef, _ labels.Labels, _, _ int64, _ storage.Appender) (storage.SeriesRef, error) {
			require.True(t, false)
			return ref, nil
		}),
		prometheus.WithHistogramSTZeroSampleHook(func(ref storage.SeriesRef, _ labels.Labels, _, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram, _ storage.Appender) (storage.SeriesRef, error) {
			require.True(t, false)
			return ref, nil
		}),
	)
	relabeller, err := New(component.Options{
		ID:             "1",
		Logger:         util.TestAlloyLogger(t).Slog(),
		OnStateChange:  func(e component.Exports) {},
		Registerer:     prom.NewRegistry(),
		GetServiceData: getServiceData,
	}, Arguments{
		ForwardTo: []storage.AppendableV2{fanout},
		MetricRelabelConfigs: []*alloy_relabel.Config{
			{
				SourceLabels: []string{"__address__"},
				Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
				Action:       "drop",
			},
		},
		CacheSize: 100000,
	})
	require.NotNil(t, relabeller)
	require.NoError(t, err)

	lbls := labels.FromStrings("__address__", "localhost")
	relabeller.relabel(0, lbls)

	// Dropped series forward nothing, ST zero samples included.
	app := relabeller.receiver.AppenderV2(t.Context())
	_, err = app.Append(0, lbls, 10, 20, 1, nil, nil, storage.AppendV2Options{})
	require.NoError(t, err)
	_, err = app.Append(0, lbls, 10, 20, 0, &histogram.Histogram{Count: 1, Sum: 1}, nil, storage.AppendV2Options{})
	require.NoError(t, err)
	require.NoError(t, app.Commit())
}

// TestUpdateSwitchesCacheMode confirms that toggling cache_ttl on or
// off via Update() swaps the cache implementation.
func TestUpdateSwitchesCacheMode(t *testing.T) {
	relabeller := generateRelabelWithArgs(t, Arguments{CacheSize: 1_000})
	require.IsType(t, &lruRelabelCache{}, relabeller.cache)

	require.NoError(t, relabeller.Update(Arguments{CacheSize: 0, CacheTTL: time.Minute}))
	require.IsType(t, &ttlRelabelCache{}, relabeller.cache)

	require.NoError(t, relabeller.Update(Arguments{CacheSize: 1_000}))
	require.IsType(t, &lruRelabelCache{}, relabeller.cache)
}

// TestStaleNaNRemovesFromCache asserts that the relabel hook drops a
// cached entry when it sees a stale-NaN sample, regardless of cache
// mode (the cache itself is exercised via the component's interface).
func TestStaleNaNRemovesFromCache(t *testing.T) {
	lbls := labels.FromStrings("__address__", "localhost")
	// appendValue appends a sample with value v at ts.
	appendValue := func(ts int64, v float64) testappender.Appends {
		return testappender.Appends{
			V1: func(app storage.Appender) error {
				_, err := app.Append(0, lbls, ts, v)
				return err
			},
			V2: func(app storage.AppenderV2) error {
				_, err := app.Append(0, lbls, 0, ts, v, nil, nil, storage.AppendV2Options{})
				return err
			},
		}
	}

	for _, version := range testappender.Versions {
		t.Run(version, func(t *testing.T) {
			relabeller := generateRelabel(t)

			require.NoError(t, appendValue(10, 1).AppendAndCommit(t.Context(), version, relabeller.receiver))
			_, found := relabeller.getFromCache(lbls)
			require.True(t, found)

			require.NoError(t, appendValue(11, math.Float64frombits(value.StaleNaN)).AppendAndCommit(t.Context(), version, relabeller.receiver))
			_, found = relabeller.getFromCache(lbls)
			require.False(t, found)
		})
	}
}

// TestCacheSizeMetric verifies the cache_size gauge reports the live
// cache length when scraped, in each mode.
func TestCacheSizeMetric(t *testing.T) {
	cases := []struct {
		name string
		args Arguments
		want float64
	}{
		{name: "lru", args: Arguments{CacheSize: 100}, want: 1},
		{name: "ttl", args: Arguments{CacheSize: 0, CacheTTL: time.Hour}, want: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reg := prom.NewRegistry()
			fanout := prometheus.NewInterceptor(nil)
			args := tc.args
			args.ForwardTo = []storage.AppendableV2{fanout}
			args.MetricRelabelConfigs = []*alloy_relabel.Config{
				{
					SourceLabels: []string{"__address__"},
					Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
					TargetLabel:  "new_label",
					Replacement:  "new_value",
					Action:       "replace",
				},
			}
			relabeller, err := New(component.Options{
				ID:             "1",
				Logger:         util.TestAlloyLogger(t).Slog(),
				OnStateChange:  func(e component.Exports) {},
				Registerer:     reg,
				GetServiceData: getServiceData,
			}, args)
			require.NoError(t, err)
			t.Cleanup(func() {
				relabeller.mut.RLock()
				relabeller.cache.close()
				relabeller.mut.RUnlock()
			})

			relabeller.relabel(0, labels.FromStrings("__address__", "localhost"))

			mfs, err := reg.Gather()
			require.NoError(t, err)
			var got float64
			for _, mf := range mfs {
				if mf.GetName() == "alloy_prometheus_relabel_cache_size" {
					got = mf.Metric[0].Gauge.GetValue()
					break
				}
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// TestMetrics checks the processing and cache counters for a sample with
// exemplars and metadata. The V1 appender relabels the sample, each exemplar,
// the metadata and the ST zero sample in separate calls, so the V2 appender,
// which gets them together, must count them the same way.
func TestMetrics(t *testing.T) {
	lbls := labels.FromStrings("__address__", "localhost")
	meta := metadata.Metadata{Type: "gauge", Help: "help"}
	exemplars := []exemplar.Exemplar{
		{Labels: labels.FromStrings("trace_id", "a"), Value: 1, Ts: 10},
		{Labels: labels.FromStrings("trace_id", "b"), Value: 2, Ts: 11},
	}
	// appendSample appends a sample with the exemplars, the metadata and, if
	// it isn't 0, the start timestamp st.
	appendSample := func(st int64) testappender.Appends {
		return testappender.Appends{
			V1: func(app storage.Appender) error {
				// Like the scrape loop, pass the ref returned by each call to the next.
				var (
					ref storage.SeriesRef
					err error
				)
				if st != 0 {
					if ref, err = app.AppendSTZeroSample(ref, lbls, 10, st); err != nil {
						return err
					}
				}
				if ref, err = app.Append(ref, lbls, 10, 1); err != nil {
					return err
				}
				for _, e := range exemplars {
					if _, err = app.AppendExemplar(ref, lbls, e); err != nil {
						return err
					}
				}
				_, err = app.UpdateMetadata(ref, lbls, meta)
				return err
			},
			V2: func(app storage.AppenderV2) error {
				_, err := app.Append(0, lbls, st, 10, 1, nil, nil, storage.AppendV2Options{Metadata: meta, Exemplars: exemplars})
				return err
			},
		}
	}

	// exemplarsOnly appends the exemplars without a sample, in one call for V2.
	exemplarsOnly := testappender.Appends{
		V1: func(app storage.Appender) error {
			for _, e := range exemplars {
				if _, err := app.AppendExemplar(0, lbls, e); err != nil {
					return err
				}
			}
			return nil
		},
		V2: func(app storage.AppenderV2) error {
			_, err := app.(storage.ExemplarAppenderV2).AppendExemplars(0, lbls, exemplars)
			return err
		},
	}

	// noExemplars appends an empty batch of exemplars, which relabels nothing.
	noExemplars := testappender.Appends{
		V1: func(storage.Appender) error { return nil },
		V2: func(app storage.AppenderV2) error {
			_, err := app.(storage.ExemplarAppenderV2).AppendExemplars(0, lbls, nil)
			return err
		},
	}

	// debugCount is the sum of the counts of the live debugging data, which
	// is the number of metrics the graph shows for the component.
	type counters struct {
		processed, outgoing, cacheHits, cacheMisses float64
		debugCount                                  uint64
	}
	for _, tc := range []struct {
		name    string
		action  string
		appends testappender.Appends
		// want is for V1. V2 relabels once per append, so its metrics count less work.
		want, wantV2 counters
	}{
		{name: "kept", action: "replace", appends: appendSample(0), want: counters{processed: 4, outgoing: 1, cacheHits: 3, cacheMisses: 1, debugCount: 4}, wantV2: counters{processed: 1, outgoing: 1, cacheMisses: 1, debugCount: 1}},
		{name: "dropped", action: "drop", appends: appendSample(0), want: counters{processed: 4, cacheHits: 3, cacheMisses: 1}, wantV2: counters{processed: 1, cacheMisses: 1}},
		{name: "kept with ST", action: "replace", appends: appendSample(5), want: counters{processed: 5, outgoing: 1, cacheHits: 4, cacheMisses: 1, debugCount: 5}, wantV2: counters{processed: 1, outgoing: 1, cacheMisses: 1, debugCount: 1}},
		{name: "dropped with ST", action: "drop", appends: appendSample(5), want: counters{processed: 5, cacheHits: 4, cacheMisses: 1}, wantV2: counters{processed: 1, cacheMisses: 1}},
		// Exemplars don't count as written.
		{name: "kept exemplars without a sample", action: "replace", appends: exemplarsOnly, want: counters{processed: 2, cacheHits: 1, cacheMisses: 1, debugCount: 2}, wantV2: counters{processed: 1, cacheMisses: 1, debugCount: 1}},
		{name: "dropped exemplars without a sample", action: "drop", appends: exemplarsOnly, want: counters{processed: 2, cacheHits: 1, cacheMisses: 1}, wantV2: counters{processed: 1, cacheMisses: 1}},
		{name: "no exemplars", action: "replace", appends: noExemplars, want: counters{}, wantV2: counters{}},
		// TODO: The V1 histogram hook doesn't count histograms as written, so kept histograms look dropped.
		{name: "kept histogram", action: "replace", appends: appendHistogram(lbls, &histogram.Histogram{}, nil), want: counters{processed: 1, cacheMisses: 1, debugCount: 1}, wantV2: counters{processed: 1, outgoing: 1, cacheMisses: 1, debugCount: 1}},
		{name: "kept float histogram", action: "replace", appends: appendHistogram(lbls, nil, &histogram.FloatHistogram{}), want: counters{processed: 1, cacheMisses: 1, debugCount: 1}, wantV2: counters{processed: 1, outgoing: 1, cacheMisses: 1, debugCount: 1}},
	} {
		for _, version := range testappender.Versions {
			t.Run(tc.name+"/"+version, func(t *testing.T) {
				c := newRelabelWithAction(t, tc.action)
				publisher := &debugDataPublisherSpy{active: true}
				c.debugDataPublisher = publisher
				require.NoError(t, tc.appends.AppendAndCommit(t.Context(), version, c.receiver))

				want := tc.want
				if version == "V2" {
					want = tc.wantV2
				}
				require.Equal(t, want, counters{
					processed:   testutilCounter(t, c.metricsProcessed),
					outgoing:    testutilCounter(t, c.metricsOutgoing),
					cacheHits:   testutilCounter(t, c.cacheHits),
					cacheMisses: testutilCounter(t, c.cacheMisses),
					debugCount:  publisher.totalCount,
				})
			})
		}
	}
}

func TestRelabelDebuggingRespectsActivity(t *testing.T) {
	for _, tc := range []struct {
		name             string
		active           bool
		wantPublishCalls int
	}{
		{name: "inactive", active: false, wantPublishCalls: 0},
		{name: "active", active: true, wantPublishCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			relabeller := generateRelabel(t)
			componentID := livedebugging.ComponentID(relabeller.opts.ID)
			publisher := &debugDataPublisherSpy{active: tc.active}
			relabeller.debugDataPublisher = publisher

			relabeller.relabel(1, labels.FromStrings("__name__", "test_metric"))
			require.Equal(t, 1, publisher.isActiveCalls)
			require.Equal(t, componentID, publisher.isActiveComponentID)
			require.Equal(t, tc.wantPublishCalls, publisher.publishCalls)

			if tc.active {
				require.Equal(t, componentID, publisher.publishedData.ComponentID)
				require.Equal(t, livedebugging.PrometheusMetric, publisher.publishedData.Type)
				require.Equal(t, uint64(1), publisher.publishedData.Count)
				wantData := `{__name__="test_metric"} => {__name__="test_metric"}`
				require.Equal(t, wantData, publisher.publishedData.DataFunc())
			}
		})
	}
}

// TestAppend checks what reaches the next component for each kind of sample.
func TestAppend(t *testing.T) {
	lbls := labels.FromStrings("__address__", "localhost")
	relabeled := labels.FromStrings("__address__", "localhost", "new_label", "new_value")
	h := &histogram.Histogram{Schema: 1}
	fh := &histogram.FloatHistogram{Schema: 1}

	sample := testappender.Appends{
		V1: func(app storage.Appender) error {
			_, err := app.Append(0, lbls, 10, 1.5)
			return err
		},
		V2: func(app storage.AppenderV2) error {
			_, err := app.Append(0, lbls, 0, 10, 1.5, nil, nil, storage.AppendV2Options{})
			return err
		},
	}
	for _, tc := range []struct {
		name    string
		action  string
		exited  bool
		appends testappender.Appends
		want    []appended
		wantErr string
	}{
		{name: "sample", action: "replace", appends: sample, want: []appended{{l: relabeled, t: 10, v: 1.5}}},
		{name: "histogram", action: "replace", appends: appendHistogram(lbls, h, nil), want: []appended{{l: relabeled, t: 10, h: h}}},
		{name: "float histogram", action: "replace", appends: appendHistogram(lbls, nil, fh), want: []appended{{l: relabeled, t: 10, fh: fh}}},
		{name: "dropped sample", action: "drop", appends: sample},
		{name: "after exit", action: "replace", exited: true, appends: sample, wantErr: "has exited"},
	} {
		for _, version := range testappender.Versions {
			t.Run(tc.name+"/"+version, func(t *testing.T) {
				var got []appended
				c := newRelabelWithAction(t, tc.action, recordingInterceptor(&got))
				c.exited.Store(tc.exited)

				err := tc.appends.AppendAndCommit(t.Context(), version, c.receiver)
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
				} else {
					require.NoError(t, err)
				}
				require.Equal(t, tc.want, got)
			})
		}
	}
}

// appended is a sample that reached a recordingInterceptor.
type appended struct {
	l  labels.Labels
	t  int64
	v  float64
	h  *histogram.Histogram
	fh *histogram.FloatHistogram
}

// recordingInterceptor ends the pipeline, and records every sample and
// histogram it gets through either appender version in got.
//
// TODO: Remove the V1 hooks when the V1 appenders are removed.
func recordingInterceptor(got *[]appended) *prometheus.Interceptor {
	return prometheus.NewInterceptor(nil,
		prometheus.WithAppendV2Hook(func(_ storage.SeriesRef, l labels.Labels, _, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, _ storage.AppendV2Options, _ storage.AppenderV2) (storage.SeriesRef, error) {
			*got = append(*got, appended{l: l, t: t, v: v, h: h, fh: fh})
			return 1, nil
		}),
		prometheus.WithAppendHook(func(_ storage.SeriesRef, l labels.Labels, t int64, v float64, _ storage.Appender) (storage.SeriesRef, error) {
			*got = append(*got, appended{l: l, t: t, v: v})
			return 1, nil
		}),
		prometheus.WithHistogramHook(func(_ storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram, _ storage.Appender) (storage.SeriesRef, error) {
			*got = append(*got, appended{l: l, t: t, h: h, fh: fh})
			return 1, nil
		}),
	)
}

// newRelabelWithAction returns a component with a single rule, which applies
// action to every series with an __address__ label: "replace" adds
// new_label="new_value", and "drop" drops the series.
func newRelabelWithAction(t *testing.T, action string, forwardTo ...storage.AppendableV2) *Component {
	c := generateRelabel(t)
	require.NoError(t, c.Update(Arguments{
		ForwardTo: forwardTo,
		CacheSize: 100_000,
		MetricRelabelConfigs: []*alloy_relabel.Config{{
			SourceLabels: []string{"__address__"},
			Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
			TargetLabel:  "new_label",
			Replacement:  "new_value",
			Action:       alloy_relabel.Action(action),
		}},
	}))
	return c
}

// appendHistogram appends h or fh with the labels lbls.
func appendHistogram(lbls labels.Labels, h *histogram.Histogram, fh *histogram.FloatHistogram) testappender.Appends {
	return testappender.Appends{
		V1: func(app storage.Appender) error {
			_, err := app.AppendHistogram(0, lbls, 10, h, fh)
			return err
		},
		V2: func(app storage.AppenderV2) error {
			_, err := app.Append(0, lbls, 0, 10, 0, h, fh, storage.AppendV2Options{})
			return err
		},
	}
}

func testutilCounter(t *testing.T, c prom.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return m.GetCounter().GetValue()
}

type debugDataPublisherSpy struct {
	active        bool
	isActiveCalls int
	publishCalls  int
	totalCount    uint64

	isActiveComponentID livedebugging.ComponentID
	publishedData       livedebugging.Data
}

func (p *debugDataPublisherSpy) IsActive(componentID livedebugging.ComponentID) bool {
	p.isActiveCalls++
	p.isActiveComponentID = componentID
	return p.active
}

func (p *debugDataPublisherSpy) PublishIfActive(data livedebugging.Data) {
	p.publishCalls++
	p.totalCount += data.Count
	p.publishedData = data
}

func BenchmarkCacheParallel(b *testing.B) {
	fanout := prometheus.NewInterceptor(nil, prometheus.WithAppendHook(func(ref storage.SeriesRef, l labels.Labels, _ int64, _ float64, _ storage.Appender) (storage.SeriesRef, error) {
		return ref, nil
	}))
	var entry storage.AppendableV2
	_, err := New(component.Options{
		ID:     "1",
		Logger: util.TestAlloyLogger(b).Slog(),
		OnStateChange: func(e component.Exports) {
			newE := e.(Exports)
			entry = newE.Receiver
		},
		Registerer:     prom.NewRegistry(),
		GetServiceData: getServiceData,
	}, Arguments{
		ForwardTo: []storage.AppendableV2{fanout},
		MetricRelabelConfigs: []*alloy_relabel.Config{
			{
				SourceLabels: []string{"__address__"},
				Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
				TargetLabel:  "new_label",
				Replacement:  "new_value",
				Action:       "replace",
			},
		},
		CacheSize: 100_000,
	})
	require.NoError(b, err)

	lbls := labels.FromStrings("__address__", "localhost")
	b.RunParallel(func(pb *testing.PB) {
		app := entry.(storage.Appendable).Appender(b.Context())
		for pb.Next() {
			app.Append(0, lbls, time.Now().UnixMilli(), 0)
		}
		app.Commit()
	})
}

func BenchmarkCache(b *testing.B) {
	fanout := prometheus.NewInterceptor(nil, prometheus.WithAppendHook(func(ref storage.SeriesRef, l labels.Labels, _ int64, _ float64, _ storage.Appender) (storage.SeriesRef, error) {
		require.True(b, l.Has("new_label"))
		return ref, nil
	}))
	var entry storage.AppendableV2
	_, err := New(component.Options{
		ID:     "1",
		Logger: util.TestAlloyLogger(b).Slog(),
		OnStateChange: func(e component.Exports) {
			newE := e.(Exports)
			entry = newE.Receiver
		},
		Registerer:     prom.NewRegistry(),
		GetServiceData: getServiceData,
	}, Arguments{
		ForwardTo: []storage.AppendableV2{fanout},
		MetricRelabelConfigs: []*alloy_relabel.Config{
			{
				SourceLabels: []string{"__address__"},
				Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
				TargetLabel:  "new_label",
				Replacement:  "new_value",
				Action:       "replace",
			},
		},
		CacheSize: 100_000,
	})
	require.NoError(b, err)

	lbls := labels.FromStrings("__address__", "localhost")
	app := entry.(storage.Appendable).Appender(b.Context())
	for i := 0; i < b.N; i++ {
		app.Append(0, lbls, time.Now().UnixMilli(), 0)
	}
	app.Commit()
}

// BenchmarkCacheModes exercises the relabel hot path under each cache
// mode at steady state (single label set; every call hits the cache
// after the first). Use to compare per-call overhead between modes.
func BenchmarkCacheModes(b *testing.B) {
	cases := []struct {
		name string
		args Arguments
	}{
		{name: "lru", args: Arguments{CacheSize: 100_000}},
		{name: "ttl", args: Arguments{CacheSize: 0, CacheTTL: 10 * time.Minute}},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			fanout := prometheus.NewInterceptor(nil, prometheus.WithAppendHook(func(ref storage.SeriesRef, _ labels.Labels, _ int64, _ float64, _ storage.Appender) (storage.SeriesRef, error) {
				return ref, nil
			}))
			args := tc.args
			args.ForwardTo = []storage.AppendableV2{fanout}
			args.MetricRelabelConfigs = []*alloy_relabel.Config{
				{
					SourceLabels: []string{"__address__"},
					Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
					TargetLabel:  "new_label",
					Replacement:  "new_value",
					Action:       "replace",
				},
			}
			var entry storage.AppendableV2
			_, err := New(component.Options{
				ID:     "1",
				Logger: util.TestAlloyLogger(b).Slog(),
				OnStateChange: func(e component.Exports) {
					entry = e.(Exports).Receiver
				},
				Registerer:     prom.NewRegistry(),
				GetServiceData: getServiceData,
			}, args)
			require.NoError(b, err)

			lbls := labels.FromStrings("__address__", "localhost")
			b.ResetTimer()
			b.RunParallel(func(pb *testing.PB) {
				app := entry.(storage.Appendable).Appender(b.Context())
				for pb.Next() {
					app.Append(0, lbls, time.Now().UnixMilli(), 0)
				}
				app.Commit()
			})
		})
	}
}

func generateRelabel(t *testing.T) *Component {
	return generateRelabelWithArgs(t, Arguments{CacheSize: 100_000})
}

func generateRelabelWithArgs(t *testing.T, args Arguments) *Component {
	fanout := prometheus.NewInterceptor(nil)
	args.ForwardTo = []storage.AppendableV2{fanout}
	args.MetricRelabelConfigs = []*alloy_relabel.Config{
		{
			SourceLabels: []string{"__address__"},
			Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),
			TargetLabel:  "new_label",
			Replacement:  "new_value",
			Action:       "replace",
		},
	}
	relabeller, err := New(component.Options{
		ID:             "1",
		Logger:         util.TestAlloyLogger(t).Slog(),
		OnStateChange:  func(e component.Exports) {},
		Registerer:     prom.NewRegistry(),
		GetServiceData: getServiceData,
	}, args)
	require.NotNil(t, relabeller)
	require.NoError(t, err)
	t.Cleanup(func() {
		relabeller.mut.RLock()
		relabeller.cache.close()
		relabeller.mut.RUnlock()
	})
	return relabeller
}

func TestRuleGetter(t *testing.T) {
	// Set up the component Arguments.
	originalCfg := `rule {
         action       = "keep"
		 source_labels = ["__name__"]
         regex        = "up"
       }
		forward_to = []`
	var args Arguments
	require.NoError(t, syntax.Unmarshal([]byte(originalCfg), &args))

	// Set up and start the component.
	tc, err := componenttest.NewControllerFromID(nil, "prometheus.relabel")
	require.NoError(t, err)
	go func() {
		err = tc.Run(componenttest.TestContext(t), args)
		require.NoError(t, err)
	}()
	require.NoError(t, tc.WaitExports(time.Second))

	// Use the getter to retrieve the original relabeling rules.
	exports := tc.Exports().(Exports)
	gotOriginal := exports.Rules

	// Update the component with new relabeling rules and retrieve them.
	updatedCfg := `rule {
         action       = "drop"
		 source_labels = ["__name__"]
         regex        = "up"
       }
		forward_to = []`
	require.NoError(t, syntax.Unmarshal([]byte(updatedCfg), &args))

	require.NoError(t, tc.Update(args))
	exports = tc.Exports().(Exports)
	gotUpdated := exports.Rules

	require.NotEqual(t, gotOriginal, gotUpdated)
	require.Len(t, gotOriginal, 1)
	require.Len(t, gotUpdated, 1)

	require.Equal(t, gotOriginal[0].Action, alloy_relabel.Keep)
	require.Equal(t, gotUpdated[0].Action, alloy_relabel.Drop)
	require.Equal(t, gotUpdated[0].SourceLabels, gotOriginal[0].SourceLabels)
	require.Equal(t, gotUpdated[0].Regex, gotOriginal[0].Regex)
}

func getServiceData(name string) (any, error) {
	switch name {
	case labelstore.ServiceName:
		return labelstore.New(nil, prom.DefaultRegisterer), nil
	case livedebugging.ServiceName:
		return livedebugging.NewLiveDebugging(), nil
	default:
		return nil, fmt.Errorf("service not found %s", name)
	}
}

// TestHashCollision demonstrates that the cache can return incorrect results when
// two different labelsets have the same hash. This is a known limitation of using
// hash as the cache key without collision detection.
func TestHashCollision(t *testing.T) {
	relabeller := generateRelabel(t)

	// These two series have the same XXHash; thanks to https://github.com/pstibrany/labels_hash_collisions
	ls1 := labels.FromStrings("__name__", "metric", "lbl", "HFnEaGl")
	ls2 := labels.FromStrings("__name__", "metric", "lbl", "RqcXatm")

	if ls1.Hash() != ls2.Hash() {
		// These ones are the same when using -tags slicelabels
		ls1 = labels.FromStrings("__name__", "metric", "lbl1", "value", "lbl2", "l6CQ5y")
		ls2 = labels.FromStrings("__name__", "metric", "lbl1", "value", "lbl2", "v7uDlF")
	}

	if ls1.Hash() != ls2.Hash() {
		t.Skip("Unable to find colliding label hashes for this labels implementation")
	}

	// Relabel the first labelset - this will cache the result
	relabeled1 := relabeller.relabel(0, ls1)
	require.NotEmpty(t, relabeled1)

	// Relabel the second labelset - due to hash collision, this will return
	// the cached result from ls1 instead of relabeling ls2
	relabeled2 := relabeller.relabel(0, ls2)
	require.NotEmpty(t, relabeled2)

	// This documents an inherited deficiency
	t.Log("Expected failure: hash collision causes cache to return wrong labels")
	require.True(t, labels.Equal(relabeled1, relabeled2),
		"Hash collision: different input labels produced same cached output. "+
			"ls1=%s, ls2=%s, relabeled1=%s, relabeled2=%s",
		ls1.String(), ls2.String(), relabeled1.String(), relabeled2.String())
}
