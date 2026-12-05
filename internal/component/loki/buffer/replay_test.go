package buffer

import (
	"context"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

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
		// id and only set the id and partitions of the activation.
		id   string
		only []string
		// want lists replayed entries as partition/line.
		want []string
	}{
		{
			name:       "replays matching entries stored before the handoff within the lookback, oldest first",
			partitions: []PartitionArguments{withLookback("p", 15*time.Minute)},
			entries: []loki.Entry{
				testLogEntry("p", "a", now.Add(-20*time.Minute), "too old"),
				testLogEntry("p", "a", now.Add(-10*time.Minute), "a1"),
				testLogEntry("p", "b", now.Add(-5*time.Minute), "other app"),
				testLogEntry("p", "a", now.Add(-time.Minute), "a2"),
				// Stored before the handoff, so it is replayed whatever its
				// timestamp says.
				testLogEntry("p", "a", now.Add(time.Minute), "future timestamp"),
			},
			selector: `{app="a"}`,
			want:     []string{"p/a1", "p/a2", "p/future timestamp"},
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
		{
			name:       "replays only the named partitions and marks entries with the activation id",
			partitions: []PartitionArguments{withLookback("p1", 15*time.Minute), withLookback("p2", 15*time.Minute)},
			entries: []loki.Entry{
				testLogEntry("p1", "a", now.Add(-time.Minute), "p1 line"),
				testLogEntry("p2", "a", now.Add(-time.Minute), "p2 line"),
			},
			selector: `{app="a"}`,
			id:       "act-1",
			only:     []string{"p2"},
			want:     []string{"p2/p2 line"},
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

			act := testActivation(t, tt.selector, now, now.Add(time.Hour))
			act.ID, act.Partitions = tt.id, tt.only
			args.Activations = []ActivationArguments{act}
			h.update(t, args)
			h.waitReplayed(t)

			require.Equal(t, tt.want, replayedFrom(t, h.out.Entries()))
			for _, e := range h.out.Entries() {
				require.Equal(t, tt.id, metadataValue(e, ActivationMetadataName))
			}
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
		name string
		// records lists the lines of each record written to the partition.
		records [][]string
		startAt int
		// startOffset is how many entries of record startAt were sent.
		startOffset int
		maxBytes    int64
		want        []string
		wantStatus  string
		wantRecord  int
		wantLost    int64
	}{
		{
			name:       "resumes after the last replayed record",
			records:    [][]string{{"r0"}, {"r1"}, {"r2"}},
			startAt:    2,
			maxBytes:   1 << 20,
			want:       []string{"r2"},
			wantStatus: statusDone,
		},
		{
			name:        "resumes in the middle of a record after a failed send",
			records:     [][]string{{"r0", "r1", "r2"}},
			startOffset: 2,
			maxBytes:    1 << 20,
			want:        []string{"r2"},
			wantStatus:  statusDone,
		},
		{
			name:    "stops at replay_max_bytes and counts what it didn't send",
			records: [][]string{{"r0"}, {"r1"}, {"r2"}},
			// Each entry is two bytes of line plus 12 bytes of timestamp.
			maxBytes:   28,
			want:       []string{"r0", "r1"},
			wantStatus: statusCapped,
			wantRecord: 2,
			wantLost:   1,
		},
		{
			name:       "stops in the middle of a record",
			records:    [][]string{{"r0", "r1", "r2"}},
			maxBytes:   28,
			want:       []string{"r0", "r1"},
			wantStatus: statusCapped,
			wantLost:   1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			cfg := testPartition("p")
			p := newTestPartition(t, cfg)
			for _, lines := range tt.records {
				entries := make([]testEntry, 0, len(lines))
				for _, line := range lines {
					entries = append(entries, entryAt(now.Add(-time.Minute), line))
				}
				writeEntries(t, p, entries...)
			}

			c, out := newTestComponent(t, p)
			c.replayMaxBytes.Store(tt.maxBytes)

			_, err := c.store.apply(now, []ActivationArguments{testActivation(t, `{app="test"}`, now, now.Add(time.Hour))}, []PartitionArguments{cfg}, nil)
			require.NoError(t, err)
			key := c.store.pending()[0]

			r, _ := c.store.replay(key)
			cut, err := p.snapshot()
			require.NoError(t, err)
			r.Partitions["p"].Cut = cut
			r.Partitions["p"].Record = tt.startAt
			r.Partitions["p"].Offset = tt.startOffset
			require.NoError(t, c.store.update(key, r, false))

			c.replayPending(t.Context())

			require.Eventually(t, func() bool { return len(out.Entries()) == len(tt.want) }, waitTimeout, 10*time.Millisecond)
			require.Equal(t, tt.want, sortedLines(out.Entries()))

			r, _ = c.store.replay(key)
			require.Equal(t, tt.wantStatus, r.Status)
			require.Equal(t, int64(len(tt.want)), r.Partitions["p"].ReplayedEntries)
			require.Equal(t, tt.wantLost, r.Partitions["p"].Lost[reasonReplayMaxBytes])
			if tt.wantStatus != statusCapped {
				return
			}
			require.Equal(t, tt.wantRecord, r.Partitions["p"].Record)

			// Counting again from where the replay stopped counts the same and
			// sends nothing more.
			r.Status = statusPending
			r.Partitions["p"].Lost = nil
			r.Partitions["p"].Counted = false
			require.NoError(t, c.store.update(key, r, false))
			c.replayPending(t.Context())
			r, _ = c.store.replay(key)
			require.Equal(t, statusCapped, r.Status)
			require.Equal(t, tt.wantLost, r.Partitions["p"].Lost[reasonReplayMaxBytes])
			require.Len(t, out.Entries(), len(tt.want))
		})
	}
}

func TestReplayCountingIsThrottled(t *testing.T) {
	now := time.Now()
	cfg := testPartition("p")
	p := newTestPartition(t, cfg)
	// The replay stops at r1, then has a whole segment left to count.
	writeEntries(t, p, entryAt(now.Add(-time.Minute), "r0"), entryAt(now.Add(-time.Minute), "r1"))
	_, err := p.snapshot()
	require.NoError(t, err)
	writeEntries(t, p, entryAt(now.Add(-time.Minute), "r2"))

	c, _ := newTestComponent(t, p)
	c.replayMaxBytes.Store(14)
	// Far fewer bytes per second than the segment holds.
	c.limiter = rate.NewLimiter(1, 4096)

	_, err = c.store.apply(now, []ActivationArguments{testActivation(t, `{app="test"}`, now, now.Add(time.Hour))}, []PartitionArguments{cfg}, func(string) int {
		cut, err := p.snapshot()
		require.NoError(t, err)
		return cut
	})
	require.NoError(t, err)
	key := c.store.pending()[0]

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.NoError(t, c.replay(ctx, key, false))
	require.NoError(t, c.replay(ctx, key, false), "a capped replay only counts when asked to")
	require.Error(t, c.replay(ctx, key, true), "counting waits for the limiter")
	r, _ := c.store.replay(key)
	require.Equal(t, statusPending, r.Status, "still counting")
	require.Nil(t, r.Partitions["p"].Lost)
}

func TestReplayCountingMakesWayForNewReplays(t *testing.T) {
	now := time.Now()
	cfg := testPartition("p")
	p := newTestPartition(t, cfg)
	// The replay of {app="a"} stops at its first entry, then counts three
	// more segments.
	writeEntries(t, p, testEntry{labels: model.LabelSet{"app": "a"}, entry: push.Entry{Timestamp: now.Add(-time.Minute), Line: "a0"}})
	for _, line := range []string{"a1", "a2", "a3"} {
		_, err := p.snapshot()
		require.NoError(t, err)
		writeEntries(t, p, testEntry{labels: model.LabelSet{"app": "a"}, entry: push.Entry{Timestamp: now.Add(-time.Minute), Line: line}})
	}
	writeEntries(t, p, testEntry{labels: model.LabelSet{"app": "b"}, entry: push.Entry{Timestamp: now.Add(-time.Minute), Line: "b0"}})
	cut := func(string) int {
		cut, err := p.snapshot()
		require.NoError(t, err)
		return cut
	}

	c, out := newTestComponent(t, p)
	c.replayMaxBytes.Store(14)
	// Counting a segment takes about a second.
	c.limiter = rate.NewLimiter(32*1024, 32*1024)

	actA := testActivation(t, `{app="a"}`, now, now.Add(time.Hour))
	_, err := c.store.apply(now, []ActivationArguments{actA}, []PartitionArguments{cfg}, cut)
	require.NoError(t, err)
	keyA := c.store.pending()[0]

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.replayPending(t.Context())
	}()
	require.Eventually(t, func() bool { return len(out.Entries()) == 1 }, waitTimeout, 10*time.Millisecond)

	// A new activation is replayed while the first one is still counting.
	actB := testActivation(t, `{app="b"}`, now, now.Add(time.Hour))
	_, err = c.store.apply(now, []ActivationArguments{actA, actB}, []PartitionArguments{cfg}, cut)
	require.NoError(t, err)
	c.addedReplays.Inc()
	require.Eventually(t, func() bool { return len(out.Entries()) == 2 }, waitTimeout, 10*time.Millisecond)
	r, _ := c.store.replay(keyA)
	require.Equal(t, statusPending, r.Status)

	// Then the first one finishes counting from where it paused.
	waitClosed(t, done)
	r, _ = c.store.replay(keyA)
	require.Equal(t, statusCapped, r.Status)
	require.Equal(t, int64(3), r.Partitions["p"].Lost[reasonReplayMaxBytes])
}

func TestReplaySkipsRecreatedPartition(t *testing.T) {
	now := time.Now()
	cfg := testPartition("p")
	p := newTestPartition(t, cfg)
	writeEntries(t, p, entryAt(now.Add(-time.Minute), "line"))
	c, out := newTestComponent(t, p)
	c.store.createPartitionMeta("p", partitionMeta{CreatedAt: now.Add(-time.Hour)})

	_, err := c.store.apply(now, []ActivationArguments{testActivation(t, `{app="test"}`, now, now.Add(time.Hour))}, []PartitionArguments{cfg}, func(string) int {
		cut, err := p.snapshot()
		require.NoError(t, err)
		return cut
	})
	require.NoError(t, err)
	key := c.store.pending()[0]

	// The partition was removed and added again before the replay ran.
	p.setMeta(partitionMeta{CreatedAt: now, Incarnation: 2})
	require.NoError(t, c.replay(t.Context(), key, false))

	require.Empty(t, out.Entries())
	r, _ := c.store.replay(key)
	require.True(t, r.Partitions["p"].Done)
}

func TestReplayCoverage(t *testing.T) {
	now := time.Now()
	const lookback = 15 * time.Minute
	windowStart := now.Add(-lookback)

	tests := []struct {
		name string
		meta partitionMeta
		// prev is when an earlier generation of the activation was handed
		// off, relative to now, and prevCoverage what it covered. Zero means
		// there is none.
		prev, prevCoverage time.Duration
		want               time.Time
	}{
		{
			name: "holds the whole window",
			meta: partitionMeta{CreatedAt: now.Add(-2 * time.Hour)},
			want: windowStart,
		},
		{
			name: "created inside the window",
			meta: partitionMeta{CreatedAt: now.Add(-5 * time.Minute)},
			want: now.Add(-5 * time.Minute),
		},
		{
			name: "evicted inside the window",
			meta: partitionMeta{CreatedAt: now.Add(-2 * time.Hour), EvictedThrough: now.Add(-10 * time.Minute)},
			want: now.Add(-10 * time.Minute),
		},
		{
			name:         "a later generation doesn't count what the earlier one covered",
			meta:         partitionMeta{CreatedAt: now.Add(-2 * time.Hour), EvictedThrough: now.Add(-10 * time.Minute)},
			prev:         -5 * time.Minute,
			prevCoverage: -20 * time.Minute,
			want:         now.Add(-20 * time.Minute),
		},
		{
			name:         "a later generation counts what was removed after the earlier one's handoff",
			meta:         partitionMeta{CreatedAt: now.Add(-2 * time.Hour), EvictedThrough: now.Add(-2 * time.Minute)},
			prev:         -5 * time.Minute,
			prevCoverage: -20 * time.Minute,
			want:         now.Add(-2 * time.Minute),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := testPartition("p")
			cfg.Lookback = lookback
			p := newTestPartition(t, cfg)
			p.setMeta(tt.meta)
			c, _ := newTestComponent(t, p)

			// The partition holds nothing, which doesn't change what it
			// covers.
			cut := func(string) int { return 0 }
			from := now.Add(tt.prev)
			act := testActivation(t, `{app="test"}`, from, now.Add(time.Hour))
			if tt.prev != 0 {
				_, err := c.store.apply(from, []ActivationArguments{act}, []PartitionArguments{cfg}, cut)
				require.NoError(t, err)
				first := c.store.pending()[0]
				r, _ := c.store.replay(first)
				r.Status = statusDone
				r.Partitions["p"].Done = true
				r.Partitions["p"].CoverageStart = now.Add(tt.prevCoverage)
				require.NoError(t, c.store.update(first, r, false))

				// The activation leaves the config and comes back.
				_, err = c.store.apply(from.Add(time.Second), nil, []PartitionArguments{cfg}, cut)
				require.NoError(t, err)
			}
			_, err := c.store.apply(now, []ActivationArguments{act}, []PartitionArguments{cfg}, cut)
			require.NoError(t, err)
			key := c.store.pending()[0]
			require.NoError(t, c.replay(t.Context(), key, false))

			r, _ := c.store.replay(key)
			require.True(t, tt.want.Equal(r.Partitions["p"].CoverageStart), "want %s, got %s", tt.want, r.Partitions["p"].CoverageStart)
		})
	}
}

func TestReplayedBefore(t *testing.T) {
	now := time.Now()
	e := push.Entry{Timestamp: now.Add(-time.Minute), Line: "line"}
	lbls := model.LabelSet{"app": "a"}

	// An earlier replay of incarnation 1 of the partition that stopped at
	// replay_max_bytes after sending the first two entries of record 3 of
	// segment 1.
	earlier := func(incarnation int64) []*replayState {
		return []*replayState{{
			Handoff: now,
			Partitions: map[string]*partitionProgress{
				"p": {Lookback: time.Hour, Cut: 5, Segment: 1, Record: 3, Offset: 2, Capped: true, Incarnation: incarnation},
			},
			selector: testSelector(t, `{app="a"}`),
		}}
	}

	tests := []struct {
		name string
		// recorded is the incarnation the earlier replay recorded, current
		// the partition's.
		recorded, current int64
		seg, rec, idx     int
		want              bool
	}{
		{name: "earlier record", recorded: 1, current: 1, seg: 1, rec: 2, want: true},
		{name: "sent part of the last record", recorded: 1, current: 1, seg: 1, rec: 3, idx: 1, want: true},
		{name: "unsent part of the last record", recorded: 1, current: 1, seg: 1, rec: 3, idx: 2},
		{name: "later segment", recorded: 1, current: 1, seg: 2},
		{name: "partition created again since", recorded: 1, current: 2, seg: 1, rec: 2},
		{name: "progress from before incarnations", current: 2, seg: 1, rec: 2, want: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, replayedBefore(earlier(tt.recorded), "p", tt.current, tt.seg, tt.rec, tt.idx, lbls, e))
		})
	}
}

func metadataValue(e loki.Entry, name string) string {
	for _, m := range e.StructuredMetadata {
		if m.Name == name {
			return m.Value
		}
	}
	return ""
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
