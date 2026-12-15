package stages

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/grafana/alloy/internal/sampling"
)

const (
	errSamplingStageInvalidRate = "sampling stage failed to parse rate,Sampling Rate must be between 0.0 and 1.0, received %f"
)

// SamplingConfig contains the configuration for a samplingStage
type SamplingConfig struct {
	DropReason   string  `alloy:"drop_counter_reason,attr,optional"`
	SamplingRate float64 `alloy:"rate,attr"`
}

func (s *SamplingConfig) SetToDefault() {
	s.DropReason = "sampling_stage"
}

func (s *SamplingConfig) Validate() error {
	if err := sampling.ValidateRate(s.SamplingRate); err != nil {
		return fmt.Errorf(errSamplingStageInvalidRate, s.SamplingRate)
	}
	return nil
}

var _ entryProcessor = (*samplingStage)(nil)

// newSamplingStage creates a SamplingStage from config using the shared probabilistic sampler.
func newSamplingStage(cfg SamplingConfig, opts stageOpts) *samplingStage {
	return &samplingStage{
		next:         opts.next,
		logger:       opts.slogger.With("stage", "sampling"),
		sampler:      sampling.NewSampler(cfg.SamplingRate),
		linesDropped: opts.metrics.linesDropped.WithLabelValues(cfg.DropReason),
	}
}

type samplingStage struct {
	next         nextFn
	logger       *slog.Logger
	sampler      *sampling.Sampler
	linesDropped prometheus.Counter
}

func (m *samplingStage) process(ctx context.Context, entries []Entry) error {
	var dst int
	for _, e := range entries {
		if !m.sampler.ShouldSample() {
			m.linesDropped.Inc()
			continue
		}
		entries[dst] = e
		dst++
	}

	if dst == 0 {
		return nil
	}

	return m.next(ctx, entries[:dst])
}
