package remotewrite

import (
	"context"
	"math"
	"testing"

	promclient "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/prometheus/appenders"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/static/metrics/wal"
)

func TestInterceptorDataHooksDebuggingRespectsActivity(t *testing.T) {
	componentID := livedebugging.ComponentID("prometheus.remote_write.test")
	metricLabels := labels.FromStrings("__name__", "test_metric")
	metricExemplar := exemplar.Exemplar{
		Labels: labels.FromStrings("trace_id", "abc"),
		Value:  12.5,
		Ts:     123,
	}

	for _, hook := range []struct {
		name     string
		append   func(storage.Appender) (storage.SeriesRef, error)
		wantData string
	}{
		{
			name: "append",
			append: func(appender storage.Appender) (storage.SeriesRef, error) {
				return appender.Append(0, metricLabels, 123, 12.5)
			},
			wantData: `sample: ts=123, labels={__name__="test_metric"}, value=12.500000`,
		},
		{
			name: "histogram",
			append: func(appender storage.Appender) (storage.SeriesRef, error) {
				return appender.AppendHistogram(0, metricLabels, 123, nil, nil)
			},
			wantData: `histogram_with_no_value: ts=123, labels={__name__="test_metric"}`,
		},
		{
			name: "exemplar",
			append: func(appender storage.Appender) (storage.SeriesRef, error) {
				return appender.AppendExemplar(0, metricLabels, metricExemplar)
			},
			wantData: `exemplar: ts=123, labels={__name__="test_metric"}, exemplar_labels={trace_id="abc"}, value=12.500000`,
		},
	} {
		t.Run(hook.name, func(t *testing.T) {
			for _, active := range []bool{false, true} {
				t.Run(map[bool]string{false: "inactive", true: "active"}[active], func(t *testing.T) {
					publisher := &debugDataPublisherSpy{active: active}
					interceptor := NewInterceptor(
						string(componentID),
						&atomic.Bool{},
						publisher,
						labelstore.New(nil, promclient.NewRegistry()),
						interceptorTestStorage{appender: appenders.Noop{}},
					)
					appender := interceptor.Appender(t.Context())

					_, err := hook.append(appender)
					require.NoError(t, err)
					require.Equal(t, 1, publisher.isActiveCalls)
					require.Equal(t, componentID, publisher.isActiveComponentID)

					if active {
						require.Equal(t, 1, publisher.publishCalls)
						require.Equal(t, componentID, publisher.publishedData.ComponentID)
						require.Equal(t, livedebugging.PrometheusMetric, publisher.publishedData.Type)
						require.Equal(t, uint64(1), publisher.publishedData.Count)
						require.Equal(t, hook.wantData, publisher.publishedData.DataFunc())
						return
					}

					require.Zero(t, publisher.publishCalls)
					var allocErr error
					allocs := testing.AllocsPerRun(100, func() {
						_, allocErr = hook.append(appender)
					})
					require.NoError(t, allocErr)
					require.Zero(t, allocs)
				})
			}
		})
	}
}

func TestInterceptorMetadataDebuggingRespectsActivity(t *testing.T) {
	for _, tc := range []struct {
		name             string
		active           bool
		wantPublishCalls int
	}{
		{name: "inactive", active: false, wantPublishCalls: 0},
		{name: "active", active: true, wantPublishCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			componentID := livedebugging.ComponentID("prometheus.remote_write.test")
			publisher := &debugDataPublisherSpy{active: tc.active}
			interceptor := NewInterceptor(
				string(componentID),
				&atomic.Bool{},
				publisher,
				labelstore.New(nil, promclient.NewRegistry()),
				interceptorTestStorage{appender: appenders.Noop{}},
			)
			appender := interceptor.Appender(t.Context())
			metricLabels := labels.FromStrings("__name__", "test_metric")
			metricMetadata := metadata.Metadata{Type: "gauge", Unit: "items", Help: "test metric"}

			_, err := appender.UpdateMetadata(0, metricLabels, metricMetadata)
			require.NoError(t, err)
			require.Equal(t, 1, publisher.isActiveCalls)
			require.Equal(t, componentID, publisher.isActiveComponentID)
			require.Equal(t, tc.wantPublishCalls, publisher.publishCalls)

			if tc.active {
				require.Equal(t, componentID, publisher.publishedData.ComponentID)
				require.Equal(t, livedebugging.PrometheusMetric, publisher.publishedData.Type)
				require.Equal(t, uint64(1), publisher.publishedData.Count)
				wantData := `metadata: labels={__name__="test_metric"}, type="gauge", unit="items", help="test metric"`
				require.Equal(t, wantData, publisher.publishedData.DataFunc())
				return
			}

			var allocErr error
			allocs := testing.AllocsPerRun(100, func() {
				_, allocErr = appender.UpdateMetadata(0, metricLabels, metricMetadata)
			})
			require.NoError(t, allocErr)
			require.Zero(t, allocs)
		})
	}
}

func TestInterceptorSTZeroSampleHooksUseLocalRef(t *testing.T) {
	const componentID = "prometheus.remote_write.test"
	metricLabels := labels.FromStrings("__name__", "test_metric")

	for _, hook := range []struct {
		name   string
		append func(storage.Appender, storage.SeriesRef) (storage.SeriesRef, error)
	}{
		{
			name: "st_zero_sample",
			append: func(appender storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return appender.AppendSTZeroSample(ref, metricLabels, 123, 100)
			},
		},
		{
			name: "histogram_st_zero_sample",
			append: func(appender storage.Appender, ref storage.SeriesRef) (storage.SeriesRef, error) {
				return appender.AppendHistogramSTZeroSample(ref, metricLabels, 123, 100, &histogram.Histogram{}, nil)
			},
		},
	} {
		t.Run(hook.name, func(t *testing.T) {
			// Global and local refs are counted separately, so passing the
			// global ref through would make the next appender resolve it to
			// a different series.
			t.Run("linked series", func(t *testing.T) {
				ls := labelstore.New(nil, promclient.NewRegistry())
				globalRef := ls.GetOrAddGlobalRefID(metricLabels)
				ls.AddLocalLink(componentID, globalRef, 42)
				child := &refRecordingAppender{returnRef: 42}
				interceptor := NewInterceptor(componentID, &atomic.Bool{}, &debugDataPublisherSpy{}, ls, interceptorTestStorage{appender: child})

				ref, err := hook.append(interceptor.Appender(t.Context()), storage.SeriesRef(globalRef))
				require.NoError(t, err)
				require.Equal(t, storage.SeriesRef(42), child.gotRef)
				require.Equal(t, storage.SeriesRef(globalRef), ref)
			})

			// A series with no local link is passed on with ref 0, so the
			// next appender looks it up by labels, and the ref it returns is
			// linked.
			t.Run("unlinked series", func(t *testing.T) {
				ls := labelstore.New(nil, promclient.NewRegistry())
				globalRef := ls.GetOrAddGlobalRefID(metricLabels)
				child := &refRecordingAppender{returnRef: 7}
				interceptor := NewInterceptor(componentID, &atomic.Bool{}, &debugDataPublisherSpy{}, ls, interceptorTestStorage{appender: child})

				ref, err := hook.append(interceptor.Appender(t.Context()), storage.SeriesRef(globalRef))
				require.NoError(t, err)
				require.Zero(t, child.gotRef)
				require.Equal(t, storage.SeriesRef(globalRef), ref)
				require.Equal(t, uint64(7), ls.GetLocalRefID(componentID, globalRef))
			})
		})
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
		&debugDataPublisherSpy{},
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

type debugDataPublisherSpy struct {
	active        bool
	isActiveCalls int
	publishCalls  int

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
	p.publishedData = data
}

// refRecordingAppender records the ref passed to the ST zero sample methods
// and returns returnRef from them.
type refRecordingAppender struct {
	appenders.Noop

	returnRef storage.SeriesRef
	gotRef    storage.SeriesRef
}

func (a *refRecordingAppender) AppendSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64) (storage.SeriesRef, error) {
	a.gotRef = ref
	return a.returnRef, nil
}

func (a *refRecordingAppender) AppendHistogramSTZeroSample(ref storage.SeriesRef, _ labels.Labels, _, _ int64, _ *histogram.Histogram, _ *histogram.FloatHistogram) (storage.SeriesRef, error) {
	a.gotRef = ref
	return a.returnRef, nil
}

type interceptorTestStorage struct {
	storage.Queryable
	storage.ChunkQueryable

	appender storage.Appender
}

func (s interceptorTestStorage) Appender(context.Context) storage.Appender {
	return s.appender
}

func (interceptorTestStorage) AppenderV2(_ context.Context) storage.AppenderV2 {
	panic("AppenderV2 not implemented")
}

func (interceptorTestStorage) StartTime() (int64, error) {
	return 0, nil
}

func (interceptorTestStorage) Close() error {
	return nil
}
