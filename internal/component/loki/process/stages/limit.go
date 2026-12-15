package stages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"
	"golang.org/x/time/rate"

	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
)

var (
	errLimitStageDropEntry          = errors.New("entry dropped by limit stage")
	errLimitStageInvalidRateOrBurst = errors.New("limit stage failed to parse rate or burst")
	errLimitStageByLabelMustDrop    = errors.New("when ratelimiting by label, drop must be true")
)

const (
	// defaultMaxDistinctLabels is both the default and the minimum for max_distinct_labels.
	defaultMaxDistinctLabels = 10000 // 80bytes per rate.Limiter ~ 1MiB memory
	ratelimitDropReason      = "ratelimit_drop_stage"
)

// LimitConfig sets up a Limit stage.
type LimitConfig struct {
	Rate              float64 `alloy:"rate,attr"`
	Burst             int     `alloy:"burst,attr"`
	Drop              bool    `alloy:"drop,attr,optional"`
	ByLabelName       string  `alloy:"by_label_name,attr,optional"`
	MaxDistinctLabels int     `alloy:"max_distinct_labels,attr,optional"`
}

var (
	_ syntax.Defaulter = (*LimitConfig)(nil)
	_ syntax.Validator = (*LimitConfig)(nil)
)

func (l *LimitConfig) SetToDefault() {
	*l = LimitConfig{MaxDistinctLabels: defaultMaxDistinctLabels}
}

func (l *LimitConfig) Validate() error {
	if l.Rate <= 0 || l.Burst <= 0 {
		return errLimitStageInvalidRateOrBurst
	}

	if l.ByLabelName != "" {
		if !l.Drop {
			return errLimitStageByLabelMustDrop
		}
		if !model.LegacyValidation.IsValidLabelName(l.ByLabelName) {
			return fmt.Errorf(errInvalidLabelName, l.ByLabelName)
		}
	}

	return nil
}

var _ entryProcessor = (*limitStage)(nil)

func newLimitStage(cfg LimitConfig, opts stageOpts) *limitStage {
	logger := opts.slogger.With("stage", "limit")
	if cfg.ByLabelName != "" && cfg.MaxDistinctLabels < defaultMaxDistinctLabels {
		logger.Warn(fmt.Sprintf("max_distinct_labels was adjusted up to the minimal reasonable value of %d", defaultMaxDistinctLabels))
		cfg.MaxDistinctLabels = defaultMaxDistinctLabels
	}

	r := &limitStage{
		next:         opts.next,
		logger:       logger,
		cfg:          cfg,
		linesDropped: opts.metrics.linesDropped.WithLabelValues(ratelimitDropReason),
	}

	if cfg.ByLabelName != "" {
		r.linesDroppedByLabel = getLinesDroppedByLabelMetric(opts.registerer)
		newRateLimiter := func() *rate.Limiter { return rate.NewLimiter(rate.Limit(cfg.Rate), cfg.Burst) }
		gcCb := func() { r.linesDroppedByLabel.Reset() }
		r.rateLimiterByLabel = newGenMap[model.LabelValue](cfg.MaxDistinctLabels, newRateLimiter, gcCb)
	} else {
		r.rateLimiter = rate.NewLimiter(rate.Limit(cfg.Rate), cfg.Burst)
	}

	return r
}

// limitStage applies Label matchers to determine if the include stages should be run
type limitStage struct {
	next   nextFn
	logger *slog.Logger
	cfg    LimitConfig

	rateLimiter        *rate.Limiter
	rateLimiterByLabel generationalMap[model.LabelValue, *rate.Limiter]

	linesDropped        prometheus.Counter
	linesDroppedByLabel *prometheus.CounterVec
}

func (m *limitStage) process(ctx context.Context, entries []Entry) error {
	var dst int

	for _, e := range entries {
		// throttle blocks in the rate limiter until ctx is canceled. The stage
		// deliberately has no cancellation of its own but it's up to the caller
		// to cancel passed ctx.
		err := m.throttle(ctx, e.Labels)
		if err != nil {
			if errors.Is(err, errLimitStageDropEntry) {
				continue
			}
			return err
		}

		entries[dst] = e
		dst++
	}

	if dst == 0 {
		return nil
	}

	return m.next(ctx, entries[:dst])
}

// throttle applies the configured rate limit to the entry. It returns
// errLimitStageDropEntry when the entry is rate-limited and must be dropped.
func (m *limitStage) throttle(ctx context.Context, labels model.LabelSet) error {
	if m.cfg.ByLabelName != "" {
		labelValue, ok := labels[model.LabelName(m.cfg.ByLabelName)]
		if !ok {
			// if no label found, dont ratelimit
			return nil
		}
		rl := m.rateLimiterByLabel.getOrCreate(labelValue)
		if rl.Allow() {
			return nil
		}
		m.linesDropped.Inc()
		m.linesDroppedByLabel.WithLabelValues(m.cfg.ByLabelName, string(labelValue)).Inc()
		return errLimitStageDropEntry
	}

	if m.cfg.Drop {
		if m.rateLimiter.Allow() {
			return nil
		}
		m.linesDropped.Inc()
		return errLimitStageDropEntry
	}

	return m.rateLimiter.Wait(ctx)
}

// generationalMap is ported from Loki's pkg/util package. It didn't exist
// in our dependency at the time, so I copied the implementation over.
type generationalMap[K comparable, V any] struct {
	mut    *sync.Mutex
	oldgen map[K]V
	newgen map[K]V

	maxSize int
	newV    func() V
	gcCb    func()
}

// newGenMap created which maintains at most maxSize recently used entries
func newGenMap[K comparable, V any](maxSize int, newV func() V, gcCb func()) generationalMap[K, V] {
	return generationalMap[K, V]{
		mut:     &sync.Mutex{},
		newgen:  make(map[K]V),
		maxSize: maxSize,
		newV:    newV,
		gcCb:    gcCb,
	}
}

func (m *generationalMap[K, T]) getOrCreate(key K) T {
	m.mut.Lock()
	defer m.mut.Unlock()
	v, ok := m.newgen[key]
	if !ok {
		if v, ok = m.oldgen[key]; !ok {
			v = m.newV()
		}
		m.newgen[key] = v

		if len(m.newgen) == m.maxSize {
			m.oldgen = m.newgen
			m.newgen = make(map[K]T)
			if m.gcCb != nil {
				m.gcCb()
			}
		}
	}
	return v
}

func getLinesDroppedByLabelMetric(registerer prometheus.Registerer) *prometheus.CounterVec {
	linesDroppedByLabel := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "loki_process_dropped_lines_by_label_total",
		Help: "A count of all log lines dropped as a result of a pipeline stage",
	}, []string{"label_name", "label_value"})
	return util.MustRegisterOrGet(registerer, linesDroppedByLabel).(*prometheus.CounterVec)
}
