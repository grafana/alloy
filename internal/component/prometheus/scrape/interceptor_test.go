package scrape

import (
	"context"
	"fmt"
	"testing"

	client "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	promscrape "github.com/prometheus/prometheus/scrape"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders"
	"github.com/grafana/alloy/internal/component/prometheus/livedebuggingtest"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

func TestInterceptorDebuggingRespectsActivity(t *testing.T) {
	const componentID = "prometheus.scrape.test"
	livedebuggingtest.RunInterceptorTests(t, componentID, func(publisher livedebugging.DebugDataPublisher) *prometheus.Interceptor {
		return NewInterceptor(componentID, publisher, true, appenders.Noop{})
	})
}

// TestInterceptorHonorMetadata checks that the interceptor only forwards the
// metadata of a V2 append if honor_metadata is enabled. The V2 scrape loop
// attaches metadata to its report samples, such as `up`, even when it is
// disabled. There is no V1 case: the V1 scrape loop only appended metadata
// when honor_metadata was enabled, so the V1 hooks have nothing to drop.
func TestInterceptorHonorMetadata(t *testing.T) {
	meta := metadata.Metadata{Type: model.MetricTypeGauge, Help: "help"}
	for _, honorMetadata := range []bool{false, true} {
		t.Run(fmt.Sprintf("honor_metadata=%t", honorMetadata), func(t *testing.T) {
			next := &metadataRecorder{}
			interceptor := NewInterceptor("prometheus.scrape.test", livedebugging.NewLiveDebugging(), honorMetadata, metadataAppendable{next})

			_, err := interceptor.AppenderV2(t.Context()).Append(0, labels.FromStrings("__name__", "up"), 0, 10, 1, nil, nil, storage.AppendV2Options{Metadata: meta})
			require.NoError(t, err)

			if honorMetadata {
				require.Equal(t, meta, next.got)
			} else {
				require.True(t, next.got.IsEmpty(), "the metadata was forwarded")
			}
		})
	}
}

// metadataRecorder records the metadata of the last append it gets.
type metadataRecorder struct {
	appenders.NoopV2
	got metadata.Metadata
}

func (r *metadataRecorder) Append(_ storage.SeriesRef, _ labels.Labels, _, _ int64, _ float64, _ *histogram.Histogram, _ *histogram.FloatHistogram, opts storage.AppendV2Options) (storage.SeriesRef, error) {
	r.got = opts.Metadata
	return 0, nil
}

type metadataAppendable struct{ app storage.AppenderV2 }

func (a metadataAppendable) AppenderV2(context.Context) storage.AppenderV2 { return a.app }

type contextRecorder struct{ ctx context.Context }

func (r *contextRecorder) AppenderV2(ctx context.Context) storage.AppenderV2 {
	r.ctx = ctx
	return appenders.NoopV2{}
}

func TestClusteredScrapeContext(t *testing.T) {
	for _, honor := range []bool{true, false} {
		t.Run(fmt.Sprintf("honor_metadata=%t", honor), func(t *testing.T) {
			reg := client.NewRegistry()
			next := new(contextRecorder)
			store := labelstore.New(nil, reg)
			f := prometheus.NewFanout([]storage.AppendableV2{next}, "test", reg, store)
			f.TrackScrapeTargets(honor)
			target := new(promscrape.Target)
			md := &prometheus.NoopMetadataStore{}
			ctx := promscrape.ContextWithTarget(t.Context(), target)
			app := f.AppenderV2(promscrape.ContextWithMetricMetadataStore(ctx, md))
			l := labels.FromStrings("__name__", "up")
			ref, err := app.Append(0, l, 0, 10, 1, nil, nil, storage.AppendV2Options{})
			require.NoError(t, err)
			require.NoError(t, app.Commit())
			require.NotZero(t, ref)
			require.Equal(t, uint64(ref), store.GetGlobalRefID(l))
			got, ok := promscrape.TargetFromContext(next.ctx)
			require.True(t, ok)
			require.NotNil(t, got)
			require.Equal(t, honor, got == target)
			metadataStore, ok := promscrape.MetricMetadataStoreFromContext(next.ctx)
			require.True(t, ok)
			require.Equal(t, honor, metadataStore == md)
		})
	}
}
