package scrape

import (
	"fmt"

	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"

	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

const (
	scrapeSamplesMetricName = "scrape_samples_scraped"
	scrapedByLabel          = "scraped_by"
)

// NewInterceptor creates a new Prometheus storage.Appendable interceptor proxies calls to the provided appendable publishing
// live debugging data using the provided debugDataPublisher if live debugging is active.
// When scrapedBy returns a non-empty value, it is added to scrape_samples_scraped as the scraped_by label.
func NewInterceptor(componentID livedebugging.ComponentID, debugDataPublisher livedebugging.DebugDataPublisher, appendable storage.AppendableV2, scrapedBy func() string) *prometheus.Interceptor {
	return prometheus.NewInterceptor(appendable,
		prometheus.WithAppendHook(func(globalRef storage.SeriesRef, l labels.Labels, t int64, v float64, next storage.Appender) (storage.SeriesRef, error) {
			globalRef, l = addScrapedBy(globalRef, l, scrapedBy)
			newRef, nextErr := next.Append(globalRef, l, t, v)
			if debugDataPublisher.IsActive(componentID) {
				debugDataPublisher.PublishIfActive(livedebugging.NewData(
					componentID,
					livedebugging.PrometheusMetric,
					1,
					func() string {
						return fmt.Sprintf("sample: ts=%d, labels=%s, value=%f", t, l, v)
					},
				))
			}
			return newRef, nextErr
		}),
		prometheus.WithHistogramHook(func(globalRef storage.SeriesRef, l labels.Labels, t int64, h *histogram.Histogram, fh *histogram.FloatHistogram, next storage.Appender) (storage.SeriesRef, error) {
			newRef, nextErr := next.AppendHistogram(globalRef, l, t, h, fh)
			if debugDataPublisher.IsActive(componentID) {
				debugDataPublisher.PublishIfActive(livedebugging.NewData(
					componentID,
					livedebugging.PrometheusMetric,
					1,
					func() string {
						var data string
						if h != nil {
							data = fmt.Sprintf("histogram: ts=%d, labels=%s, value=%s", t, l, h.String())
						} else if fh != nil {
							data = fmt.Sprintf("float_histogram: ts=%d, labels=%s, value=%s", t, l, fh.String())
						} else {
							data = fmt.Sprintf("histogram_with_no_value: ts=%d, labels=%s", t, l)
						}
						return data
					},
				))
			}
			return newRef, nextErr
		}),
		prometheus.WithMetadataHook(func(globalRef storage.SeriesRef, l labels.Labels, m metadata.Metadata, next storage.Appender) (storage.SeriesRef, error) {
			globalRef, l = addScrapedBy(globalRef, l, scrapedBy)
			newRef, nextErr := next.UpdateMetadata(globalRef, l, m)
			if debugDataPublisher.IsActive(componentID) {
				debugDataPublisher.PublishIfActive(livedebugging.NewData(
					componentID,
					livedebugging.PrometheusMetric,
					1,
					func() string {
						return fmt.Sprintf("metadata: labels=%s, type=%q, unit=%q, help=%q", l, m.Type, m.Unit, m.Help)
					},
				))
			}
			return newRef, nextErr
		}),
		prometheus.WithExemplarHook(func(globalRef storage.SeriesRef, l labels.Labels, e exemplar.Exemplar, next storage.Appender) (storage.SeriesRef, error) {
			newRef, nextErr := next.AppendExemplar(globalRef, l, e)
			if debugDataPublisher.IsActive(componentID) {
				debugDataPublisher.PublishIfActive(livedebugging.NewData(
					componentID,
					livedebugging.PrometheusMetric,
					1,
					func() string {
						return fmt.Sprintf("exemplar: ts=%d, labels=%s, exemplar_labels=%s, value=%f", e.Ts, l, e.Labels, e.Value)
					},
				))
			}
			return newRef, nextErr
		}),
	)
}

func addScrapedBy(ref storage.SeriesRef, l labels.Labels, scrapedBy func() string) (storage.SeriesRef, labels.Labels) {
	owner := scrapedBy()
	if owner == "" || l.Get(model.MetricNameLabel) != scrapeSamplesMetricName {
		return ref, l
	}
	b := labels.NewBuilder(l)
	b.Set(scrapedByLabel, owner)
	// The scrape loop caches ref against the unlabeled series, so drop it and let downstream resolve the labeled one.
	return 0, b.Labels()
}
