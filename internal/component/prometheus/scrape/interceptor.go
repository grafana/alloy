package scrape

import (
	"fmt"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/histogram"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/metadata"
	"github.com/prometheus/prometheus/storage"

	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders/adapter"
	"github.com/grafana/alloy/internal/service/livedebugging"
)

// NewInterceptor creates a new Prometheus storage.Appendable interceptor proxies calls to the provided appendable publishing
// live debugging data using the provided debugDataPublisher if live debugging is active.
//
// If honorMetadata is false, the interceptor drops the metadata of every V2 append. The V2 scrape loop attaches
// metadata to its report samples, such as `up`, even when honor_metadata is disabled, while the V1 scrape loop
// didn't append any metadata when it was disabled.
func NewInterceptor(componentID livedebugging.ComponentID, debugDataPublisher livedebugging.DebugDataPublisher, honorMetadata bool, appendable storage.AppendableV2) *prometheus.Interceptor {
	return prometheus.NewInterceptor(appendable,
		prometheus.WithAppendV2Hook(func(globalRef storage.SeriesRef, l labels.Labels, st, t int64, v float64, h *histogram.Histogram, fh *histogram.FloatHistogram, opts storage.AppendV2Options, next storage.AppenderV2) (storage.SeriesRef, error) {
			if !honorMetadata {
				opts.Metadata = metadata.Metadata{}
			}
			newRef, nextErr := next.Append(globalRef, l, st, t, v, h, fh, opts)
			prometheus.PublishAppendV2LiveDebugging(debugDataPublisher, componentID, l, t, v, h, fh, opts)
			return newRef, nextErr
		}),
		prometheus.WithAppendExemplarsV2Hook(func(globalRef storage.SeriesRef, l labels.Labels, exemplars []exemplar.Exemplar, next storage.AppenderV2) (storage.SeriesRef, error) {
			newRef, nextErr := adapter.AppendExemplars(next, globalRef, l, exemplars)
			prometheus.PublishAppendExemplarsLiveDebugging(debugDataPublisher, componentID, l, exemplars)
			return newRef, nextErr
		}),
		prometheus.WithAppendHook(func(globalRef storage.SeriesRef, l labels.Labels, t int64, v float64, next storage.Appender) (storage.SeriesRef, error) {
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
