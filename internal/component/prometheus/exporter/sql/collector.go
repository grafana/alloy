package sql

import (
	"context"
	"log/slog"

	"github.com/burningalchemist/sql_exporter"
	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
)

// targetCollectorAdapter adapts sql_exporter.Target to prometheus.Collector.
//
// The upstream sql_exporter.Target implements a Collect method that is compatible
// with the prometheus.Collector interface, except that it emits sql_exporter.Metric
// values instead of prometheus.Metric values.
type targetCollectorAdapter struct {
	target sql_exporter.Target
	logger *slog.Logger
}

// newTargetCollectorAdapter creates a new targetCollectorAdapter.
func newTargetCollectorAdapter(t sql_exporter.Target, l *slog.Logger) targetCollectorAdapter {
	return targetCollectorAdapter{
		target: t,
		logger: l,
	}
}

// Collect calls the collect function of the underlying sql_exporter.Target, converting each
// returned sql_exporter.Metric to a prometheus.Metric.
func (t targetCollectorAdapter) Collect(m chan<- prometheus.Metric) {
	sqlMetrics := make(chan sql_exporter.Metric)

	go func() {
		t.target.Collect(context.Background(), sqlMetrics)
		close(sqlMetrics)
	}()

	for metric := range sqlMetrics {
		m <- sqlPrometheusMetricAdapter{
			Metric: metric,
			logger: t.logger,
		}
	}
}

// Describe is an empty method, which marks the prometheus.Collector as "unchecked".
func (t targetCollectorAdapter) Describe(chan<- *prometheus.Desc) {}

// sqlPrometheusMetricAdapter adapts sql_exporter.Metric to prometheus.Metric.
type sqlPrometheusMetricAdapter struct {
	sql_exporter.Metric
	logger *slog.Logger
}

// Write writes the sql_exporter.Metric to the prometheus metric pb.
func (s sqlPrometheusMetricAdapter) Write(m *dto.Metric) error {
	return s.Metric.Write(m)
}

// Desc converts the underlying sql_exporter.Metric description to
// a prometheus.Desc.
func (s sqlPrometheusMetricAdapter) Desc() *prometheus.Desc {
	sqlDesc := s.Metric.Desc()

	if sqlDesc == nil {
		// nil desc indicates that this metric has an invalid descriptor.
		// we can get the error using the Write function.
		err := s.Metric.Write(nil)
		s.logger.Error("Invalid metric description.", "err", err)
		return prometheus.NewInvalidDesc(err)
	}

	constLabelsDtos := sqlDesc.ConstLabels()
	constLabels := make(map[string]string, len(constLabelsDtos))

	for _, l := range constLabelsDtos {
		constLabels[l.GetName()] = l.GetValue()
	}

	return prometheus.NewDesc(
		sqlDesc.Name(),
		sqlDesc.Help(),
		sqlDesc.Labels(),
		constLabels,
	)
}
