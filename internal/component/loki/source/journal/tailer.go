package journal

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/grafana/loki/pkg/push"
	jsoniter "github.com/json-iterator/go"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/relabel"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/component/loki/source/journal/internal/sdjournal"
)

type tailerOptions struct {
	logger  *slog.Logger
	metrics *metrics
	batcher loki.Batcher

	id  string
	pos positions.Positions

	rcs    []*relabel.Config
	labels map[string]string
	asJSON bool
}

func newTailerWithJournal(opts tailerOptions, journal journal) *tailer {
	labelMap := make(map[string]string, len(opts.labels)+1)
	maps.Copy(labelMap, opts.labels)
	if labelMap["job"] == "" {
		labelMap["job"] = opts.id
	}
	lbls := labels.FromMap(labelMap)

	ctx, cancel := context.WithCancel(context.Background())

	return &tailer{
		journal: journal,
		batcher: opts.batcher,
		logger:  opts.logger,
		metrics: opts.metrics,

		key: positions.CursorKey(opts.id),
		pos: opts.pos,

		rcs:    opts.rcs,
		labels: lbls,
		br:     labels.NewBuilder(lbls),
		asJson: opts.asJSON,

		ctx:    ctx,
		cancel: cancel,
	}
}

type journal interface {
	Next() ([]sdjournal.Field, string, error)
	Realtime() (time.Time, error)
	Wait(ctx context.Context) error
	Close()
}

type tailer struct {
	journal journal
	logger  *slog.Logger
	metrics *metrics
	batcher loki.Batcher

	rcs    []*relabel.Config
	labels labels.Labels
	br     *labels.Builder

	asJson bool

	key string
	pos positions.Positions

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

func (t *tailer) Start() {
	t.wg.Go(func() {
		// readCursor is the cursor of the last entry read. It is only stored in
		// positions after a flush.
		var readCursor string

		for {
			if t.ctx.Err() != nil {
				return
			}

			fields, cursor, err := t.journal.Next()
			if errors.Is(err, sdjournal.ErrNoData) {
				// Nothing more to read right now so we flush what we have.
				t.flush(readCursor)
				if err := t.journal.Wait(t.ctx); err != nil && !errors.Is(err, context.Canceled) {
					t.logger.Error("failed waiting for journal entry", "err", err)
					return
				}
				continue
			}

			if err != nil {
				t.logger.Error("failed to read journal entry", "err", err)
				t.flush(readCursor)
				select {
				case <-t.ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
					continue
				}
			}

			// Set before the entry is processed so skipped entries
			// also advance the cursor stored on the next flush.
			readCursor = cursor
			t.br.Reset(t.labels)

			var line string
			if t.asJson {
				m := make(map[string]string, len(fields))
				setLabels(t.br, fields, func(f sdjournal.Field) {
					m[f.Name] = f.Value
				})

				json := jsoniter.ConfigCompatibleWithStandardLibrary
				bb, err := json.Marshal(m)
				if err != nil {
					t.logger.Error("could not marshal journal fields as JSON", "err", err)
					continue
				}
				line = string(bb)
			} else {
				setLabels(t.br, fields, func(f sdjournal.Field) {
					if f.Name == sdjournal.FieldMessage {
						line = f.Value
					}
				})
			}

			if line == "" {
				t.logger.Debug("received journal entry without MESSAGE field, skipping")
				t.metrics.journalErrors.WithLabelValues(noMessageError).Inc()
				continue
			}

			if !relabel.ProcessBuilder(t.br, t.rcs...) {
				t.logger.Debug("journal entry dropped by relabel rules")
				t.metrics.journalErrors.WithLabelValues(emptyLabelsError).Inc()
				continue
			}

			lset := make(model.LabelSet)
			t.br.Range(func(l labels.Label) {
				if strings.HasPrefix(l.Name, "__") {
					return
				}
				lset[model.LabelName(l.Name)] = model.LabelValue(l.Value)
			})

			if len(lset) == 0 {
				t.logger.Debug("received journal entry without labels")
				t.metrics.journalErrors.WithLabelValues(emptyLabelsError).Inc()
				continue
			}

			ts, err := t.journal.Realtime()
			if err != nil {
				t.logger.Warn("failed to get journal entry time defaulting to now", "err", err)
				ts = time.Now()
			}

			full := t.batcher.Add(lset, push.Entry{
				Timestamp: ts,
				Line:      line,
			})
			if full {
				t.flush(readCursor)
			}
		}
	})
}

// flush delivers the entries added to the batcher and stores readCursor, the
// cursor of the last entry read. If the tailer is stopped the entries are not
// delivered and readCursor is not stored, so they are read again on the next
// start. Other delivery errors drop the entries.
func (t *tailer) flush(readCursor string) {
	n, err := t.batcher.Flush(t.ctx)
	if err != nil {
		if t.ctx.Err() != nil {
			return
		}
		t.logger.Error("failed to send entries, dropping them", "err", err)
	}

	t.metrics.journalLines.Add(float64(n))

	// readCursor is empty until the first entry is successfully read.
	if readCursor != "" {
		t.pos.PutString(t.key, "", readCursor)
	}
}

func (t *tailer) Stop() {
	t.cancel()
	t.wg.Wait()
	t.journal.Close()
}

const labelNamePrefix = "__journal_"

func setLabels(br *labels.Builder, fields []sdjournal.Field, visit func(f sdjournal.Field)) {
	for _, f := range fields {
		if f.Name == sdjournal.FieldPriority {
			br.Set(labelNamePrefix+"priority_keyword", makeJournalPriority(f.Value))
		}
		br.Set(labelNamePrefix+strings.ToLower(f.Name), f.Value)
		visit(f)
	}
}

func makeJournalPriority(priority string) string {
	switch priority {
	case "0":
		return "emerg"
	case "1":
		return "alert"
	case "2":
		return "crit"
	case "3":
		return "error"
	case "4":
		return "warning"
	case "5":
		return "notice"
	case "6":
		return "info"
	case "7":
		return "debug"
	}
	return priority
}
