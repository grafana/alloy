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
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/runtime/logging"
)

var (
	criTestTimeStr = "2019-01-01T01:00:00.000000001Z"
	criTestTime, _ = time.Parse(time.RFC3339Nano, criTestTimeStr)
	criTestTime2   = time.Now()

	tagFTime1Str = "2019-05-07T18:57:50.904275087+00:00"
	tagFTime1, _ = time.Parse(time.RFC3339Nano, tagFTime1Str)
	tagFTime2Str = "2019-05-07T18:57:55.904275087+00:00"
	tagFTime2, _ = time.Parse(time.RFC3339Nano, tagFTime2Str)
)

func TestCRIStage(t *testing.T) {
	type testCase struct {
		name                        string
		entries                     []Entry
		expected                    []Entry
		cfg                         CRIConfig
		expectedPartialLinesFlushed int
		expectedLinesTruncated      int
	}

	tests := []testCase{
		{
			name: "full line",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, criTestTimeStr+" stderr F message", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"flags": "F", "stream": "stderr", "content": "message", "time": criTestTimeStr},
					model.LabelSet{"stream": "stderr"},
					"message",
					criTestTime,
				),
			},
		},
		{
			name: "full line multiline",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, criTestTimeStr+" stderr F message\nmessage2", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"flags": "F", "stream": "stderr", "content": "message\nmessage2", "time": criTestTimeStr},
					model.LabelSet{"stream": "stderr"},
					"message\nmessage2",
					criTestTime,
				),
			},
		},
		{
			name: "with invalid timestamp",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, "3242 stderr F message", criTestTime2),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"flags": "F", "stream": "stderr", "content": "message", "time": "3242"},
					model.LabelSet{"stream": "stderr"},
					"message",
					criTestTime2,
				),
			},
		},
		{
			name: "with invalid line",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, "i'm invalid!!!", criTestTime2),
			},
			expected: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, "i'm invalid!!!", criTestTime2),
			},
		},
		{
			name: "without flag",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{}, "something stderr looks like it could be cri", criTestTime2),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"flags": "F", "stream": "stderr", "content": "looks like it could be cri", "time": "something"},
					model.LabelSet{"stream": "stderr"},
					"looks like it could be cri",
					criTestTime2,
				),
			},
		},
		{
			name: "tag F",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout F some full line", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime2Str+" stdout F log", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "some full line", "time": tagFTime1Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"some full line",
					tagFTime1,
				),
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "log", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"log",
					tagFTime2,
				),
			},
		},
		{
			name: "tag P multi-stream",
			cfg:  defaultCRIConfig,
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 1 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar2"}, tagFTime1Str+" stdout P partial line 2 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime2Str+" stdout F log finished", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar2"}, tagFTime2Str+" stdout F another full log", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "log finished", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"partial line 1 log finished",
					tagFTime2,
				),
				newEntry(
					map[string]any{"foo": "bar2", "flags": "F", "stream": "stdout", "content": "another full log", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar2", "stream": "stdout"},
					"partial line 2 another full log",
					tagFTime2,
				),
			},
		},
		{
			name: "tag P single stream",
			cfg:  CRIConfig{MaxPartialLines: 3},
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 1 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 2 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 3 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 4 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime2Str+" stdout F log finished", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime2Str+" stdout F another full log", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "log finished", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"partial line 1 partial line 2 partial line 3 partial line 4 log finished",
					tagFTime2,
				),
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "another full log", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"another full log",
					tagFTime2,
				),
			},
		},
		{
			name: "tag P multi-stream with truncation",
			cfg:  CRIConfig{MaxPartialLines: 100, MaxPartialLineSizeTruncate: true, MaxPartialLineSize: 11},
			entries: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime1Str+" stdout P partial line 1 ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar2"}, tagFTime1Str+" stdout P partial", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, tagFTime2Str+" stdout F log finished", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar2"}, tagFTime2Str+" stdout F full", time.Now()),
			},
			expected: []Entry{
				newEntry(
					map[string]any{"foo": "bar", "flags": "F", "stream": "stdout", "content": "log finished", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"partial lin",
					tagFTime2,
				),
				newEntry(
					map[string]any{"foo": "bar2", "flags": "F", "stream": "stdout", "content": "full", "time": tagFTime2Str},
					model.LabelSet{"foo": "bar2", "stream": "stdout"},
					"partialfull",
					tagFTime2,
				),
			},
			expectedLinesTruncated: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			expectedMetrics := fmt.Sprintf(`
# HELP loki_process_cri_lines_truncated_total A count of lines that were truncated due to the max_partial_line_size limit
# TYPE loki_process_cri_lines_truncated_total counter
loki_process_cri_lines_truncated_total %d
# HELP loki_process_cri_partial_lines_flushed_total A count of partial lines that were flushed prematurely due to the max_partial_lines limit being exceeded or shutdown
# TYPE loki_process_cri_partial_lines_flushed_total counter
loki_process_cri_partial_lines_flushed_total %d
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="cri_stage_flush"} 0
`, tt.expectedLinesTruncated, tt.expectedPartialLinesFlushed)

			runPipelineTest(t, []StageConfig{{CRIConfig: &tt.cfg}}, tt.entries, tt.expected, entryCheckFNs{metrics: func(reg *prometheus.Registry) error {
				return testutil.GatherAndCompare(reg, strings.NewReader(expectedMetrics))
			}})
		})
	}
}

func TestCRIStageMaxPartialLinesExceeded(t *testing.T) {
	cfg := CRIConfig{MaxPartialLines: 3}
	cfgs := []StageConfig{{CRIConfig: &cfg}}

	newEntries := func() []Entry {
		entries := []Entry{
			newEntry(map[string]any{}, model.LabelSet{"label1": "val1", "label2": "val2"}, tagFTime1Str+" stdout P partial line 1 ", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val1"}, tagFTime1Str+" stdout P partial line 2 ", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val1", "label2": "val2"}, tagFTime1Str+" stdout P partial line 3 ", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val3"}, tagFTime1Str+" stdout P partial line 4 ", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val4"}, tagFTime1Str+" stdout P partial line 5 ", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val1", "label2": "val2"}, tagFTime2Str+" stdout F log finished", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val3"}, tagFTime2Str+" stdout F another full log", time.Now()),
			newEntry(map[string]any{}, model.LabelSet{"label1": "val4"}, tagFTime2Str+" stdout F yet an another full log", time.Now()),
		}
		return entries
	}

	expectedMetrics := `
# HELP loki_process_cri_lines_truncated_total A count of lines that were truncated due to the max_partial_line_size limit
# TYPE loki_process_cri_lines_truncated_total counter
loki_process_cri_lines_truncated_total 0
# HELP loki_process_cri_partial_lines_flushed_total A count of partial lines that were flushed prematurely due to the max_partial_lines limit being exceeded or shutdown
# TYPE loki_process_cri_partial_lines_flushed_total counter
loki_process_cri_partial_lines_flushed_total 2
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="cri_stage_flush"} 0
`

	expected := []Entry{
		newEntry(
			map[string]any{"label1": "val1", "label2": "val2", "flags": "P", "stream": "stdout", "content": "partial line 3 ", "time": tagFTime1Str},
			model.LabelSet{"label1": "val1", "label2": "val2", "stream": "stdout"},
			"partial line 1 partial line 3 ",
			tagFTime1,
		),
		newEntry(
			map[string]any{"label1": "val1", "flags": "P", "stream": "stdout", "content": "partial line 2 ", "time": tagFTime1Str},
			model.LabelSet{"label1": "val1", "stream": "stdout"},
			"partial line 2 ",
			tagFTime1,
		),
		newEntry(
			map[string]any{"label1": "val1", "label2": "val2", "flags": "F", "stream": "stdout", "content": "log finished", "time": tagFTime2Str},
			model.LabelSet{"label1": "val1", "label2": "val2", "stream": "stdout"},
			"log finished",
			tagFTime2,
		),
		newEntry(
			map[string]any{"label1": "val3", "flags": "F", "stream": "stdout", "content": "another full log", "time": tagFTime2Str},
			model.LabelSet{"label1": "val3", "stream": "stdout"},
			"partial line 4 another full log",
			tagFTime2,
		),
		newEntry(
			map[string]any{"label1": "val4", "flags": "F", "stream": "stdout", "content": "yet an another full log", "time": tagFTime2Str},
			model.LabelSet{"label1": "val4", "stream": "stdout"},
			"partial line 5 yet an another full log",
			tagFTime2,
		),
	}

	registry := prometheus.NewRegistry()
	var collected []Entry
	next := func(_ context.Context, entries []Entry) error {
		collected = append(collected, entries...)
		return nil
	}

	p, err := newPipeline(logging.NewSlogNop(), registry, featuregate.StabilityGenerallyAvailable, cfgs, next)
	require.NoError(t, err)

	// One entry per call, matching how Pipeline.Start feeds entries off the
	// channel one at a time.
	for _, e := range newEntries() {
		require.NoError(t, p.process(context.Background(), []Entry{e}))
	}
	p.stop(t.Context())

	assertEntriesUnordered(t, expected, collected, entryCheckFNs{})
	require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(expectedMetrics)))
}

func TestCRIStageNoContentLost(t *testing.T) {
	const maxPartialLines = 4

	var (
		batch   []Entry
		want    []string
		content = func(s int, suffix string) string { return fmt.Sprintf("s%d-%s ", s, suffix) }
	)

	add := func(stream int, flag, line string) {
		want = append(want, line)
		ts := tagFTime1Str
		if flag == "F" {
			ts = tagFTime2Str
		}
		batch = append(batch, newEntry(
			map[string]any{},
			model.LabelSet{"s": model.LabelValue(fmt.Sprintf("%d", stream))},
			fmt.Sprintf("%s stdout %s %s", ts, flag, line),
			time.Now(),
		))
	}

	// Every stream gets three partial lines. Even streams are completed in this
	// batch, odd streams are left open and outnumber maxPartialLines.
	for s := range 10 {
		for p := range 3 {
			add(s, "P", content(s, fmt.Sprintf("p%d", p)))
		}
		if s%2 == 0 {
			add(s, "F", content(s, "end"))
		}
	}

	var got []string
	next := func(_ context.Context, out []Entry) error {
		for _, e := range out {
			got = append(got, e.Line)
		}
		return nil
	}

	cfg := CRIConfig{MaxPartialLines: maxPartialLines}
	p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(),
		featuregate.StabilityGenerallyAvailable, []StageConfig{{CRIConfig: &cfg}}, next)
	require.NoError(t, err)

	require.NoError(t, p.process(context.Background(), batch))

	// A second batch of partial lines that nothing completes, so only stop can
	// release them.
	batch = nil
	for s := 10; s < 12; s++ {
		add(s, "P", content(s, "p0"))
	}
	require.NoError(t, p.process(context.Background(), batch))

	p.stop(t.Context())

	all := strings.Join(got, "")
	for _, line := range want {
		require.Equal(t, 1, strings.Count(all, line), "%q must appear exactly once", line)
	}

	var wantLen int
	for _, line := range want {
		wantLen += len(line)
	}
	require.Equal(t, wantLen, len(all), "the output must not gain or lose content")
}

// TestCRIStageFlushOnShutdown verifies that buffered entries are flushed when
// stop is called, and counted as dropped when the flush fails.
func TestCRIStageFlushOnShutdown(t *testing.T) {
	type testCase struct {
		name            string
		nextErr         error
		expected        []Entry
		expectedMetrics string
	}
	var (
		partialTimeStr = "2019-05-07T18:57:50.904275087+00:00"
		partialTime, _ = time.Parse(time.RFC3339Nano, partialTimeStr)
	)

	tests := []testCase{
		{
			name: "flushes held partial lines",
			expected: []Entry{
				newEntry(
					map[string]any{"foo": "bar", "flags": "P", "stream": "stdout", "content": "partial line ", "time": partialTimeStr},
					model.LabelSet{"foo": "bar", "stream": "stdout"},
					"partial line ",
					partialTime,
				),
			},
			expectedMetrics: `
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="cri_stage_flush"} 0
`,
		},
		{
			name:    "records dropped lines when flush fails",
			nextErr: context.DeadlineExceeded,
			expectedMetrics: `
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="cri_stage_flush"} 1
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var collected []Entry
			next := func(_ context.Context, entries []Entry) error {
				if tt.nextErr != nil {
					return tt.nextErr
				}
				collected = append(collected, entries...)
				return nil
			}

			registry := prometheus.NewRegistry()
			p, err := newPipeline(logging.NewSlogNop(), registry, featuregate.StabilityGenerallyAvailable, []StageConfig{{CRIConfig: &defaultCRIConfig}}, next)
			require.NoError(t, err)

			require.NoError(t, p.process(context.Background(), []Entry{
				newEntry(map[string]any{}, model.LabelSet{"foo": "bar"}, partialTimeStr+" stdout P partial line ", time.Now()),
			}))
			require.Empty(t, collected)

			p.stop(t.Context())

			assertEntriesUnordered(t, tt.expected, collected, entryCheckFNs{})
			require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(tt.expectedMetrics), "loki_process_dropped_lines_total"))
		})
	}
}

func TestCRIStageRollback(t *testing.T) {
	type testCase struct {
		name string
		cfg  CRIConfig
		// before is processed before the failing call and is not retried.
		before []Entry
		// entries fails once and is then retried.
		entries         func() []Entry
		expected        []Entry
		expectedDropped int
	}

	tests := []testCase{
		{
			name: "restores a partial line the failed call appended to",
			cfg:  defaultCRIConfig,
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout P before ", time.Now()),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout P appended ", time.Now()),
					newEntry(map[string]any{}, model.LabelSet{"name": "forwarded"}, tagFTime1Str+" stdout F forwarded", time.Now()),
				}
			},
			expected: []Entry{
				newEntry(
					map[string]any{"name": "held", "flags": "P", "stream": "stdout", "content": "appended ", "time": tagFTime1Str},
					model.LabelSet{"name": "held", "stream": "stdout"},
					"before appended ",
					tagFTime1,
				),
				newEntry(
					map[string]any{"name": "forwarded", "flags": "F", "stream": "stdout", "content": "forwarded", "time": tagFTime1Str},
					model.LabelSet{"name": "forwarded", "stream": "stdout"},
					"forwarded",
					tagFTime1,
				),
			},
		},
		{
			name: "restores a partial line the failed call completed",
			cfg:  defaultCRIConfig,
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout P before ", time.Now()),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout F full", time.Now()),
				}
			},
			expected: []Entry{
				newEntry(
					map[string]any{"name": "held", "flags": "F", "stream": "stdout", "content": "full", "time": tagFTime1Str},
					model.LabelSet{"name": "held", "stream": "stdout"},
					"before full",
					tagFTime1,
				),
			},
		},
		{
			name: "removes a partial line the failed call started",
			cfg:  defaultCRIConfig,
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"name": "new"}, tagFTime1Str+" stdout P started ", time.Now()),
					newEntry(map[string]any{}, model.LabelSet{"name": "forwarded"}, tagFTime1Str+" stdout F forwarded", time.Now()),
				}
			},
			expected: []Entry{
				newEntry(
					map[string]any{"name": "new", "flags": "P", "stream": "stdout", "content": "started ", "time": tagFTime1Str},
					model.LabelSet{"name": "new", "stream": "stdout"},
					"started ",
					tagFTime1,
				),
				newEntry(
					map[string]any{"name": "forwarded", "flags": "F", "stream": "stdout", "content": "forwarded", "time": tagFTime1Str},
					model.LabelSet{"name": "forwarded", "stream": "stdout"},
					"forwarded",
					tagFTime1,
				),
			},
		},
		{
			name: "drops partial lines the failed call flushed",
			cfg:  CRIConfig{MaxPartialLines: 2},
			before: []Entry{
				newEntry(map[string]any{}, model.LabelSet{"name": "flushed"}, tagFTime1Str+" stdout P flushed ", time.Now()),
			},
			entries: func() []Entry {
				return []Entry{
					newEntry(map[string]any{}, model.LabelSet{"name": "trigger"}, tagFTime1Str+" stdout P trigger ", time.Now()),
				}
			},
			expected: []Entry{
				newEntry(
					map[string]any{"name": "trigger", "flags": "P", "stream": "stdout", "content": "trigger ", "time": tagFTime1Str},
					model.LabelSet{"name": "trigger", "stream": "stdout"},
					"trigger ",
					tagFTime1,
				),
			},
			expectedDropped: 1,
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

			registry := prometheus.NewRegistry()
			p, err := newPipeline(logging.NewSlogNop(), registry, featuregate.StabilityGenerallyAvailable, []StageConfig{{CRIConfig: &tt.cfg}}, next)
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
			expectedMetrics := fmt.Sprintf(`
# HELP loki_process_dropped_lines_total A count of all log lines dropped as a result of a pipeline stage
# TYPE loki_process_dropped_lines_total counter
loki_process_dropped_lines_total{reason="cri_stage_flush"} %d
`, tt.expectedDropped)
			require.NoError(t, testutil.GatherAndCompare(registry, strings.NewReader(expectedMetrics), "loki_process_dropped_lines_total"))
		})
	}

	t.Run("a concurrent flush skips partial lines of a call in progress", func(t *testing.T) {
		t.Parallel()

		var (
			mu        sync.Mutex
			collected []Entry

			failingCallBlocked = make(chan struct{})
			releaseFailingCall = make(chan struct{})
		)
		next := func(_ context.Context, entries []Entry) error {
			// Only the failing call forwards this line. It blocks until the
			// flushing call is done, then fails.
			if slices.ContainsFunc(entries, func(e Entry) bool { return e.Line == "full line" }) {
				close(failingCallBlocked)
				<-releaseFailingCall
				return context.Canceled
			}

			mu.Lock()
			defer mu.Unlock()
			collected = append(collected, entries...)
			return nil
		}

		p, err := newPipeline(logging.NewSlogNop(), prometheus.NewRegistry(), featuregate.StabilityGenerallyAvailable, []StageConfig{{CRIConfig: &CRIConfig{MaxPartialLines: 2}}}, next)
		require.NoError(t, err)

		// An earlier call leaves a partial line held for the held stream.
		require.NoError(t, p.process(context.Background(), []Entry{
			newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout P before ", time.Now()),
		}))

		// The failing call appends to the held stream, so it holds "before appended ",
		// and blocks in next with a full line from another stream.
		failingErr := make(chan error, 1)
		go func() {
			failingErr <- p.process(context.Background(), []Entry{
				newEntry(map[string]any{}, model.LabelSet{"name": "held"}, tagFTime1Str+" stdout P appended ", time.Now()),
				newEntry(map[string]any{}, model.LabelSet{"name": "full"}, tagFTime1Str+" stdout F full line", time.Now()),
			})
		}()
		<-failingCallBlocked

		// The flushing call reaches max_partial_lines. The held stream is changed
		// by the failing call, so only "trigger " is flushed.
		require.NoError(t, p.process(context.Background(), []Entry{
			newEntry(map[string]any{}, model.LabelSet{"name": "trigger"}, tagFTime1Str+" stdout P trigger ", time.Now()),
		}))

		// The failing call fails and rolls back the held stream to "before ".
		close(releaseFailingCall)
		require.Error(t, <-failingErr)

		p.stop(t.Context())

		mu.Lock()
		defer mu.Unlock()
		expected := []Entry{
			newEntry(
				map[string]any{"name": "held", "flags": "P", "stream": "stdout", "content": "before ", "time": tagFTime1Str},
				model.LabelSet{"name": "held", "stream": "stdout"},
				"before ",
				tagFTime1,
			),
			newEntry(
				map[string]any{"name": "trigger", "flags": "P", "stream": "stdout", "content": "trigger ", "time": tagFTime1Str},
				model.LabelSet{"name": "trigger", "stream": "stdout"},
				"trigger ",
				tagFTime1,
			),
		}
		assertEntriesUnordered(t, expected, collected, entryCheckFNs{})
	})
}

func BenchmarkCRIStage(b *testing.B) {
	b.Run("single stream", func(b *testing.B) {
		batch := loki.NewBatch()
		batch.Add(loki.NewStream(model.LabelSet{}, push.Entry{
			Timestamp: time.Now(),
			Line:      "2019-01-01T01:00:00.000000001Z stderr F my cool message yay\n test",
		}))
		runPipelineBenchmark(b, []StageConfig{{CRIConfig: &defaultCRIConfig}}, []loki.Batch{batch})
	})

	b.Run("multiple streams", func(b *testing.B) {
		const (
			numBatches      = 10
			entriesPerBatch = 50
			partialPerGroup = 4
		)

		batches := make([]loki.Batch, numBatches)
		for i := range batches {
			labels := model.LabelSet{"worker": model.LabelValue(fmt.Sprintf("%d", i))}

			entries := make([]push.Entry, 0, entriesPerBatch)
			for len(entries) < entriesPerBatch {
				for p := range partialPerGroup {
					entries = append(entries, push.Entry{
						Timestamp: time.Now(),
						Line:      fmt.Sprintf("2019-01-01T01:00:00.000000001Z stdout P part %d ", p),
					})
				}
				entries = append(entries, push.Entry{
					Timestamp: time.Now(),
					Line:      "2019-01-01T01:00:00.000000001Z stdout F end of line",
				})
			}

			batch := loki.NewBatch()
			batch.Add(loki.NewStream(labels, entries...))
			batches[i] = batch
		}

		runPipelineBenchmark(b, []StageConfig{{CRIConfig: &defaultCRIConfig}}, batches)
	})

	b.Run("flush pressure", func(b *testing.B) {
		const (
			numWorkers        = 10
			streamsPerWorker  = 5
			partialsPerStream = 3
			maxPartialLines   = 8
		)

		batches := make([]loki.Batch, numWorkers)
		for w := range batches {
			batch := loki.NewBatch()
			for s := range streamsPerWorker {
				labels := model.LabelSet{
					"worker": model.LabelValue(fmt.Sprintf("%d", w)),
					"stream": model.LabelValue(fmt.Sprintf("%d", s)),
				}

				for i := range partialsPerStream {
					flag, content := "P", fmt.Sprintf("partial %d ", i)
					if i == partialsPerStream-1 {
						flag, content = "F", "final line"
					}
					batch.AddEntry(labels, 0, push.Entry{
						Timestamp: time.Now(),
						Line:      fmt.Sprintf("2019-01-01T01:00:00.000000001Z stdout %s %s", flag, content),
					})
				}
			}
			batches[w] = batch
		}

		runPipelineBenchmark(b, []StageConfig{{CRIConfig: &CRIConfig{MaxPartialLines: maxPartialLines}}}, batches)
	})
}
