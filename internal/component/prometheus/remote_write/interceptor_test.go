package remote_write

import (
	"context"
	"errors"
	"math"
	"testing"

	promclient "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders"
	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
	"github.com/grafana/alloy/internal/component/prometheus/livedebuggingtest"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/static/metrics/wal"
)

func TestInterceptorDebuggingRespectsActivity(t *testing.T) {
	const componentID = "prometheus.remote_write.test"
	livedebuggingtest.RunInterceptorTests(t, componentID, func(publisher livedebugging.DebugDataPublisher) *prometheus.Interceptor {
		store := interceptorTestStorage{appender: appenders.Noop{}, appenderV2: appenders.NoopV2{}}
		return NewInterceptor(componentID, &atomic.Bool{}, publisher, labelstore.New(nil, promclient.NewRegistry()), store)
	})
}

// TestInterceptorAppendHooks checks that each kind of sample append translates
// the global series ref to the local ref of the store.
func TestInterceptorAppendHooks(t *testing.T) {
	const componentID = "prometheus.remote_write.test"
	metricLabels := labels.FromStrings("__name__", "test_metric")
	h := &histogram.Histogram{}
	ex := exemplar.Exemplar{Labels: labels.FromStrings("trace_id", "abc"), Value: 1, Ts: 123}

	// Each case appends the same data through the V1 appender and through the
	// V2 appender.
	for _, tc := range []struct {
		name    string
		v1      func(storage.Appender, storage.SeriesRef) (storage.SeriesRef, error)
		v2      func(storage.AppenderV2, storage.SeriesRef) (storage.SeriesRef, error)
		wantErr string
		// rejectExemplars makes the next appender reject every exemplar.
		rejectExemplars bool
	}{
		{
			name: "sample",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 123, 1)
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 0, 123, 1, nil, nil, storage.AppendV2Options{})
			},
		},
		{
			name: "histogram",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.AppendHistogram(ref, metricLabels, 123, h, nil)
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 0, 123, 0, h, nil, storage.AppendV2Options{})
			},
		},
		{
			name: "start timestamp zero sample",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.AppendSTZeroSample(ref, metricLabels, 123, 100)
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 100, 123, 1, nil, nil, storage.AppendV2Options{})
			},
		},
		{
			name: "histogram start timestamp zero sample",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.AppendHistogramSTZeroSample(ref, metricLabels, 123, 100, h, nil)
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 100, 123, 0, h, nil, storage.AppendV2Options{})
			},
		},
		// The next appender rejects every exemplar, but the sample is still
		// appended, so the series is linked like for any other sample.
		{
			name: "sample with a rejected exemplar",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				sampleRef, err := app.Append(ref, metricLabels, 123, 1)
				if err != nil {
					return sampleRef, err
				}
				_, err = app.AppendExemplar(sampleRef, metricLabels, ex)
				return sampleRef, err
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.Append(ref, metricLabels, 0, 123, 1, nil, nil, storage.AppendV2Options{Exemplars: []exemplar.Exemplar{ex}})
			},
			wantErr:         errRejectedExemplar.Error(),
			rejectExemplars: true,
		},
		// Exemplars appended without a sample. The next appender has to know
		// the series already, so it is only linked if it does.
		{
			name: "exemplars without a sample",
			v1: func(app storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.AppendExemplar(ref, metricLabels, ex)
			},
			v2: func(app storage.AppenderV2, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return app.(storage.ExemplarAppenderV2).AppendExemplars(ref, metricLabels, []exemplar.Exemplar{ex})
			},
		},
	} {
		// TODO: Remove V1 when the V1 appenders are removed.
		for _, version := range []string{"V1", "V2"} {
			// appendTo appends the data of the case through the interceptor,
			// using the appender of the current version.
			appendTo := func(i *prometheus.Interceptor, ref storage.SeriesRef) (storage.SeriesRef, error) {
				if version == "V1" {
					return tc.v1(i.Appender(t.Context()), ref)
				}
				return tc.v2(i.AppenderV2(t.Context()), ref)
			}

			t.Run(tc.name+"/"+version, func(t *testing.T) {
				requireAppendErr := func(t *testing.T, err error) {
					if tc.wantErr == "" {
						require.NoError(t, err)
					} else {
						require.ErrorContains(t, err, tc.wantErr)
					}
				}

				// newInterceptor returns an interceptor whose next appender
				// records the refs it gets, and returns localRef.
				newInterceptor := func(ls labelstore.LabelStore, localRef storage.SeriesRef) (*prometheus.Interceptor, *refRecordingAppender) {
					rec := &refRecordingAppender{returnRef: localRef, rejectExemplars: tc.rejectExemplars}
					store := interceptorTestStorage{appender: rec, appenderV2: exemplarRefAppenderV2{AppenderV2: adapter.AppenderV1AsV2(rec), rec: rec}}
					return NewInterceptor(componentID, &atomic.Bool{}, livedebugging.NewLiveDebugging(), ls, store), rec
				}

				// Global and local refs are counted separately, so passing the
				// global ref through would make the next appender resolve it
				// to a different series.
				t.Run("linked series", func(t *testing.T) {
					ls := labelstore.New(nil, promclient.NewRegistry())
					globalRef := ls.GetOrAddGlobalRefID(metricLabels)
					ls.AddLocalLink(componentID, globalRef, 42)
					interceptor, child := newInterceptor(ls, 42)

					ref, err := appendTo(interceptor, storage.SeriesRef(globalRef))
					requireAppendErr(t, err)
					require.Equal(t, storage.SeriesRef(42), child.gotRef)
					require.Equal(t, storage.SeriesRef(globalRef), ref)
				})

				// A series with no local link is passed on with ref 0, so the
				// next appender looks it up by labels, and the ref it returns
				// is linked.
				t.Run("unlinked series", func(t *testing.T) {
					ls := labelstore.New(nil, promclient.NewRegistry())
					globalRef := ls.GetOrAddGlobalRefID(metricLabels)
					interceptor, child := newInterceptor(ls, 7)

					ref, err := appendTo(interceptor, storage.SeriesRef(globalRef))
					requireAppendErr(t, err)
					require.Zero(t, child.gotRef)
					require.Equal(t, storage.SeriesRef(globalRef), ref)
					require.Equal(t, uint64(7), ls.GetLocalRefID(componentID, globalRef))
				})

				t.Run("errors once exited", func(t *testing.T) {
					store := interceptorTestStorage{appender: appenders.Noop{}, appenderV2: appenders.NoopV2{}}
					interceptor := NewInterceptor(componentID, atomic.NewBool(true), livedebugging.NewLiveDebugging(), labelstore.New(nil, promclient.NewRegistry()), store)

					_, err := appendTo(interceptor, 0)
					require.ErrorContains(t, err, "has exited")
				})
			})
		}
	}
}

// The scrape loop asks for a staleness marker to be dropped if the series
// already has a newer sample. Check that the request gets through the
// receiver's V2 appender to the WAL.
func TestInterceptorV2RejectOutOfOrderReachesWAL(t *testing.T) {
	walStorage, err := wal.NewStorage(logging.NewSlogNop(), nil, t.TempDir())
	require.NoError(t, err)
	defer func() {
		require.NoError(t, walStorage.Close())
	}()

	interceptor := NewInterceptor(
		"prometheus.remote_write.test",
		&atomic.Bool{},
		livedebugging.NewLiveDebugging(),
		labelstore.New(nil, promclient.NewRegistry()),
		storage.NewFanout(logging.NewSlogNop(), walStorage),
	)
	metricLabels := labels.FromStrings("__name__", "test_metric")

	app := interceptor.AppenderV2(t.Context())
	_, err = app.Append(0, metricLabels, 0, 200, 1, nil, nil, storage.AOptions{})
	require.NoError(t, err)
	require.NoError(t, app.Commit())

	app = interceptor.AppenderV2(t.Context())
	_, err = app.Append(0, metricLabels, 0, 100, math.Float64frombits(value.StaleNaN), nil, nil, storage.AOptions{RejectOutOfOrder: true})
	require.ErrorIs(t, err, storage.ErrOutOfOrderSample)

	// Without the option, out-of-order samples are still accepted.
	_, err = app.Append(0, metricLabels, 0, 100, 2, nil, nil, storage.AOptions{})
	require.NoError(t, err)
	require.NoError(t, app.Commit())
}

// errRejectedExemplar is returned by refRecordingAppender for every exemplar,
// when it rejects them.
var errRejectedExemplar = errors.New("rejected exemplar")

// refRecordingAppender records the ref of the first append it gets, and returns
// returnRef from every append. It rejects every exemplar if rejectExemplars is
// set. The V2 tests wrap it with the V1 adapter, so that both versions share
// this one fake.
//
// Only the first ref is recorded, because the adapter splits an append with a
// start timestamp into two V1 calls. The first call creates the link, so the
// interceptor passes the local ref in the second call, and recording that one
// would hide whether the first call was translated.
type refRecordingAppender struct {
	appenders.Noop
	returnRef       storage.SeriesRef
	gotRef          storage.SeriesRef
	recorded        bool
	rejectExemplars bool
}

func (a *refRecordingAppender) record(ref storage.SeriesRef) (storage.SeriesRef, error) {
	if !a.recorded {
		a.gotRef, a.recorded = ref, true
	}
	return a.returnRef, nil
}

func (a *refRecordingAppender) Append(ref storage.SeriesRef, _ labels.Labels, _ int64, _ float64) (storage.SeriesRef, error) {
	return a.record(ref)
}

func (a *refRecordingAppender) AppendHistogram(ref storage.SeriesRef, _ labels.Labels, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	return a.record(ref)
}

func (a *refRecordingAppender) AppendExemplar(ref storage.SeriesRef, _ labels.Labels, _ exemplar.Exemplar) (storage.SeriesRef, error) {
	if a.rejectExemplars {
		return 0, errRejectedExemplar
	}
	return a.record(ref)
}

func (a *refRecordingAppender) AppendSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64) (storage.SeriesRef, error) {
	return a.record(ref)
}

func (a *refRecordingAppender) AppendHistogramSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	return a.record(ref)
}

// exemplarRefAppenderV2 is the adapted refRecordingAppender, except that
// AppendExemplars records the ref and returns the ref of the series, like the
// WAL does. The adapter returns the ref it got instead.
type exemplarRefAppenderV2 struct {
	storage.AppenderV2
	rec *refRecordingAppender
}

func (a exemplarRefAppenderV2) AppendExemplars(ref storage.SeriesRef, _ labels.Labels, _ []exemplar.Exemplar) (storage.SeriesRef, error) {
	return a.rec.record(ref)
}

type interceptorTestStorage struct {
	storage.Queryable
	storage.ChunkQueryable

	appender   storage.Appender
	appenderV2 storage.AppenderV2
}

func (s interceptorTestStorage) Appender(context.Context) storage.Appender {
	return s.appender
}

func (s interceptorTestStorage) AppenderV2(context.Context) storage.AppenderV2 {
	return s.appenderV2
}

func (interceptorTestStorage) StartTime() (int64, error) {
	return 0, nil
}

func (interceptorTestStorage) Close() error {
	return nil
}
