package buffer

import (
	"path/filepath"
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
	_, err := s.apply(now, []ActivationArguments{testActivation(t, `{app="a"}`, now, now.Add(time.Hour))}, []PartitionArguments{{Name: "p", Lookback: time.Minute}}, nil)
	require.NoError(t, err)

	key := s.pending()[0]
	r, _ := s.replay(key)
	r.Partitions["p"].Cut = 3
	r.Partitions["p"].Segment = 2
	r.Partitions["p"].Record = 7
	r.ReplayedBytes = 42
	require.NoError(t, s.update(key, r, true))

	loaded, err := loadState(path)
	require.NoError(t, err)
	got, ok := loaded.replay(key)
	require.True(t, ok)
	require.Equal(t, r.Partitions, got.Partitions)
	require.Equal(t, int64(42), got.ReplayedBytes)
	require.True(t, got.selector.Matches(model.LabelSet{"app": "a"}, "line"))
}

func testActivation(t *testing.T, selector string, from, until time.Time) ActivationArguments {
	t.Helper()
	return ActivationArguments{Selector: testSelector(t, selector), From: from, Until: until}
}
