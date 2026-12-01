package stages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/regexp"
	"github.com/grafana/alloy/internal/component/loki/process/stages/striped"
)

var (
	errMultilineStageEmptyConfig = errors.New("multiline stage config must define `firstline` regular expression")
)

const (
	multilineFlushTimeout    = 10 * time.Second
	multilineFlushDropReason = "multiline_stage_flush"
)

// MultilineConfig contains the configuration for a Multiline stage.
type MultilineConfig struct {
	Expression   *regexp.Regexp `alloy:"firstline,attr"`
	MaxLines     uint64         `alloy:"max_lines,attr,optional"`
	MaxWaitTime  time.Duration  `alloy:"max_wait_time,attr,optional"`
	TrimNewlines bool           `alloy:"trim_newlines,attr,optional"`
}

// defaultMultilineConfig applies the default values on
var defaultMultilineConfig = MultilineConfig{
	MaxLines:     128,
	MaxWaitTime:  3 * time.Second,
	TrimNewlines: true,
}

// SetToDefault implements syntax.Defaulter.
func (args *MultilineConfig) SetToDefault() {
	*args = defaultMultilineConfig
}

// Validate implements syntax.Validator.
func (args *MultilineConfig) Validate() error {
	if args.Expression.IsEmpty() {
		return errMultilineStageEmptyConfig
	}
	if args.MaxWaitTime <= 0 {
		return fmt.Errorf("max_wait_time must be greater than 0")
	}

	return nil
}

var (
	_ entryProcessor = (*multilineStage)(nil)
	_ starter        = (*multilineStage)(nil)
	_ stopper        = (*multilineStage)(nil)
)

// newMultilineStage creates a multilineStage from config
func newMultilineStage(config MultilineConfig, opts stageOpts) *multilineStage {
	return &multilineStage{
		next:    opts.next,
		logger:  opts.slogger.With("stage", "multiline"),
		cfg:     config,
		streams: striped.New[multilineState](0),
		done:    make(chan struct{}),

		linesDropped: opts.metrics.linesDropped.WithLabelValues(multilineFlushDropReason),
	}
}

// multilineStage matches lines to determine whether the following lines belong to a block and should be collapsed
type multilineStage struct {
	next   nextFn
	logger *slog.Logger
	cfg    MultilineConfig

	streams *striped.State[multilineState]

	done chan struct{}
	once sync.Once
	wg   sync.WaitGroup

	linesDropped prometheus.Counter
}

func (m *multilineStage) process(ctx context.Context, entries []Entry) error {
	var dst int
	tx := m.streams.Begin()
	defer tx.Commit()

	for _, e := range entries {
		tx.Compute(e.Labels.FastFingerprint(), func(state multilineState, hasState bool) (multilineState, striped.ComputeOp) {
			isFirstLine := m.cfg.Expression.MatchString(e.Line)

			if !hasState && !isFirstLine {
				// Stream does not have any existing state and it's not identified
				// as the first line of a multiline block so we forward as is.
				entries[dst] = e
				dst++
				return multilineState{}, striped.OpCancel
			}

			switch {
			// Start of new multiline block, flush previous state and set new state
			case isFirstLine:
				if state.currentLines > 0 {
					entries[dst] = state.flush()
					dst++
				}

				state.startLineEntry = e
				line := e.Line
				if m.cfg.TrimNewlines {
					line = strings.TrimRight(line, "\r\n")
				}

				state.buf = append(state.buf, line...)
				state.currentLines++
				state.lastSeen = time.Now()
			// Not a new block but we have a stale block that we need to flush.
			case state.currentLines > 0 && time.Since(state.lastSeen) >= m.cfg.MaxWaitTime:
				entries[dst] = state.flush()
				dst++

				line := e.Line
				if m.cfg.TrimNewlines {
					line = strings.TrimRight(line, "\r\n")
				}

				state.buf = append(state.buf, line...)
				state.currentLines++
				state.lastSeen = time.Now()
			// Append to existing multiline block.
			default:
				if len(state.buf) > 0 {
					state.buf = append(state.buf, '\n')
				}

				line := e.Line
				if m.cfg.TrimNewlines {
					line = strings.TrimRight(line, "\r\n")
				}

				state.buf = append(state.buf, line...)
				state.currentLines++
				state.lastSeen = time.Now()
			}

			// Three places can write to entries[dst]: the isFirstLine case,
			// stale-block case, and this check. The two cases are
			// mutually exclusive switch branches and whichever does resets
			// currentLines to 0 before this entry is appended.
			// So if any of these cases wrote state.currentLines will be 1
			// and can only match if MaxLines == 1. But if MaxLines == 1 we
			// always flush the entry and none of the cases above will ever
			// perform their write.
			if state.currentLines == m.cfg.MaxLines {
				entries[dst] = state.flush()
				dst++
			}

			return state, striped.OpUpdate
		})
	}

	if dst == 0 {
		return nil
	}

	if err := m.next(ctx, entries[:dst]); err != nil {
		tx.Rollback()
		return err
	}
	return nil
}

// start implements starter.
func (m *multilineStage) start() {
	m.wg.Go(func() {
		// process already flushes an expired block as soon as the next entry
		// for that stream arrives, so this only flushes streams that went
		// quiet. Sweeping at half the age threshold caps how late such a
		// block goes out at 1.5*MaxWaitTime.
		interval := max(time.Nanosecond, m.cfg.MaxWaitTime/2)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		for {
			select {
			case <-m.done:
				return
			case <-ticker.C:
				// FlushIf releases the stripe locks before we get here,
				// so an entry arriving for a flushed stream can reach next
				// ahead of the block we are about to send. This can cause OOO
				// for entries, which is an acceptable trade-off for now since
				// it only affects blocks that already timed out.
				// Blocks changed by a call in progress are skipped until a
				// later tick, so a slow next can hold them past
				// 1.5*MaxWaitTime.
				threshold := time.Now().Add(-m.cfg.MaxWaitTime)
				expired, linesByStream := flushStates(m.streams.FlushIf(func(s multilineState) bool {
					return !s.lastSeen.After(threshold)
				}))
				if len(expired) == 0 {
					continue
				}

				ctx, cancel := context.WithTimeout(context.Background(), multilineFlushTimeout)
				if err := m.next(ctx, expired); err != nil {
					// Nothing retries a ticker flush, so the blocks are lost.
					m.linesDropped.Add(float64(len(expired)))
					m.logger.Error("dropped expired multiline blocks that could not be flushed", "lines", len(expired), "streams", linesByStream, "err", err)
				}
				cancel()
			}
		}
	})
}

// stop implements stopper.
func (m *multilineStage) stop(ctx context.Context) {
	m.once.Do(func() { close(m.done) })
	m.wg.Wait()

	entries, linesByStream := flushStates(m.streams.FlushAll())
	if len(entries) == 0 {
		return
	}

	if err := m.next(ctx, entries); err != nil {
		// next doesn't report how many entries got through, so this can
		// include entries a downstream stage already dropped or still holds.
		m.linesDropped.Add(float64(len(entries)))
		m.logger.Error("dropped held multiline blocks that could not be flushed on stop", "lines", len(entries), "streams", linesByStream, "err", err)
	}
}

// flushStates collapses every state that holds a block into an entry, and
// counts the entries per stream. States without a block are left out.
func flushStates(states []multilineState) ([]Entry, map[string]int) {
	var (
		entries       []Entry
		linesByStream map[string]int
	)
	for i := range states {
		if states[i].currentLines == 0 {
			continue
		}
		if linesByStream == nil {
			linesByStream = make(map[string]int)
		}
		e := states[i].flush()
		entries = append(entries, e)
		linesByStream[e.Labels.String()]++
	}
	return entries, linesByStream
}

// multilineState captures the internal state of a running multiline stage.
type multilineState struct {
	buf            []byte
	startLineEntry Entry  // The entry of the start line of a multiline block.
	currentLines   uint64 // The number of lines of the current multiline block.
	lastSeen       time.Time
}

// flush collapses the accumulated block into a single entry and resets
// the line counter and buffer. startLineEntry is intentionally not reset so
// that subsequent lines (before the next start line) inherit its metadata.
func (s *multilineState) flush() Entry {
	collapsed := Entry{
		Extracted: maps.Clone(s.startLineEntry.Extracted),
		Entry: loki.NewEntryWithCreatedUnixMicro(
			s.startLineEntry.Entry.Labels.Clone(),
			s.startLineEntry.Created(),
			push.Entry{
				Timestamp:          s.startLineEntry.Entry.Entry.Timestamp,
				Line:               string(s.buf),
				StructuredMetadata: slices.Clone(s.startLineEntry.Entry.Entry.StructuredMetadata),
			}),
	}

	// Start a new buffer rather than reusing this one: an undo snapshot may still
	// reference it, and the next block would overwrite its bytes.
	s.buf = make([]byte, 0, cap(s.buf))
	s.currentLines = 0

	return collapsed
}
