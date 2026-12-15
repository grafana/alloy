package stages

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"math"
	"reflect"
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"

	"github.com/grafana/alloy/internal/component/loki/process/metric"
	"github.com/grafana/alloy/syntax"
)

// Metric types.
const (
	defaultMetricsPrefix = "loki_process_custom_"
)

// MetricConfig is a single metrics configuration.
type MetricConfig struct {
	Counter   *metric.CounterConfig   `alloy:"counter,block,optional"`
	Gauge     *metric.GaugeConfig     `alloy:"gauge,block,optional"`
	Histogram *metric.HistogramConfig `alloy:"histogram,block,optional"`
}

func (m MetricConfig) common() metric.CommonConfig {
	switch {
	case m.Counter != nil:
		return m.Counter.Common
	case m.Gauge != nil:
		return m.Gauge.Common
	default:
		return m.Histogram.Common
	}
}

// MetricsConfig is a set of configured metrics.
type MetricsConfig struct {
	Metrics []MetricConfig `alloy:"metric,enum,optional"`
}

var _ syntax.Validator = (*MetricsConfig)(nil)

// Validate implements syntax.Validator.
func (c *MetricsConfig) Validate() error {
	names := make(map[string]struct{}, len(c.Metrics))
	for _, m := range c.Metrics {
		name := metricName(m.common())
		if _, ok := names[name]; ok {
			return fmt.Errorf("duplicate metric %q", name)
		}
		names[name] = struct{}{}
	}
	return nil
}

type cfgCollector struct {
	source    string
	cfg       MetricConfig
	collector prometheus.Collector
}

var (
	_ entryProcessor = (*metricStage)(nil)
	_ stopper        = (*metricStage)(nil)
)

// newMetricStage creates a new set of metrics to process for each log entry
func newMetricStage(config MetricsConfig, opts stageOpts) *metricStage {
	registry := opts.registerer
	metrics := make(map[string]cfgCollector, len(config.Metrics))
	for _, cfg := range config.Metrics {
		var (
			common    = cfg.common()
			collector prometheus.Collector
		)

		switch {
		case cfg.Counter != nil:
			collector = metric.NewCounters(
				metricName(common),
				cfg.Counter,
			)
		case cfg.Gauge != nil:
			collector = metric.NewGauges(
				metricName(common),
				cfg.Gauge,
			)
		case cfg.Histogram != nil:
			collector = metric.NewHistograms(
				metricName(common),
				cfg.Histogram,
			)
		}

		// It is safe to .MustRegister here because the metric created above is unchecked.
		registry.MustRegister(collector)
		metrics[metricName(common)] = cfgCollector{source: cmp.Or(common.Source, common.Name), cfg: cfg, collector: collector}
	}

	return &metricStage{
		next:    opts.next,
		logger:  opts.slogger.With("stage", "metrics"),
		metrics: metrics,
	}
}

// metricStage creates and updates prometheus metrics based on extracted pipeline data
type metricStage struct {
	next    nextFn
	logger  *slog.Logger
	metrics map[string]cfgCollector
}

func (m *metricStage) process(ctx context.Context, entries []Entry) error {
	for _, e := range entries {
		m.processEntry(e)
	}
	return m.next(ctx, entries)
}

func (m *metricStage) processEntry(e Entry) {
	for name, cc := range m.metrics {
		// There is a special case for counters where we count even if there is no match in the extracted map.
		if c, ok := cc.collector.(*metric.Counters); ok {
			if c != nil && c.Cfg.MatchAll {
				if c.Cfg.CountEntryBytes {
					m.recordCounter(name, c, e.Labels, len(e.Line))
				} else {
					m.recordCounter(name, c, e.Labels, nil)
				}
				continue
			}
		}
		v, ok := e.Extracted[cc.source]
		if !ok {
			m.logger.Debug("source does not exist", "source", cc.source)
			continue
		}

		switch {
		case cc.cfg.Counter != nil:
			m.recordCounter(name, cc.collector.(*metric.Counters), e.Labels, v)
		case cc.cfg.Gauge != nil:
			m.recordGauge(name, cc.collector.(*metric.Gauges), e.Labels, v)
		case cc.cfg.Histogram != nil:
			m.recordHistogram(name, cc.collector.(*metric.Histograms), e.Labels, v)
		}
	}
}

// stop implements stopper.
func (m *metricStage) stop(_ context.Context) {
	for _, cfgCollector := range m.metrics {
		switch vec := cfgCollector.collector.(type) {
		case *metric.Counters:
			vec.DeleteAll()
		case *metric.Gauges:
			vec.DeleteAll()
		case *metric.Histograms:
			vec.DeleteAll()
		}
	}
}

// recordCounter will update a counter metric
func (m *metricStage) recordCounter(name string, counter *metric.Counters, labels model.LabelSet, v any) {
	// If value matching is defined, make sure value matches.
	if counter.Cfg.Common.Value != "" {
		stringVal, err := getString(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to string, can't perform value comparison", "metric", name, "err", err, "type", reflect.TypeOf(v))
			}
			return
		}
		if counter.Cfg.Common.Value != stringVal {
			return
		}
	}

	switch counter.Cfg.Action {
	case metric.CounterInc:
		counter.With(labels).Inc()
	case metric.CounterAdd:
		f, err := getFloat(v)
		if err != nil {
			m.logger.Debug("failed to convert extracted value to positive float", "metric", name, "err", err)
			return
		}

		// add panics on negative values.
		if f < 0 {
			m.logger.Debug("extracted value is negative, counters can only increase", "metric", name, "value", f)
			return
		}
		counter.With(labels).Add(f)
	}
}

// recordGauge will update a gauge metric
func (m *metricStage) recordGauge(name string, gauge *metric.Gauges, labels model.LabelSet, v any) {
	// If value matching is defined, make sure value matches.
	if gauge.Cfg.Common.Value != "" {
		stringVal, err := getString(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to string, can't perform value comparison", "metric", name, "err", err, "type", reflect.TypeOf(v))
			}
			return
		}
		if gauge.Cfg.Common.Value != stringVal {
			return
		}
	}

	switch gauge.Cfg.Action {
	case metric.GaugeSet:
		f, err := getFloat(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to positive float", "metric", name, "err", err)
			}
			return
		}
		gauge.With(labels).Set(f)
	case metric.GaugeInc:
		gauge.With(labels).Inc()
	case metric.GaugeDec:
		gauge.With(labels).Dec()
	case metric.GaugeAdd:
		f, err := getFloat(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to positive float", "metric", name, "err", err)
			}
			return
		}
		gauge.With(labels).Add(f)
	case metric.GaugeSub:
		f, err := getFloat(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to positive float", "metric", name, "err", err)
			}
			return
		}
		gauge.With(labels).Sub(f)
	}
}

// recordHistogram will update a Histogram metric
func (m *metricStage) recordHistogram(name string, histogram *metric.Histograms, labels model.LabelSet, v any) {
	// If value matching is defined, make sure value matches.
	if histogram.Cfg.Common.Value != "" {
		stringVal, err := getString(v)
		if err != nil {
			if debugEnabled(m.logger) {
				m.logger.Debug("failed to convert extracted value to string, can't perform value comparison", "metric", name, "err", err, "type", reflect.TypeOf(v))
			}
			return
		}
		if histogram.Cfg.Common.Value != stringVal {
			return
		}
	}
	f, err := getFloat(v)
	if err != nil {
		if debugEnabled(m.logger) {
			m.logger.Debug("failed to convert extracted value to float", "metric", name, "err", err)
		}
		return
	}
	histogram.With(labels).Observe(f)
}

// getFloat will take the provided value and return a float64 if possible
func getFloat(unk any) (float64, error) {
	switch i := unk.(type) {
	case float64:
		return i, nil
	case float32:
		return float64(i), nil
	case int64:
		return float64(i), nil
	case int32:
		return float64(i), nil
	case int:
		return float64(i), nil
	case uint64:
		return float64(i), nil
	case uint32:
		return float64(i), nil
	case uint:
		return float64(i), nil
	case string:
		return getFloatFromString(i)
	case bool:
		if i {
			return float64(1), nil
		}
		return float64(0), nil
	default:
		return math.NaN(), fmt.Errorf("can't convert %v to float64", unk)
	}
}

// getFloatFromString converts string into float64
// Two types of string formats are supported:
//   - strings that represent floating point numbers, e.g., "0.804"
//   - duration format strings, e.g., "0.5ms", "10h".
//     Valid time units are "ns", "us", "ms", "s", "m", "h".
//     Values in this format are converted as a floating point number of seconds.
//     E.g., "0.5ms" is converted to 0.0005
func getFloatFromString(str string) (float64, error) {
	dur, err := strconv.ParseFloat(str, 64)
	if err != nil {
		dur, err := time.ParseDuration(str)
		if err != nil {
			return 0, err
		}
		return dur.Seconds(), nil
	}
	return dur, nil
}

// metricName returns the full Prometheus name of a metric.
func metricName(c metric.CommonConfig) string {
	return cmp.Or(c.Prefix, defaultMetricsPrefix) + c.Name
}
