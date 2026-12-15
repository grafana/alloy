package metric

import (
	"encoding"
	"fmt"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"go.uber.org/atomic"
)

// CounterAction is the operation a counter applies for each matching entry.
type CounterAction string

const (
	CounterInc CounterAction = "inc"
	CounterAdd CounterAction = "add"
)

var (
	_ encoding.TextMarshaler   = CounterAction("")
	_ encoding.TextUnmarshaler = (*CounterAction)(nil)
)

// UnmarshalText implements encoding.TextUnmarshaler.
func (a *CounterAction) UnmarshalText(text []byte) error {
	switch action := CounterAction(text); action {
	case CounterInc, CounterAdd:
		*a = action
		return nil
	default:
		return fmt.Errorf("the 'action' counter field must be either 'inc' or 'add', got %q", text)
	}
}

// MarshalText implements encoding.TextMarshaler.
func (a CounterAction) MarshalText() ([]byte, error) {
	return []byte(a), nil
}

// CounterConfig defines a counter metric whose value only goes up.
type CounterConfig struct {
	// Shared fields
	Name        string        `alloy:"name,attr"`
	Description string        `alloy:"description,attr,optional"`
	Source      string        `alloy:"source,attr,optional"`
	Prefix      string        `alloy:"prefix,attr,optional"`
	MaxIdle     time.Duration `alloy:"max_idle_duration,attr,optional"`
	Value       string        `alloy:"value,attr,optional"`

	// Counter-specific fields
	Action          CounterAction `alloy:"action,attr"`
	MatchAll        bool          `alloy:"match_all,attr,optional"`
	CountEntryBytes bool          `alloy:"count_entry_bytes,attr,optional"`
}

// SetToDefault implements syntax.Defaulter.
func (c *CounterConfig) SetToDefault() {
	*c = CounterConfig{
		MaxIdle: 5 * time.Minute,
	}
}

// Validate implements syntax.Validator.
func (c *CounterConfig) Validate() error {
	if c.MaxIdle < 1*time.Second {
		return fmt.Errorf("max_idle_duration must be greater or equal than 1s")
	}

	if c.MatchAll && c.Value != "" {
		return fmt.Errorf("a 'counter' metric supports either 'match_all' or a 'value', but not both")
	}

	if c.CountEntryBytes && (!c.MatchAll || c.Action != CounterAdd) {
		return fmt.Errorf("the 'count_entry_bytes' counter field must be specified along with match_all set to true or action set to 'add'")
	}

	return nil
}

// Counters is a vector of counters for a log stream.
type Counters struct {
	*metricVec
	Cfg *CounterConfig
}

// NewCounters creates a new counter vec.
func NewCounters(name string, config *CounterConfig) *Counters {
	return &Counters{
		metricVec: newMetricVec(func(labels map[string]string) prometheus.Metric {
			return &expiringCounter{
				Counter: prometheus.NewCounter(prometheus.CounterOpts{
					Help:        config.Description,
					Name:        name,
					ConstLabels: labels,
				}),
			}
		}, int64(config.MaxIdle.Seconds())),
		Cfg: config,
	}
}

// With returns the counter associated with a stream labelset.
func (c *Counters) With(labels model.LabelSet) prometheus.Counter {
	return c.metricVec.With(labels).(prometheus.Counter)
}

type expiringCounter struct {
	prometheus.Counter
	lastModSec atomic.Int64
}

// Inc increments the counter by 1. Use Add to increment it by arbitrary
// non-negative values.
func (e *expiringCounter) Inc() {
	e.Counter.Inc()
	e.lastModSec.Store(time.Now().Unix())
}

// Add adds the given value to the counter. It panics if the value is <
// 0.
func (e *expiringCounter) Add(val float64) {
	e.Counter.Add(val)
	e.lastModSec.Store(time.Now().Unix())
}

// HasExpired implements Expirable
func (e *expiringCounter) HasExpired(currentTimeSec int64, maxAgeSec int64) bool {
	return currentTimeSec-e.lastModSec.Load() >= maxAgeSec
}
