package journal

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	"github.com/grafana/alloy/internal/component/loki/source/internal/positions"
	"github.com/grafana/alloy/internal/component/loki/source/journal/internal/sdjournal"
)

func TestTailer(t *testing.T) {
	t.Run("plain text", func(t *testing.T) {
		runTailerTest(t, func(t *testing.T, batcher loki.Batcher, received func() []loki.Entry) {
			pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
				Path: filepath.Join(t.TempDir(), "positions.yml"),
			})
			require.NoError(t, err)
			defer pos.Stop()

			rcs := []*relabel.Config{
				{
					SourceLabels:         model.LabelNames{"__journal_priority_keyword"},
					Separator:            ";",
					Regex:                relabel.MustNewRegexp("(.*)"),
					TargetLabel:          "level",
					Replacement:          "$1",
					Action:               relabel.Replace,
					NameValidationScheme: model.LegacyValidation,
				},
			}

			j := newFakeJournal()
			j.Write(map[string]string{
				"MESSAGE":  "ping",
				"PRIORITY": "3",
			})

			tailer := newTailerWithJournal(tailerOptions{
				logger:  slog.New(slog.DiscardHandler),
				metrics: newMetrics(prometheus.NewRegistry()),
				id:      "test",
				batcher: batcher,
				pos:     pos,
				rcs:     rcs,
			}, j)
			tailer.Start()
			defer tailer.Stop()

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				entries := received()
				require.Len(c, entries, 1)
				require.Equal(c, "ping", entries[0].Line)
				require.Equal(c, model.LabelSet{"job": "test", "level": "error"}, entries[0].Labels)
				require.Equal(c, "1", pos.GetString(positions.CursorKey("test"), ""))
			}, 3*time.Second, 100*time.Millisecond)
		})
	})

	t.Run("parsing error", func(t *testing.T) {
		runTailerTest(t, func(t *testing.T, batcher loki.Batcher, received func() []loki.Entry) {
			pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
				Path: filepath.Join(t.TempDir(), "positions.yml"),
			})
			require.NoError(t, err)
			defer pos.Stop()

			registry := prometheus.NewRegistry()
			rcs := []*relabel.Config{
				{
					Separator:            ";",
					Regex:                relabel.MustNewRegexp("job"),
					Replacement:          "$1",
					Action:               relabel.LabelDrop,
					NameValidationScheme: model.LegacyValidation,
				},
			}

			j := newFakeJournal()
			tailer := newTailerWithJournal(tailerOptions{
				logger:  slog.New(slog.DiscardHandler),
				metrics: newMetrics(registry),
				id:      "test",
				batcher: batcher,
				pos:     pos,
				rcs:     rcs,
			}, j)
			tailer.Start()
			defer tailer.Stop()

			// No labels but correct message
			for range 10 {
				j.Write(map[string]string{
					"MESSAGE":   "ping",
					"CODE_FILE": "journaltarget_test.go",
				})
			}

			// No labels and no message
			for range 10 {
				j.Write(map[string]string{
					"CODE_FILE": "journaltarget_test.go",
				})
			}

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				expectedMetrics := `# HELP loki_source_journal_target_lines_total Total number of successful journal lines read
	# TYPE loki_source_journal_target_lines_total counter
	loki_source_journal_target_lines_total 0
	# HELP loki_source_journal_target_parsing_errors_total Total number of parsing errors while reading journal messages
	# TYPE loki_source_journal_target_parsing_errors_total counter
	loki_source_journal_target_parsing_errors_total{error="empty_labels"} 10
	loki_source_journal_target_parsing_errors_total{error="no_message"} 10
	`
				require.NoError(c, testutil.GatherAndCompare(registry, strings.NewReader(expectedMetrics)))
				require.Len(c, received(), 0)
				require.Equal(c, "20", pos.GetString(positions.CursorKey("test"), ""))
			}, 3*time.Second, 100*time.Millisecond)
		})
	})

	t.Run("json messages", func(t *testing.T) {
		runTailerTest(t, func(t *testing.T, batcher loki.Batcher, received func() []loki.Entry) {
			pos := positions.NewNop()

			registry := prometheus.NewRegistry()

			// Keep only entries from this code file, and copy the code file into a
			// real label so the entry isn't dropped for having no labels.
			rcs := []*relabel.Config{
				{
					SourceLabels:         model.LabelNames{"__journal_code_file"},
					Separator:            ";",
					Regex:                relabel.MustNewRegexp(`journaltarget_test\.go`),
					Replacement:          "$1",
					Action:               relabel.Keep,
					NameValidationScheme: model.LegacyValidation,
				},
				{
					SourceLabels:         model.LabelNames{"__journal_code_file"},
					Separator:            ";",
					Regex:                relabel.MustNewRegexp("(.*)"),
					TargetLabel:          "code_file",
					Replacement:          "$1",
					Action:               relabel.Replace,
					NameValidationScheme: model.LegacyValidation,
				},
			}

			j := newFakeJournal()

			const numMessages = 10
			for range numMessages {
				j.Write(map[string]string{
					"MESSAGE":     "ping",
					"CODE_FILE":   "journaltarget_test.go",
					"OTHER_FIELD": "foobar",
				})
			}

			tailer := newTailerWithJournal(tailerOptions{
				logger:  slog.New(slog.DiscardHandler),
				metrics: newMetrics(registry),
				id:      "test",
				batcher: batcher,
				pos:     pos,
				rcs:     rcs,
				asJSON:  true,
			}, j)
			tailer.Start()
			defer tailer.Stop()

			// asJSON marshals every field of the entry into the line.
			expectMsg := `{"CODE_FILE":"journaltarget_test.go","MESSAGE":"ping","OTHER_FIELD":"foobar"}`

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				entries := received()
				require.Len(c, entries, numMessages)
				for i := range entries {
					require.Equal(c, expectMsg, entries[i].Line)
				}
			}, 3*time.Second, 100*time.Millisecond)
		})
	})
}

func TestTailerV2(t *testing.T) {
	type testCase struct {
		name          string
		failNext      error
		expectedLines []string
		expectedCalls int
	}

	tests := []testCase{
		{
			name:          "retries entry when consumer has stopped",
			failNext:      loki.ErrConsumerStopped,
			expectedLines: []string{"first", "second"},
			expectedCalls: 3,
		},
		{
			name:          "drops entry on unexpected error",
			failNext:      errors.New("unexpected"),
			expectedLines: []string{"second"},
			expectedCalls: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
				Path: filepath.Join(t.TempDir(), "positions.yml"),
			})
			require.NoError(t, err)
			defer pos.Stop()

			consumer := lokitest.NewCollectingConsumer()
			defer consumer.Stop()
			consumer.FailNext(tc.failNext)

			j := newFakeJournal()
			j.Write(map[string]string{"MESSAGE": "first"})
			j.Write(map[string]string{"MESSAGE": "second"})

			tailer := newTailerWithJournal(tailerOptions{
				logger:  slog.New(slog.DiscardHandler),
				metrics: newMetrics(prometheus.NewRegistry()),
				id:      "test",
				// Batch size 1 so each entry is sent in its own Consume call.
				batcher: loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 1),
				pos:     pos,
			}, j)
			tailer.Start()
			defer tailer.Stop()

			require.EventuallyWithT(t, func(c *assert.CollectT) {
				entries := consumer.Entries()
				require.Len(c, entries, len(tc.expectedLines))
				for i := range entries {
					require.Equal(c, tc.expectedLines[i], entries[i].Line)
				}
				require.Equal(c, tc.expectedCalls, consumer.ConsumeCalls())
				require.Equal(c, "2", pos.GetString(positions.CursorKey("test"), ""))
			}, 3*time.Second, 10*time.Millisecond)
		})
	}

	t.Run("stop while retrying", func(t *testing.T) {
		pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
			Path: filepath.Join(t.TempDir(), "positions.yml"),
		})
		require.NoError(t, err)
		defer pos.Stop()

		var calls atomic.Int64
		consumer := lokitest.ConsumerFunc(func(_ context.Context, _ loki.Batch) error {
			calls.Add(1)
			return loki.ErrConsumerStopped
		})

		j := newFakeJournal()
		j.Write(map[string]string{"MESSAGE": "ping"})

		tailer := newTailerWithJournal(tailerOptions{
			logger:  slog.New(slog.DiscardHandler),
			metrics: newMetrics(prometheus.NewRegistry()),
			id:      "test",
			batcher: loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 100),
			pos:     pos,
		}, j)
		tailer.Start()

		require.Eventually(t, func() bool {
			return calls.Load() > 1
		}, 3*time.Second, 10*time.Millisecond)

		done := make(chan struct{})
		go func() {
			tailer.Stop()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("tailer did not stop while retrying")
		}

		require.Equal(t, "", pos.GetString(positions.CursorKey("test"), ""))
	})

	t.Run("flushes when batch is full", func(t *testing.T) {
		pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
			Path: filepath.Join(t.TempDir(), "positions.yml"),
		})
		require.NoError(t, err)
		defer pos.Stop()

		consumer := lokitest.NewCollectingConsumer()
		defer consumer.Stop()

		j := newFakeJournal()
		j.Write(map[string]string{"MESSAGE": "first"})
		j.Write(map[string]string{"MESSAGE": "second"})
		j.Write(map[string]string{"MESSAGE": "third"})

		tailer := newTailerWithJournal(tailerOptions{
			logger:  slog.New(slog.DiscardHandler),
			metrics: newMetrics(prometheus.NewRegistry()),
			id:      "test",
			batcher: loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 2),
			pos:     pos,
		}, j)
		tailer.Start()
		defer tailer.Stop()

		require.EventuallyWithT(t, func(c *assert.CollectT) {
			batches := consumer.Batches()
			require.Len(c, batches, 2)
			require.Equal(c, 2, batches[0].EntryLen())
			require.Equal(c, "first", batches[0].Streams()[0].Entries[0].Line)
			require.Equal(c, "second", batches[0].Streams()[0].Entries[1].Line)
			require.Equal(c, 1, batches[1].EntryLen())
			require.Equal(c, "third", batches[1].Streams()[0].Entries[0].Line)
			require.Equal(c, "3", pos.GetString(positions.CursorKey("test"), ""))
		}, 3*time.Second, 10*time.Millisecond)
	})

	t.Run("flushes on read error", func(t *testing.T) {
		pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
			Path: filepath.Join(t.TempDir(), "positions.yml"),
		})
		require.NoError(t, err)
		defer pos.Stop()

		consumer := lokitest.NewCollectingConsumer()
		defer consumer.Stop()

		j := newFakeJournal()
		j.Write(map[string]string{"MESSAGE": "first"})
		j.Write(map[string]string{"MESSAGE": "second"})
		j.FailAt(1, errors.New("read error"))

		tailer := newTailerWithJournal(tailerOptions{
			logger:  slog.New(slog.DiscardHandler),
			metrics: newMetrics(prometheus.NewRegistry()),
			id:      "test",
			batcher: loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 100),
			pos:     pos,
		}, j)
		tailer.Start()
		defer tailer.Stop()

		require.EventuallyWithT(t, func(c *assert.CollectT) {
			batches := consumer.Batches()
			require.Len(c, batches, 2)
			require.Equal(c, 1, batches[0].EntryLen())
			require.Equal(c, "first", batches[0].Streams()[0].Entries[0].Line)
			require.Equal(c, 1, batches[1].EntryLen())
			require.Equal(c, "second", batches[1].Streams()[0].Entries[0].Line)
			require.Equal(c, "2", pos.GetString(positions.CursorKey("test"), ""))
		}, 3*time.Second, 10*time.Millisecond)
	})

	t.Run("stop before flush does not store cursor of skipped entries", func(t *testing.T) {
		pos, err := positions.New(slog.New(slog.DiscardHandler), positions.Config{
			Path: filepath.Join(t.TempDir(), "positions.yml"),
		})
		require.NoError(t, err)
		defer pos.Stop()

		var calls atomic.Int64
		consumer := lokitest.ConsumerFunc(func(ctx context.Context, _ loki.Batch) error {
			calls.Add(1)
			<-ctx.Done()
			return ctx.Err()
		})

		j := newFakeJournal()
		j.Write(map[string]string{"MESSAGE": "first"})
		// Skipped since it has no MESSAGE field.
		j.Write(map[string]string{"CODE_FILE": "journaltarget_test.go"})

		tailer := newTailerWithJournal(tailerOptions{
			logger:  slog.New(slog.DiscardHandler),
			metrics: newMetrics(prometheus.NewRegistry()),
			id:      "test",
			batcher: loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 100),
			pos:     pos,
		}, j)
		tailer.Start()

		require.Eventually(t, func() bool {
			return calls.Load() == 1
		}, 3*time.Second, 10*time.Millisecond)

		tailer.Stop()

		require.Equal(t, "", pos.GetString(positions.CursorKey("test"), ""))
	})
}

func runTailerTest(t *testing.T, run func(t *testing.T, batcher loki.Batcher, received func() []loki.Entry)) {
	t.Helper()

	t.Run("pipeline v1", func(t *testing.T) {
		recv := lokitest.NewCollectingReceiver()
		defer recv.Stop()
		run(t, loki.NewBatcherV1(loki.NewFanout([]loki.LogsReceiver{recv})), recv.Entries)
	})

	t.Run("pipeline v2", func(t *testing.T) {
		consumer := lokitest.NewCollectingConsumer()
		defer consumer.Stop()
		run(t, loki.NewBatcherV2(slog.New(slog.DiscardHandler), consumer, 100), consumer.Entries)
	})
}

var _ journal = (*fakeJournal)(nil)

func newFakeJournal() *fakeJournal {
	return &fakeJournal{
		written: make(chan struct{}, 1),
	}
}

type fakeJournal struct {
	written chan struct{}

	mut     sync.Mutex
	readpos int
	entries [][]sdjournal.Field
	cursors []string

	failAt  int
	failErr error
}

// FailAt makes Next return err once, when readpos entries have been read.
func (f *fakeJournal) FailAt(readpos int, err error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	f.failAt = readpos
	f.failErr = err
}

// Next implements journal.
func (f *fakeJournal) Next() ([]sdjournal.Field, string, error) {
	f.mut.Lock()
	defer f.mut.Unlock()
	if f.failErr != nil && f.readpos == f.failAt {
		err := f.failErr
		f.failErr = nil
		return nil, "", err
	}

	if f.readpos > len(f.entries)-1 {
		return nil, "", sdjournal.ErrNoData
	}

	entries, cursor := f.entries[f.readpos], f.cursors[f.readpos]
	f.readpos += 1
	return entries, cursor, nil
}

// Realtime implements journal.
func (f *fakeJournal) Realtime() (time.Time, error) {
	return time.Time{}, nil
}

func (f *fakeJournal) Wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-f.written:
		return nil
	}
}

func (f *fakeJournal) Close() {}

func (f *fakeJournal) Write(fields map[string]string) {
	f.mut.Lock()
	defer f.mut.Unlock()

	var entry []sdjournal.Field

	for k, v := range fields {
		entry = append(entry, sdjournal.Field{
			Name:  k,
			Value: v,
		})
	}

	f.entries = append(f.entries, entry)
	f.cursors = append(f.cursors, strconv.Itoa(len(f.entries)))
	select {
	case f.written <- struct{}{}:
	default:
	}
}
