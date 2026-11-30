package stages

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/model"

	crip "github.com/grafana/alloy/internal/component/loki/process/stages/cri"
	"github.com/grafana/alloy/internal/component/loki/process/stages/striped"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/syntax"
)

type CRIConfig struct {
	MaxPartialLines            int    `alloy:"max_partial_lines,attr,optional"`
	MaxPartialLineSize         uint64 `alloy:"max_partial_line_size,attr,optional"`
	MaxPartialLineSizeTruncate bool   `alloy:"max_partial_line_size_truncate,attr,optional"`
}

var (
	_ syntax.Defaulter = (*CRIConfig)(nil)
	_ syntax.Validator = (*CRIConfig)(nil)
)

var defaultCRIConfig = CRIConfig{
	MaxPartialLines:            100,
	MaxPartialLineSize:         0,
	MaxPartialLineSizeTruncate: false,
}

// SetToDefault implements syntax.Defaulter.
func (args *CRIConfig) SetToDefault() {
	*args = defaultCRIConfig
}

// Validate implements syntax.Validator.
func (args *CRIConfig) Validate() error {
	if args.MaxPartialLines <= 0 {
		return fmt.Errorf("max_partial_lines must be greater than 0")
	}
	return nil
}

func newCRIStage(cfg CRIConfig, opts stageOpts) *criStage {
	var (
		logger         = opts.slogger.With("stage", "cri")
		linesTruncated = getLinesTruncatedMetric(opts.registerer)
		linesFlushed   = getLinesFlushedMetric(opts.registerer)
	)

	return &criStage{
		cfg:            cfg,
		next:           opts.next,
		logger:         logger,
		partialLines:   striped.New[Entry](cfg.MaxPartialLines),
		linesFlushed:   linesFlushed,
		linesTruncated: linesTruncated,
		linesDropped:   opts.metrics.linesDropped.WithLabelValues(criFlushDropReason),
	}
}

func getLinesFlushedMetric(registerer prometheus.Registerer) prometheus.Counter {
	metric := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "loki_process_cri_partial_lines_flushed_total",
		Help: "A count of partial lines that were flushed prematurely due to the max_partial_lines limit being exceeded or shutdown",
	})
	return util.MustRegisterOrGet(registerer, metric).(prometheus.Counter)
}

func getLinesTruncatedMetric(registerer prometheus.Registerer) prometheus.Counter {
	metric := prometheus.NewCounter(prometheus.CounterOpts{
		Name: "loki_process_cri_lines_truncated_total",
		Help: "A count of lines that were truncated due to the max_partial_line_size limit",
	})
	return util.MustRegisterOrGet(registerer, metric).(prometheus.Counter)
}

var (
	_ stopper        = (*criStage)(nil)
	_ entryProcessor = (*criStage)(nil)
)

type criStage struct {
	next   nextFn
	cfg    CRIConfig
	logger *slog.Logger

	partialLines *striped.State[Entry]

	linesFlushed   prometheus.Counter
	linesTruncated prometheus.Counter
	linesDropped   prometheus.Counter
}

const (
	criFlushDropReason = "cri_stage_flush"

	criFlags   = "flags"
	criStream  = "stream"
	criContent = "content"
	criTime    = "time"
)

func (c *criStage) process(ctx context.Context, entries []Entry) error {
	var dst int
	for _, e := range entries {
		parsed, ok := crip.ParseCRI(e.Line)
		if !ok {
			entries[dst] = e
			dst++
			continue
		}

		setCRIProperties(&e, parsed)

		fp := e.Labels.Fingerprint()
		if parsed.Flag == crip.FlagPartial {
			// it's a partial-line buffer it and move on.
			c.partialLines.Update(fp, func(held Entry, _ bool) (Entry, bool) {
				e.Line = ensureTruncateIfRequired(held.Line, e.Line, c.cfg, c.linesTruncated)
				return e, true
			})
			continue
		}

		// If any old partial lines matches with this full-line stream, merge it,
		// else just return the full line.
		c.partialLines.Update(fp, func(held Entry, ok bool) (Entry, bool) {
			if ok {
				e.Line = ensureTruncateIfRequired(held.Line, e.Line, c.cfg, c.linesTruncated)
			}
			return Entry{}, false
		})
		entries[dst] = e
		dst++
	}

	out := entries[:dst]
	// One check per batch keeps the limit approximate. It only prevents leaks.
	// If we have buffered too many, flush all partial lines globally. This
	// includes streams this batch does not own, so their lines go out through
	// our next call and a concurrent batch can reach next ahead of them. That
	// can cause OOO for entries. We consider this an acceptable trade-off,
	// since it is a safety mechanism and no logs are lost.
	if flushed := c.partialLines.FlushIfAtLeast(c.cfg.MaxPartialLines); len(flushed) > 0 {
		c.logger.Warn("partial lines upperbound exceeded, merging it to single line", "threshold", c.cfg.MaxPartialLines)
		c.linesFlushed.Add(float64(len(flushed)))
		out = append(out, flushed...)
	}

	if len(out) == 0 {
		return nil
	}

	return c.next(ctx, out)
}

func (c *criStage) stop(ctx context.Context) {
	entries := c.partialLines.FlushAll()
	if len(entries) == 0 {
		return
	}
	c.linesFlushed.Add(float64(len(entries)))

	linesByStream := make(map[string]int)
	for _, e := range entries {
		linesByStream[e.Labels.String()]++
	}

	if err := c.next(ctx, entries); err != nil {
		// next doesn't report how many entries got through, so this can
		// include entries a downstream stage already dropped or still holds.
		c.linesDropped.Add(float64(len(entries)))
		c.logger.Error("dropped held partial lines that could not be flushed on stop", "lines", len(entries), "streams", linesByStream, "err", err)
	}
}

func ensureTruncateIfRequired(prevLine, newLine string, cfg CRIConfig, linesTruncated prometheus.Counter) string {
	if !cfg.MaxPartialLineSizeTruncate {
		return prevLine + newLine
	}

	// If prev line is already at max size we don't have to concatenate new line.
	if len(prevLine) >= int(cfg.MaxPartialLineSize) {
		// An empty new line discards nothing, so it is not a truncation.
		if len(newLine) > 0 {
			linesTruncated.Inc()
		}
		return prevLine[:cfg.MaxPartialLineSize]
	}

	line := prevLine + newLine

	if len(line) > int(cfg.MaxPartialLineSize) {
		linesTruncated.Inc()
		line = line[:cfg.MaxPartialLineSize]
	}

	return line
}

func setCRIProperties(e *Entry, parsed crip.Parsed) {
	// NOTE: Previous implementation used a "sub-pipeline"
	// to parse CRI logs where the regex stage added these fields
	// as "extracted" values so the other stages could operate on them.
	// We don't need this anymore but it would be a breaking change to
	// no longer set these.
	e.Extracted[criFlags] = parsed.Flag.String()
	e.Extracted[criStream] = parsed.Stream.String()
	e.Extracted[criContent] = parsed.Content
	e.Extracted[criTime] = parsed.Timestamp

	e.Line = parsed.Content

	ts, err := time.Parse(time.RFC3339Nano, parsed.Timestamp)
	if err == nil {
		e.Timestamp = ts
	}

	e.Labels[criStream] = model.LabelValue(parsed.Stream.String())
}
