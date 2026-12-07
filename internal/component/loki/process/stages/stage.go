package stages

import (
	"fmt"
	"log/slog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/util"
	"github.com/prometheus/client_golang/prometheus"
)

type Entry struct {
	Extracted map[string]any
	loki.Entry
}

type stageOpts struct {
	slogger      *slog.Logger
	registerer   prometheus.Registerer
	minStability featuregate.Stability
	metrics      *stageMetrics
	next         nextFn
}

// stageMetrics holds metrics shared by multiple stages.
type stageMetrics struct {
	// linesDropped counts lines dropped by any stage, by reason.
	linesDropped *prometheus.CounterVec
}

func newStageMetrics(reg prometheus.Registerer) *stageMetrics {
	linesDropped := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "loki_process_dropped_lines_total",
		Help: "A count of all log lines dropped as a result of a pipeline stage",
	}, []string{"reason"})

	return &stageMetrics{
		linesDropped: util.MustRegisterOrGet(reg, linesDropped).(*prometheus.CounterVec),
	}
}

func newStageWithOpts(
	cfg StageConfig,
	opts stageOpts,
) (entryProcessor, error) {

	var (
		err error
		s   entryProcessor
	)
	switch {
	case cfg.DockerConfig != nil:
		s = newDockerStage(opts)
	case cfg.CRIConfig != nil:
		s = newCRIStage(*cfg.CRIConfig, opts)
	case cfg.JSONConfig != nil:
		s, err = newJSONStage(*cfg.JSONConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.LogfmtConfig != nil:
		s = newLogfmtStage(*cfg.LogfmtConfig, opts)
	case cfg.LuhnFilterConfig != nil:
		s = newLuhnFilterStage(*cfg.LuhnFilterConfig, opts)
	case cfg.MetricsConfig != nil:
		s, err = newMetricStage(*cfg.MetricsConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.LabelsConfig != nil:
		s = newLabelStage(*cfg.LabelsConfig, opts)
	case cfg.StructuredMetadata != nil:
		s = newStructuredMetadataStage(*cfg.StructuredMetadata, opts)
	case cfg.StructuredMetadataDropConfig != nil:
		s = newStructuredMetadataDropStage(*cfg.StructuredMetadataDropConfig, opts)
	case cfg.RegexConfig != nil:
		s = newRegexStage(*cfg.RegexConfig, opts)
	case cfg.TimestampConfig != nil:
		s, err = newTimestampStage(*cfg.TimestampConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.OutputConfig != nil:
		s = newOutputStage(*cfg.OutputConfig, opts)
	case cfg.MatchConfig != nil:
		s, err = newMatchStage(*cfg.MatchConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.TemplateConfig != nil:
		s = newTemplateStage(*cfg.TemplateConfig, opts)
	case cfg.TenantConfig != nil:
		s = newTenantStage(*cfg.TenantConfig, opts)
	case cfg.ReplaceConfig != nil:
		s = newReplaceStage(*cfg.ReplaceConfig, opts)
	case cfg.LimitConfig != nil:
		s = newLimitStage(*cfg.LimitConfig, opts)
	case cfg.DropConfig != nil:
		s, err = newDropStage(*cfg.DropConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.MultilineConfig != nil:
		s = newMultilineStage(*cfg.MultilineConfig, opts)
	case cfg.PackConfig != nil:
		s = newPackStage(*cfg.PackConfig, opts)
	case cfg.LabelKeepConfig != nil:
		s = newLabelKeepStage(*cfg.LabelKeepConfig, opts)
	case cfg.LabelDropConfig != nil:
		s, err = newLabelDropStage(*cfg.LabelDropConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.StaticLabelsConfig != nil:
		s = newStaticLabelsStage(*cfg.StaticLabelsConfig, opts)
	case cfg.GeoIPConfig != nil:
		s, err = newGeoIPStage(*cfg.GeoIPConfig, opts)
		if err != nil {
			return nil, err
		}
	case cfg.DecolorizeConfig != nil:
		s = newDecolorizeStage(*cfg.DecolorizeConfig, opts)
	case cfg.SamplingConfig != nil:
		s = newSamplingStage(*cfg.SamplingConfig, opts)
	case cfg.EventLogMessageConfig != nil:
		s = newEventLogMessageStage(cfg.EventLogMessageConfig, opts)
	case cfg.WindowsEventConfig != nil:
		s = newWindowsEventStage(cfg.WindowsEventConfig, opts)
	case cfg.PatternConfig != nil:
		s = newPatternStage(*cfg.PatternConfig, opts)
	case cfg.TruncateConfig != nil:
		s = newTruncateStage(*cfg.TruncateConfig, opts)
	case cfg.SplitJSONConfig != nil:
		s = newSplitJSONStage(*cfg.SplitJSONConfig, opts)
	default:
		panic(fmt.Sprintf("unreachable; should have decoded into one of the StageConfig fields: %+v", cfg))
	}

	return s, nil
}
