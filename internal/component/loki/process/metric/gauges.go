package metric

import (
	"encoding"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"go.uber.org/atomic"
)

// GaugeAction is the operation a gauge applies for each matching entry.
type GaugeAction string

const (
	GaugeSet GaugeAction = "set"
	GaugeInc GaugeAction = "inc"
	GaugeDec GaugeAction = "dec"
	GaugeAdd GaugeAction = "add"
	GaugeSub GaugeAction = "sub"
)

var (
	_ encoding.TextMarshaler   = GaugeAction("")
	_ encoding.TextUnmarshaler = (*GaugeAction)(nil)
)

// UnmarshalText implements encoding.TextUnmarshaler.
func (a *GaugeAction) UnmarshalText(text []byte) error {
	switch action := GaugeAction(text); action {
	case GaugeSet, GaugeInc, GaugeDec, GaugeAdd, GaugeSub:
		*a = action
		return nil
	default:
		return fmt.Errorf("the 'action' gauge field must be one of the following values: [set, inc, dec, add, sub], got %q", text)
	}
}

// MarshalText implements encoding.TextMarshaler.
func (a GaugeAction) MarshalText() ([]byte, error) {
	return []byte(a), nil
}

// GaugeConfig defines a gauge metric whose value can go up or down.
type GaugeConfig struct {
	Common CommonConfig `alloy:",squash"`

	// Gauge-specific fields
	Action GaugeAction `alloy:"action,attr"`
}

// SetToDefault implements syntax.Defaulter.
func (g *GaugeConfig) SetToDefault() {
	*g = GaugeConfig{}
	g.Common.SetToDefault()
}

// Validate implements syntax.Validator.
func (g *GaugeConfig) Validate() error {
	if err := g.Common.Validate(); err != nil {
		return err
	}
	return nil
}

// Gauges is a vector of gauges for a log stream.
type Gauges struct {
	*metricVec
	Cfg *GaugeConfig
}

// NewGauges creates a new gauge vec.
func NewGauges(name string, config *GaugeConfig) *Gauges {
	return &Gauges{
		metricVec: newMetricVec(func(labels map[string]string) prometheus.Metric {
			return &expiringGauge{
				Gauge: prometheus.NewGauge(prometheus.GaugeOpts{
					Help:        config.Common.Description,
					Name:        name,
					ConstLabels: labels,
				}),
			}
		}, int64(config.Common.MaxIdle.Seconds())),
		Cfg: config,
	}
}

// With returns the gauge associated with a stream labelset.
func (g *Gauges) With(labels model.LabelSet) prometheus.Gauge {
	return g.metricVec.With(labels).(prometheus.Gauge)
}

type expiringGauge struct {
	prometheus.Gauge
	lastModSec atomic.Int64
}

// Set sets the Gauge to an arbitrary value.
func (g *expiringGauge) Set(val float64) {
	g.Gauge.Set(val)
	g.lastModSec.Store(time.Now().Unix())
}

// Inc increments the Gauge by 1. Use Add to increment it by arbitrary
// values.
func (g *expiringGauge) Inc() {
	g.Gauge.Inc()
	g.lastModSec.Store(time.Now().Unix())
}

// Dec decrements the Gauge by 1. Use Sub to decrement it by arbitrary
// values.
func (g *expiringGauge) Dec() {
	g.Gauge.Dec()
	g.lastModSec.Store(time.Now().Unix())
}

// Add adds the given value to the Gauge. (The value can be negative,
// resulting in a decrease of the Gauge.)
func (g *expiringGauge) Add(val float64) {
	g.Gauge.Add(val)
	g.lastModSec.Store(time.Now().Unix())
}

// Sub subtracts the given value from the Gauge. (The value can be
// negative, resulting in an increase of the Gauge.)
func (g *expiringGauge) Sub(val float64) {
	g.Gauge.Sub(val)
	g.lastModSec.Store(time.Now().Unix())
}

// SetToCurrentTime sets the Gauge to the current Unix time in seconds.
func (g *expiringGauge) SetToCurrentTime() {
	g.Gauge.SetToCurrentTime()
	g.lastModSec.Store(time.Now().Unix())
}

// HasExpired implements Expirable
func (g *expiringGauge) HasExpired(currentTimeSec int64, maxAgeSec int64) bool {
	return currentTimeSec-g.lastModSec.Load() >= maxAgeSec
}
