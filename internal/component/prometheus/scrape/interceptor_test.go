package scrape

import (
	"testing"

	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders"
	"github.com/grafana/alloy/internal/component/prometheus/livedebuggingtest"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/util/testappender"
)

func TestInterceptorDebuggingRespectsActivity(t *testing.T) {
	const componentID = "prometheus.scrape.test"
	livedebuggingtest.RunInterceptorTests(t, componentID, func(publisher livedebugging.DebugDataPublisher) *prometheus.Interceptor {
		return NewInterceptor(componentID, publisher, appenders.Noop{}, func() string { return "" })
	})
}

func TestInterceptorScrapedBy(t *testing.T) {
	tests := []struct {
		name      string
		scrapedBy string
		in        labels.Labels
		want      labels.Labels
		wantRef   storage.SeriesRef
	}{
		{
			name:      "adds label to scrape_samples_scraped",
			scrapedBy: "alloy-0",
			in:        labels.FromStrings("__name__", "scrape_samples_scraped", "job", "a"),
			want:      labels.FromStrings("__name__", "scrape_samples_scraped", "job", "a", "scraped_by", "alloy-0"),
			wantRef:   0,
		},
		{
			name:      "leaves other series alone",
			scrapedBy: "alloy-0",
			in:        labels.FromStrings("__name__", "up", "job", "a"),
			want:      labels.FromStrings("__name__", "up", "job", "a"),
			wantRef:   42,
		},
		{
			name:      "does nothing when off",
			scrapedBy: "",
			in:        labels.FromStrings("__name__", "scrape_samples_scraped", "job", "a"),
			want:      labels.FromStrings("__name__", "scrape_samples_scraped", "job", "a"),
			wantRef:   42,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			collector := testappender.NewCollectingAppender()
			publisher := livedebugging.NewLiveDebugging()
			i := NewInterceptor("prometheus.scrape.test", publisher, testappender.ConstantAppendable{Inner: collector}, func() string { return tt.scrapedBy })

			ref, err := i.Appender(t.Context()).Append(42, tt.in, 1, 1)
			require.NoError(t, err)
			require.Equal(t, tt.wantRef, ref)
			require.NotNil(t, collector.LatestSampleFor(tt.want.String()))
		})
	}
}
