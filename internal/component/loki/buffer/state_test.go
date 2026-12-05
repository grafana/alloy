package buffer

import (
	"maps"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
)

func TestStateGenerations(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	from := t0.Add(-time.Minute)
	active := func(until time.Duration) []ActivationArguments {
		return []ActivationArguments{testActivation(t, `{app="a"}`, from, t0.Add(until))}
	}

	type step struct {
		at      time.Duration
		acts    []ActivationArguments
		restart bool

		wantAdded      bool
		wantGeneration int
		wantOpen       bool
	}
	tests := []struct {
		name  string
		steps []step
	}{
		{
			name: "extending until is a renewal",
			steps: []step{
				{at: 0, acts: active(time.Hour), wantAdded: true, wantGeneration: 1, wantOpen: true},
				{at: time.Minute, acts: active(2 * time.Hour), wantGeneration: 1, wantOpen: true},
			},
		},
		{
			name: "restart with the identity still active doesn't start a generation",
			steps: []step{
				{at: 0, acts: active(time.Hour), wantAdded: true, wantGeneration: 1, wantOpen: true},
				{at: time.Minute, acts: active(time.Hour), restart: true, wantGeneration: 1, wantOpen: true},
			},
		},
		{
			name: "missing from the config and back starts a generation",
			steps: []step{
				{at: 0, acts: active(time.Hour), wantAdded: true, wantGeneration: 1, wantOpen: true},
				{at: time.Minute, acts: nil, wantGeneration: 1},
				{at: 2 * time.Minute, acts: active(time.Hour), wantAdded: true, wantGeneration: 2, wantOpen: true},
			},
		},
		{
			name: "until in the past closes the generation",
			steps: []step{
				{at: 0, acts: active(time.Hour), wantAdded: true, wantGeneration: 1, wantOpen: true},
				{at: 2 * time.Hour, acts: active(time.Hour), wantGeneration: 1},
				{at: 3 * time.Hour, acts: active(4 * time.Hour), wantAdded: true, wantGeneration: 2, wantOpen: true},
			},
		},
		{
			name: "extending until after it passed starts a generation",
			steps: []step{
				{at: 0, acts: active(time.Hour), wantAdded: true, wantGeneration: 1, wantOpen: true},
				{at: 2 * time.Hour, acts: active(4 * time.Hour), wantAdded: true, wantGeneration: 2, wantOpen: true},
			},
		},
		{
			name: "first seen after until doesn't replay",
			steps: []step{
				{at: 2 * time.Hour, acts: active(time.Hour), wantGeneration: 0},
			},
		},
	}

	partitions := []PartitionArguments{{Name: "p", Lookback: 15 * time.Minute}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), stateFileName)
			s := newStateStore(path)
			key := identityKey(active(0)[0])

			for i, st := range tt.steps {
				if st.restart {
					var err error
					s, err = loadState(path)
					require.NoError(t, err)
				}

				now := t0.Add(st.at)
				added, err := s.apply(now, st.acts, partitions, nil)
				require.NoError(t, err)
				require.Equal(t, st.wantAdded, added, "step %d", i)

				id := s.data.Identities[key]
				require.NotNil(t, id, "step %d", i)
				require.Equal(t, st.wantGeneration, id.Generation, "step %d", i)
				require.Equal(t, st.wantOpen, id.Open, "step %d", i)

				if st.wantAdded {
					r, ok := s.replay(replayKey(key, st.wantGeneration))
					require.True(t, ok, "step %d", i)
					require.Equal(t, now, r.Handoff)
					require.Equal(t, statusPending, r.Status)
					require.Equal(t, &partitionProgress{Lookback: 15 * time.Minute, Cut: -1}, r.Partitions["p"])
				}
			}
		})
	}
}

func TestStateLoadKeepsProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), stateFileName)
	now := time.Now()

	s := newStateStore(path)
	s.createPartitionMeta("p", partitionMeta{CreatedAt: now.Add(-time.Hour).UTC()})
	act := testActivation(t, `{app="a"}`, now, now.Add(time.Hour))
	act.ID = "act-1"
	_, err := s.apply(now, []ActivationArguments{act}, []PartitionArguments{{Name: "p", Lookback: time.Minute}}, nil)
	require.NoError(t, err)

	key := s.pending()[0]
	r, _ := s.replay(key)
	r.Partitions["p"].Cut = 3
	r.Partitions["p"].Segment = 2
	r.Partitions["p"].Record = 7
	r.Partitions["p"].ReplayedEntries = 5
	r.Partitions["p"].CoverageStart = now.Add(-time.Minute).UTC()
	r.ReplayedBytes = 42

	// The forwarder counts while the replay runs. Storing the replay's copy
	// keeps those counts.
	s.addForwarded("act-1", "p", 3)
	s.addForwardLost("act-1", "p", reasonSpoolFull, 2)
	require.NoError(t, s.update(key, r, false))
	s.noteUncleanRestart()
	require.NoError(t, s.saveIfDirty())

	loaded, err := loadState(path)
	require.NoError(t, err)
	got, ok := loaded.replay(key)
	require.True(t, ok)
	require.Equal(t, r.Partitions, got.Partitions)
	require.Equal(t, int64(42), got.ReplayedBytes)
	require.Equal(t, map[string]*forwardStats{"p": {Entries: 3, Lost: map[string]int64{reasonSpoolFull: 2}}}, got.Forward)
	require.True(t, got.selector.Matches(model.LabelSet{"app": "a"}, "line"))
	require.Equal(t, int64(1), loaded.data.UncleanRestarts)
	meta, ok := loaded.partitionMeta("p")
	require.True(t, ok)
	require.Equal(t, now.Add(-time.Hour).UTC(), meta.CreatedAt)
	require.Equal(t, int64(1), meta.Incarnation)
	require.Equal(t, int64(1), got.Partitions["p"].Incarnation, "the replay records the incarnation at the handoff")

	// Forwarded entries are still counted under the id after a restart.
	loaded.addForwarded("act-1", "p", 1)
	got, _ = loaded.replay(key)
	require.Equal(t, int64(4), got.Forward["p"].Entries)
}

func TestStateActivationOptions(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	partitions := []PartitionArguments{{Name: "a", Lookback: 15 * time.Minute}, {Name: "b", Lookback: 15 * time.Minute}}

	tests := []struct {
		name           string
		from           time.Time
		partitions     []string
		wantPartitions []string
		wantStart      time.Time
	}{
		{
			name:           "window starts the lookback before from",
			from:           t0.Add(-10 * time.Minute),
			wantPartitions: []string{"a", "b"},
			wantStart:      t0.Add(-25 * time.Minute),
		},
		{
			name:           "window starts the lookback before the handoff when from is later",
			from:           t0.Add(time.Minute),
			wantPartitions: []string{"a", "b"},
			wantStart:      t0.Add(-15 * time.Minute),
		},
		{
			name:           "only replays the named partitions",
			from:           t0,
			partitions:     []string{"b"},
			wantPartitions: []string{"b"},
			wantStart:      t0.Add(-15 * time.Minute),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStateStore(filepath.Join(t.TempDir(), stateFileName))
			act := testActivation(t, `{app="a"}`, tt.from, t0.Add(time.Hour))
			act.Partitions = tt.partitions
			_, err := s.apply(t0, []ActivationArguments{act}, partitions, nil)
			require.NoError(t, err)

			r, _ := s.replay(s.pending()[0])
			require.ElementsMatch(t, tt.wantPartitions, slices.Collect(maps.Keys(r.Partitions)))
			for _, prog := range r.Partitions {
				require.Equal(t, tt.wantStart, r.windowStart(prog))
			}
		})
	}
}

func TestStateReports(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	partitions := []PartitionArguments{{Name: "p", Lookback: 15 * time.Minute}}
	act := testActivation(t, `{app="a"}`, t0, t0.Add(48*time.Hour))
	act.ID = "act-1"

	s := newStateStore(filepath.Join(t.TempDir(), stateFileName))
	_, err := s.apply(t0, []ActivationArguments{act}, partitions, nil)
	require.NoError(t, err)
	finish := func(entries int64, coverage time.Time) {
		key := s.latest["act-1"]
		r, _ := s.replay(key)
		r.Partitions["p"].ReplayedEntries = entries
		r.Partitions["p"].CoverageStart = coverage
		r.Status = statusDone
		require.NoError(t, s.update(key, r, false))
	}
	finish(5, t0.Add(-15*time.Minute))
	s.addForwarded("act-1", "p", 2)

	// The activation leaves the config and comes back, starting a second
	// generation whose counts add up with the first's.
	_, err = s.apply(t0.Add(time.Minute), nil, partitions, nil)
	require.NoError(t, err)
	_, err = s.apply(t0.Add(2*time.Minute), []ActivationArguments{act}, partitions, nil)
	require.NoError(t, err)

	reports, _ := s.reports(t0.Add(2 * time.Minute))
	require.Len(t, reports, 1)
	require.False(t, reports[0].done, "the second generation is still replaying")
	require.Equal(t, &partitionReport{replayed: 5, forwarded: 2, lost: map[string]int64{}}, reports[0].partitions["p"])

	finish(1, t0.Add(-10*time.Minute))
	reports, _ = s.reports(t0.Add(2 * time.Minute))
	require.True(t, reports[0].done)
	require.Equal(t, &partitionReport{replayed: 6, forwarded: 2, lost: map[string]int64{}, coverage: t0.Add(-10 * time.Minute)}, reports[0].partitions["p"])

	// Replays older than stateRetention are forgotten, but their counts stay.
	// The open generation is kept, so forwarding is still counted.
	later := t0.Add(stateRetention + time.Hour)
	_, err = s.apply(later, []ActivationArguments{act}, partitions, nil)
	require.NoError(t, err)
	require.Len(t, s.data.Replays, 1)
	s.addForwarded("act-1", "p", 1)
	reports, _ = s.reports(later)
	require.Equal(t, int64(6), reports[0].partitions["p"].replayed)
	require.Equal(t, int64(3), reports[0].partitions["p"].forwarded)

	// After it leaves the config, it is shown for seriesGrace.
	removedAt := later.Add(time.Minute)
	_, err = s.apply(removedAt, nil, partitions, nil)
	require.NoError(t, err)
	reports, _ = s.reports(removedAt.Add(seriesGrace - time.Second))
	require.Len(t, reports, 1)
	require.Equal(t, int64(3), reports[0].partitions["p"].forwarded)
	reports, _ = s.reports(removedAt.Add(seriesGrace))
	require.Empty(t, reports)

	// Once it isn't shown anymore, its counts are dropped too.
	_, err = s.apply(removedAt.Add(seriesGrace+stateRetention), nil, partitions, nil)
	require.NoError(t, err)
	require.Empty(t, s.data.Replays)
	require.Empty(t, s.data.Archived)
}

func testActivation(t *testing.T, selector string, from, until time.Time) ActivationArguments {
	t.Helper()
	return ActivationArguments{Selector: testSelector(t, selector), From: from, Until: until}
}
