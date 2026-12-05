package buffer

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestActivationCollector(t *testing.T) {
	now := time.Now()
	coverage := now.Add(-10 * time.Minute).Truncate(time.Second)

	s := newStateStore(filepath.Join(t.TempDir(), stateFileName))
	act := testActivation(t, `{app="a"}`, now, now.Add(time.Hour))
	act.ID = "act-1"
	_, err := s.apply(now, []ActivationArguments{act}, []PartitionArguments{{Name: "p", Lookback: 15 * time.Minute}}, nil)
	require.NoError(t, err)

	key := s.pending()[0]
	r, _ := s.replay(key)
	r.Partitions["p"].ReplayedEntries = 4
	r.Partitions["p"].CoverageStart = coverage
	r.Partitions["p"].Lost = map[string]int64{reasonReplayMaxBytes: 2}
	r.Status = statusCapped
	require.NoError(t, s.update(key, r, false))
	s.addForwarded("act-1", "p", 3)
	s.addForwardLost("act-1", "p", reasonSpoolFull, 1)
	s.noteUncleanRestart()

	reg := prometheus.NewRegistry()
	registerActivationCollector(reg, s)

	want := fmt.Sprintf(`
# HELP loki_buffer_activation_coverage_start_timestamp_seconds Earliest time from which a partition held everything it captured when an activation's replay read it, never earlier than the start of the replay window.
# TYPE loki_buffer_activation_coverage_start_timestamp_seconds gauge
loki_buffer_activation_coverage_start_timestamp_seconds{activation="act-1",partition="p"} %d
# HELP loki_buffer_activation_forwarded_entries_total Number of entries of a partition forwarded for an activation.
# TYPE loki_buffer_activation_forwarded_entries_total counter
loki_buffer_activation_forwarded_entries_total{activation="act-1",partition="p"} 3
# HELP loki_buffer_activation_lost_entries_total Number of entries of a partition that match an activation but weren't replayed or forwarded, by reason.
# TYPE loki_buffer_activation_lost_entries_total counter
loki_buffer_activation_lost_entries_total{activation="act-1",partition="p",reason="forward_spool_full"} 1
loki_buffer_activation_lost_entries_total{activation="act-1",partition="p",reason="replay_max_bytes"} 2
# HELP loki_buffer_activation_replay_done 1 once the replay of an activation finished or stopped at replay_max_bytes, 0 before.
# TYPE loki_buffer_activation_replay_done gauge
loki_buffer_activation_replay_done{activation="act-1"} 1
# HELP loki_buffer_activation_replayed_entries_total Number of entries replayed for an activation from a partition.
# TYPE loki_buffer_activation_replayed_entries_total counter
loki_buffer_activation_replayed_entries_total{activation="act-1",partition="p"} 4
# HELP loki_buffer_unclean_restarts_total Number of starts after a run that didn't stop cleanly. Entries not yet written to disk may have been lost then.
# TYPE loki_buffer_unclean_restarts_total counter
loki_buffer_unclean_restarts_total 1
`, coverage.Unix())
	require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(want)))

	// A second component in the same registry takes the collector over.
	other := newStateStore(filepath.Join(t.TempDir(), stateFileName))
	registerActivationCollector(reg, other)
	require.NoError(t, testutil.GatherAndCompare(reg, strings.NewReader(`
# HELP loki_buffer_unclean_restarts_total Number of starts after a run that didn't stop cleanly. Entries not yet written to disk may have been lost then.
# TYPE loki_buffer_unclean_restarts_total counter
loki_buffer_unclean_restarts_total 0
`)))
}
