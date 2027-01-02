package stages

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/runtime/logging"
	"github.com/grafana/alloy/syntax"
)

func TestMultilineStage(t *testing.T) {
	now := time.Now()

	type testCase struct {
		name     string
		config   string
		entries  []Entry
		expected []Entry
	}

	tests := []testCase{
		{
			name: "flush on new start line",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "3s"
				trim_newlines = true
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line before 1", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line before 2", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 1", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 2", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation A", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation B", now),
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "not a start line before 1", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "not a start line before 2", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 1\nnot a start line", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 2\ncontinuation A\ncontinuation B", now),
			},
		},
		{
			name: "multiple streams flush independently",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "3s"
				trim_newlines = true
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "one"}, "START line 1\r\n", now.Add(0*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "one"}, "not a start line 1\r\n", now.Add(1*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "two"}, "START line 1\n", now.Add(2*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "one"}, "not a start line 2\n", now.Add(3*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "two"}, "START line 2\n", now.Add(4*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "one"}, "START line 2", now.Add(5*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "one"}, "not a start line 1", now.Add(6*time.Millisecond)),
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "one"}, model.LabelSet{"value": "one"}, "START line 1\nnot a start line 1\nnot a start line 2", now.Add(0*time.Millisecond)),
				newEntry(map[string]any{"value": "two"}, model.LabelSet{"value": "two"}, "START line 1", now.Add(2*time.Millisecond)),
				newEntry(map[string]any{"value": "two"}, model.LabelSet{"value": "two"}, "START line 2", now.Add(4*time.Millisecond)),
				newEntry(map[string]any{"value": "one"}, model.LabelSet{"value": "one"}, "START line 2\nnot a start line 1", now.Add(5*time.Millisecond)),
			},
		},
		{
			name: "max lines of 1",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_lines     = 1
				max_wait_time = "1h"
				trim_newlines = true
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation line", now.Add(1*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 2", now.Add(2*time.Millisecond)),
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "continuation line", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 2", now.Add(2*time.Millisecond)),
			},
		},
		{
			name: "start line entry preserved across repeated max_lines flushes",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_lines     = 2
				max_wait_time = "3s"
				trim_newlines = true
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 1", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation 1", now.Add(1*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation 2", now.Add(2*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation 3", now.Add(3*time.Millisecond)),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation 4", now.Add(4*time.Millisecond)),
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 1\ncontinuation 1", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "continuation 2\ncontinuation 3", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "continuation 4", now),
			},
		},
		{
			name: "structured metadata is kept per flushed block",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "3s"
				trim_newlines = true
			}
			`,
			entries: []Entry{
				newTestEntry(map[string]any{}, model.LabelSet{"value": "one"}, push.Entry{
					Timestamp: now,
					Line:      "START line 1",
					StructuredMetadata: push.LabelsAdapter{
						push.LabelAdapter{Name: "sm-key1", Value: "sm-value1"},
					},
				}),
				newTestEntry(map[string]any{}, model.LabelSet{"value": "one"}, push.Entry{
					Timestamp: now.Add(1 * time.Millisecond),
					Line:      "START line 2",
					StructuredMetadata: push.LabelsAdapter{
						push.LabelAdapter{Name: "sm-key2", Value: "sm-value2"},
					},
				}),
			},
			expected: []Entry{
				newTestEntry(map[string]any{"value": "one"}, model.LabelSet{"value": "one"}, push.Entry{
					Timestamp: now,
					Line:      "START line 1",
					StructuredMetadata: push.LabelsAdapter{
						push.LabelAdapter{Name: "sm-key1", Value: "sm-value1"},
					},
				}),
				newTestEntry(map[string]any{"value": "one"}, model.LabelSet{"value": "one"}, push.Entry{
					Timestamp: now.Add(1 * time.Millisecond),
					Line:      "START line 2",
					StructuredMetadata: push.LabelsAdapter{
						push.LabelAdapter{Name: "sm-key2", Value: "sm-value2"},
					},
				}),
			},
		},
		{
			name: "trim_newlines false leaves newlines in the joined lines",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "3s"
				trim_newlines = false
			}
			`,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line before 1", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line before 2", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 1\n", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 2\r\n", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 3", now),
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "not a start line before 1", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "not a start line before 2", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 1\n\nnot a start line", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 2\r\n", now),
				newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 3", now),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			runPipelineTest(t, loadConfig(tt.config), tt.entries, tt.expected)
		})
	}
}

func TestMultilineStageMaxWaitTime(t *testing.T) {
	cfgs := loadConfig(`
	stage.multiline {
		firstline     = "^START"
		max_wait_time = "100ms"
		max_lines     = 3
		trim_newlines = true
	}
	`)

	var (
		now     = time.Now()
		entries = []Entry{
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line", now),
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation line 1", now.Add(1*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation line 2", now.Add(2*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 2", now.Add(3*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "continuation line 1", now.Add(4*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "START line 3", now.Add(5*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "active"}, "START active", now.Add(6*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "idle"}, "START idle", now.Add(7*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "active"}, "continuation active", now.Add(8*time.Second)),
			// Reaches max_lines, so the block is flushed by process and the
			// stream is left holding a state without a block.
			newEntry(map[string]any{}, model.LabelSet{"value": "full"}, "START full", now.Add(9*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "full"}, "full 1", now.Add(10*time.Second)),
			newEntry(map[string]any{}, model.LabelSet{"value": "full"}, "full 2", now.Add(11*time.Second)),
			// Arrives after that state expired, so it passes through as is.
			newEntry(map[string]any{}, model.LabelSet{"value": "full"}, "full 3", now.Add(12*time.Second)),
		}
		expected = []Entry{
			newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line\ncontinuation line 1", entries[0].Timestamp),
			newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "continuation line 2", entries[2].Timestamp),
			newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 2", entries[3].Timestamp),
			newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "continuation line 1", entries[4].Timestamp),
			newEntry(map[string]any{"value": "label"}, model.LabelSet{"value": "label"}, "START line 3", entries[5].Timestamp),
			newEntry(map[string]any{"value": "idle"}, model.LabelSet{"value": "idle"}, "START idle", entries[7].Timestamp),
			newEntry(map[string]any{"value": "active"}, model.LabelSet{"value": "active"}, "START active\ncontinuation active", entries[6].Timestamp),
			newEntry(map[string]any{"value": "full"}, model.LabelSet{"value": "full"}, "START full\nfull 1\nfull 2", entries[9].Timestamp),
			newEntry(map[string]any{"value": "full"}, model.LabelSet{"value": "full"}, "full 3", entries[12].Timestamp),
		}
	)

	var (
		mu        sync.Mutex
		collected []Entry
	)
	next := func(_ context.Context, entries []Entry) error {
		mu.Lock()
		collected = append(collected, entries...)
		mu.Unlock()
		return nil
	}

	p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(), featuregate.StabilityGenerallyAvailable, cfgs, next)
	require.NoError(t, err)
	defer p.stop(t.Context())

	require.NoError(t, p.process(context.Background(), []Entry{entries[0]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[1]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[9], entries[10], entries[11]}))
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, p.process(context.Background(), []Entry{entries[2]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[12]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[3]}))
	time.Sleep(300 * time.Millisecond)
	require.NoError(t, p.process(context.Background(), []Entry{entries[4]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[5]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[6]}))
	require.NoError(t, p.process(context.Background(), []Entry{entries[7]}))
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, p.process(context.Background(), []Entry{entries[8]}))

	require.EventuallyWithT(t, func(c *assert.CollectT) {
		mu.Lock()
		defer mu.Unlock()
		assertEntriesUnordered(c, expected, collected, entryCheckFNs{})
	}, 2*time.Second, 100*time.Millisecond)
}

// TestMultilineStageFlushOnShutdown verifies that held blocks are flushed when
// stop is called, and counted as dropped when the flush fails. Stream d reaches
// max_lines during process, so it holds a state without a block, which stop
// must not emit.
func TestMultilineStageFlushOnShutdown(t *testing.T) {
	now := time.Now()

	type testCase struct {
		name            string
		nextErr         error
		expected        []Entry
		expectedMetrics string
	}

	tests := []testCase{
		{
			name: "flushes held blocks",
			expected: []Entry{
				newEntry(map[string]any{"value": "stream-d"}, model.LabelSet{"value": "stream-d"}, "START d\nline d 1\nline d 2", now),
				newEntry(map[string]any{"value": "stream-a"}, model.LabelSet{"value": "stream-a"}, "START a\nline a", now),
				newEntry(map[string]any{"value": "stream-b"}, model.LabelSet{"value": "stream-b"}, "START b", now),
				newEntry(map[string]any{"value": "stream-c"}, model.LabelSet{"value": "stream-c"}, "START c", now),
			},
			expectedMetrics: `
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="multiline_stage_flush"} 0
`,
		},
		{
			name:    "records dropped lines when flush fails",
			nextErr: context.DeadlineExceeded,
			expected: []Entry{
				newEntry(map[string]any{"value": "stream-d"}, model.LabelSet{"value": "stream-d"}, "START d\nline d 1\nline d 2", now),
			},
			expectedMetrics: `
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="multiline_stage_flush"} 3
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			cfgs := loadConfig(`
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "1m"
				max_lines     = 3
				trim_newlines = true
			}
			`)

			var (
				stopping  bool
				collected []Entry
			)
			next := func(_ context.Context, entries []Entry) error {
				if stopping && tt.nextErr != nil {
					return tt.nextErr
				}
				collected = append(collected, entries...)
				return nil
			}

			registry := prometheus.NewRegistry()
			p, err := newPipeline(logging.NewSlogNop(), registry, featuregate.StabilityGenerallyAvailable, cfgs, next)
			require.NoError(t, err)
			ms, ok := p.stages[0].(*multilineStage)
			require.True(t, ok)

			require.NoError(t, p.process(context.Background(), []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-a"}, "START a", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-a"}, "line a", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-b"}, "START b", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-c"}, "START c", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-d"}, "START d", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-d"}, "line d 1", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "stream-d"}, "line d 2", now),
			}))

			stopping = true
			p.stop(t.Context())

			assertEntriesUnordered(t, tt.expected, collected, entryCheckFNs{})
			require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(tt.expectedMetrics), "loki_process_dropped_lines_total"))

			require.Empty(t, ms.streams.FlushAll(), "streams should be empty after stop")
		})
	}
}

func TestMultilineStageRollback(t *testing.T) {
	now := time.Now()

	type testCase struct {
		name   string
		config string
		// before is processed before the failing call and is not retried.
		before []Entry
		// entries fails once and is then retried.
		entries  func() []Entry
		expected []Entry
	}

	tests := []testCase{
		{
			name: "restores a block the failed call appended to",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "1m"
			}
			`,
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "START held", now),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "line held", now),
					newEntry(map[string]any{}, model.LabelSet{"value": "forwarded"}, "forwarded", now),
				}
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "held"}, model.LabelSet{"value": "held"}, "START held\nline held", now),
				newEntry(map[string]any{"value": "forwarded"}, model.LabelSet{"value": "forwarded"}, "forwarded", now),
			},
		},
		{
			name: "restores a block the failed call flushed on a new start line",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "1m"
			}
			`,
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "START held", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "line held", now),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "START next", now),
				}
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "held"}, model.LabelSet{"value": "held"}, "START held\nline held", now),
				newEntry(map[string]any{"value": "held"}, model.LabelSet{"value": "held"}, "START next", now),
			},
		},
		{
			name: "restores a block the failed call flushed at max_lines",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_lines     = 2
				max_wait_time = "1m"
			}
			`,
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "START held", now),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "line held", now),
				}
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "held"}, model.LabelSet{"value": "held"}, "START held\nline held", now),
			},
		},
		{
			name: "removes a block the failed call started",
			config: `
			stage.multiline {
				firstline     = "^START"
				max_wait_time = "1m"
			}
			`,
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"value": "new"}, "START new", now),
					newEntry(map[string]any{}, model.LabelSet{"value": "forwarded"}, "forwarded", now),
				}
			},
			expected: []Entry{
				newEntry(map[string]any{"value": "new"}, model.LabelSet{"value": "new"}, "START new", now),
				newEntry(map[string]any{"value": "forwarded"}, model.LabelSet{"value": "forwarded"}, "forwarded", now),
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var (
				fail      bool
				collected []Entry
			)
			next := func(_ context.Context, entries []Entry) error {
				if fail {
					return context.Canceled
				}
				collected = append(collected, entries...)
				return nil
			}

			p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(), featuregate.StabilityGenerallyAvailable, loadConfig(tt.config), next)
			require.NoError(t, err)

			if len(tt.before) > 0 {
				require.NoError(t, p.process(context.Background(), tt.before))
			}

			fail = true
			require.Error(t, p.process(context.Background(), tt.entries()))

			fail = false
			require.NoError(t, p.process(context.Background(), tt.entries()))

			p.stop(t.Context())

			assertEntriesUnordered(t, tt.expected, collected, entryCheckFNs{})
		})
	}

	t.Run("the ticker skips blocks of a call in progress", func(t *testing.T) {
		t.Parallel()

		var (
			mu        sync.Mutex
			collected []Entry

			failingCallBlocked = make(chan struct{})
			releaseFailingCall = make(chan struct{})
		)
		next := func(_ context.Context, entries []Entry) error {
			// Only the failing call forwards this line. It blocks until the
			// ticker had time to run, then fails.
			if slices.ContainsFunc(entries, func(e Entry) bool { return e.Line == "forwarded" }) {
				close(failingCallBlocked)
				<-releaseFailingCall
				return context.Canceled
			}

			mu.Lock()
			defer mu.Unlock()
			collected = append(collected, entries...)
			return nil
		}

		cfgs := loadConfig(`
		stage.multiline {
			firstline     = "^START"
			max_wait_time = "20ms"
		}
		`)
		p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(), featuregate.StabilityGenerallyAvailable, cfgs, next)
		require.NoError(t, err)

		// The failing call starts a block and blocks in next with a line from
		// another stream.
		failingErr := make(chan error, 1)
		go func() {
			failingErr <- p.process(context.Background(), []Entry{
				newEntry(map[string]any{}, model.LabelSet{"value": "held"}, "START held", now),
				newEntry(map[string]any{}, model.LabelSet{"value": "forwarded"}, "forwarded", now),
			})
		}()
		<-failingCallBlocked

		// The block expires while the call is in progress, but the ticker must
		// not flush it.
		time.Sleep(100 * time.Millisecond)

		// The failing call fails and removes the block it started.
		close(releaseFailingCall)
		require.Error(t, <-failingErr)

		p.stop(t.Context())

		mu.Lock()
		defer mu.Unlock()
		assertEntriesUnordered(t, nil, collected, entryCheckFNs{})
	})
}

// TestMultilineStagePassThroughNoLabelRace is a race-detector regression test.
// Pass-through entries (non-start lines before any start line) are emitted
// unchanged, meaning a downstream stage can share the same Labels map. A bug
// where FastFingerprint() was called after emitting an entry would race with
// downstream label mutations.
func TestMultilineStagePassThroughNoLabelRace(t *testing.T) {
	cfgs := loadConfig(`
	stage.multiline {
		firstline     = "^START"
		max_wait_time = "3s"
		trim_newlines = true
	}
	`)

	var wg sync.WaitGroup
	next := func(_ context.Context, entries []Entry) error {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for _, e := range entries {
				// Simulate a downstream stage (e.g. static_labels)
				// mutating the Labels map of a received entry,
				// concurrently with this stage processing later batches.
				e.Labels["injected"] = "value"
			}
		}()
		return nil
	}

	p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(), featuregate.StabilityGenerallyAvailable, cfgs, next)
	require.NoError(t, err)

	for i := 0; i < 50; i++ {
		require.NoError(t, p.process(context.Background(), []Entry{
			newEntry(map[string]any{}, model.LabelSet{"value": "label"}, "not a start line", time.Now()),
		}))
	}

	wg.Wait()
	p.stop(t.Context())
}

func TestValidateMultilineConfig(t *testing.T) {
	type testCase struct {
		name      string
		config    string
		expectErr bool
	}

	tests := []testCase{
		{
			name: "valid",
			config: `
				firstline     = "^START"
				max_wait_time = "3s"
			`,
		},
		{
			name: "max_wait_time must be greater than 0",
			config: `
				firstline     = "^START"
				max_wait_time = "0s"
			`,
			expectErr: true,
		},
		{
			name: "empty expression",
			config: `
				firstline = ""
			`,
			expectErr: true,
		},
		{
			name: "invalid regex",
			config: `
				firstline = "["
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var cfg MultilineConfig
			err := syntax.Unmarshal([]byte(tt.config), &cfg)
			if tt.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
		})
	}
}

func BenchmarkMultilineStage(b *testing.B) {
	cfgs := loadConfig(`
	stage.multiline {
		firstline     = "^Date:"
		max_wait_time = "3s"
		max_lines     = 128
		trim_newlines = true
	}
	`)

	b.Run("single stream", func(b *testing.B) {
		entries := make([]push.Entry, 10)
		entries[0] = push.Entry{Timestamp: time.Now(), Line: "Date: Mon, 01 Jan 2024 00:00:00 +0000 error occurred"}
		for i := 1; i < len(entries); i++ {
			entries[i] = push.Entry{Timestamp: time.Now(), Line: "\tat com.example.Foo.bar(Foo.java:42)"}
		}

		batch := loki.NewBatch()
		batch.Add(loki.NewStream(model.LabelSet{"job": "bench"}, entries...))

		runPipelineBenchmark(b, cfgs, []loki.Batch{batch})
	})

	b.Run("multiple streams", func(b *testing.B) {
		const (
			numBatches     = 10
			blocksPerBatch = 5
			linesPerBlock  = 10
		)

		batches := make([]loki.Batch, numBatches)
		for w := range batches {
			labels := model.LabelSet{"worker": model.LabelValue(fmt.Sprintf("%d", w))}

			entries := make([]push.Entry, 0, blocksPerBatch*linesPerBlock)
			for i := 0; i < blocksPerBatch; i++ {
				entries = append(entries, push.Entry{Timestamp: time.Now(), Line: "Date: Mon, 01 Jan 2024 00:00:00 +0000 error occurred"})
				for l := 1; l < linesPerBlock; l++ {
					entries = append(entries, push.Entry{Timestamp: time.Now(), Line: "\tat com.example.Foo.bar(Foo.java:42)"})
				}
			}

			batch := loki.NewBatch()
			batch.Add(loki.NewStream(labels, entries...))
			batches[w] = batch
		}

		runPipelineBenchmark(b, cfgs, batches)
	})
}
