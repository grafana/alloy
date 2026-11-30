package buffer

import (
	"context"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
)

func TestReplay(t *testing.T) {
	now := time.Now()
	withLookback := func(name string, lookback time.Duration) PartitionArguments {
		p := testPartition(name)
		p.Lookback = lookback
		return p
	}

	tests := []struct {
		name       string
		partitions []PartitionArguments
		entries    []loki.Entry
		selector   string
		// want lists replayed entries as partition/line.
		want []string
	}{
		{
			name:       "replays matching entries in the lookback window, oldest first",
			partitions: []PartitionArguments{withLookback("p", 15*time.Minute)},
			entries: []loki.Entry{
				testLogEntry("p", "a", now.Add(-20*time.Minute), "too old"),
				testLogEntry("p", "a", now.Add(-10*time.Minute), "a1"),
				testLogEntry("p", "b", now.Add(-5*time.Minute), "other app"),
				testLogEntry("p", "a", now.Add(-time.Minute), "a2"),
				testLogEntry("p", "a", now.Add(time.Minute), "after handoff"),
			},
			selector: `{app="a"}`,
			want:     []string{"p/a1", "p/a2"},
		},
		{
			name:       "applies line filters",
			partitions: []PartitionArguments{withLookback("p", 15*time.Minute)},
			entries: []loki.Entry{
				testLogEntry("p", "a", now.Add(-2*time.Minute), "level=error msg=x"),
				testLogEntry("p", "a", now.Add(-time.Minute), "level=info msg=y"),
			},
			selector: `{app="a"} |= "level=error"`,
			want:     []string{"p/level=error msg=x"},
		},
		{
			name:       "uses the lookback of each partition",
			partitions: []PartitionArguments{withLookback("p1", 5*time.Minute), withLookback("p2", 15*time.Minute)},
			entries: []loki.Entry{
				testLogEntry("p1", "a", now.Add(-10*time.Minute), "p1 old"),
				testLogEntry("p1", "a", now.Add(-time.Minute), "p1 new"),
				testLogEntry("p2", "a", now.Add(-10*time.Minute), "p2 old"),
			},
			selector: `{app="a"}`,
			want:     []string{"p1/p1 new", "p2/p2 old"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := testArgs(tt.partitions...)
			h := startHarness(t, t.TempDir(), args)
			h.send(t, tt.entries...)
			counts := map[string]int{}
			for _, e := range tt.entries {
				counts[string(e.Labels[DefaultPartitionLabel])]++
			}
			for p, n := range counts {
				h.waitCaptured(t, p, n)
			}

			args.Activations = []ActivationArguments{testActivation(t, tt.selector, now, now.Add(time.Hour))}
			h.update(t, args)
			h.waitReplayed(t)

			require.Equal(t, tt.want, replayedFrom(t, h.out.Entries()))
		})
	}
}

func TestReplaySkipsEntriesReplayedBefore(t *testing.T) {
	now := time.Now()
	args := testArgs(testPartition("p"))
	h := startHarness(t, t.TempDir(), args)
	h.send(t,
		testLogEntryWithLabels("p", model.LabelSet{"app": "a", "env": "prod"}, now.Add(-5*time.Minute), "prod"),
		testLogEntryWithLabels("p", model.LabelSet{"app": "a", "env": "dev"}, now.Add(-5*time.Minute), "dev"),
	)
	h.waitCaptured(t, "p", 2)

	args.Activations = []ActivationArguments{testActivation(t, `{app="a", env="prod"}`, now, now.Add(time.Hour))}
	h.update(t, args)
	h.waitReplayed(t)
	require.Equal(t, []string{"prod"}, h.replayedLines())

	// A broader activation only replays what the first one didn't.
	args.Activations = append(args.Activations, testActivation(t, `{app="a"}`, now, now.Add(time.Hour)))
	h.update(t, args)
	h.waitReplayed(t)
	require.Equal(t, []string{"prod", "dev"}, h.replayedLines())
	require.Equal(t, 1.0, testutil.ToFloat64(h.component(t).metrics.skippedEntries.WithLabelValues("p")))
}

func TestReplayProgress(t *testing.T) {
	tests := []struct {
		name       string
		startAt    int
		maxBytes   int64
		want       []string
		wantStatus string
		wantRecord int
	}{
		{
			name:       "resumes after the last replayed record",
			startAt:    2,
			maxBytes:   1 << 20,
			want:       []string{"r2"},
			wantStatus: statusDone,
		},
		{
			name: "stops at replay_max_bytes",
			// Each entry is two bytes of line plus 12 bytes of timestamp.
			maxBytes:   28,
			want:       []string{"r0", "r1"},
			wantStatus: statusCapped,
			wantRecord: 2,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			cfg := testPartition("p")
			p := newTestPartition(t, cfg)
			for _, line := range []string{"r0", "r1", "r2"} {
				writeEntries(t, p, entryAt(now.Add(-time.Minute), line))
			}

			c, out := newTestComponent(t, p)
			c.replayMaxBytes.Store(tt.maxBytes)
			answerFlushRequests(t, c)

			_, err := c.store.apply(now, []ActivationArguments{testActivation(t, `{app="test"}`, now, now.Add(time.Hour))}, []PartitionArguments{cfg})
			require.NoError(t, err)
			key := c.store.pending()[0]

			r, _ := c.store.replay(key)
			cut, err := p.snapshot()
			require.NoError(t, err)
			r.Partitions["p"].Cut = cut
			r.Partitions["p"].Record = tt.startAt
			require.NoError(t, c.store.update(key, r, false))

			require.NoError(t, c.replay(t.Context(), key))

			require.Eventually(t, func() bool { return len(out.Entries()) == len(tt.want) }, waitTimeout, 10*time.Millisecond)
			require.Equal(t, tt.want, sortedLines(out.Entries()))

			r, _ = c.store.replay(key)
			require.Equal(t, tt.wantStatus, r.Status)
			if tt.wantStatus == statusCapped {
				require.Equal(t, tt.wantRecord, r.Partitions["p"].Record)
			}
		})
	}
}

// answerFlushRequests stands in for the writer of a component that isn't
// running.
func answerFlushRequests(t *testing.T, c *Component) {
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		for {
			select {
			case done := <-c.flushRequests:
				close(done)
			case <-ctx.Done():
				return
			}
		}
	}()
}

// replayedFrom returns the partition/line of each replayed entry. It checks
// that the partition label was removed.
func replayedFrom(t *testing.T, entries []loki.Entry) []string {
	t.Helper()
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		require.NotContains(t, e.Labels, model.LabelName(DefaultPartitionLabel))
		var partition string
		for _, m := range e.StructuredMetadata {
			if m.Name == ReplayedMetadataName {
				partition = m.Value
			}
		}
		out = append(out, partition+"/"+e.Line)
	}
	return out
}
