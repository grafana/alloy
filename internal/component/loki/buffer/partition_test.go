package buffer

import (
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/tsdb/wlog"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/runtime/logging"
)

func TestSegmentSizeFor(t *testing.T) {
	tests := []struct {
		maxBytes units.Base2Bytes
		want     int
	}{
		{maxBytes: units.MiB, want: minSegmentSize},
		{maxBytes: 8 * units.MiB, want: int(units.MiB)},
		{maxBytes: 8*units.MiB + 1000, want: int(units.MiB)},
		{maxBytes: units.GiB, want: maxSegmentSize},
	}
	for _, tt := range tests {
		got := segmentSizeFor(tt.maxBytes)
		require.Equal(t, tt.want, got, "max_bytes %s", tt.maxBytes)
		require.Zero(t, got%pageSize)
	}
}

func TestPartitionEvict(t *testing.T) {
	const (
		// Each closed segment holds one record and is padded to 4 pages.
		closed       = 12
		segmentBytes = 4 * pageSize
	)

	tests := []struct {
		name string
		// writeActive also writes to the active segment, after the closed
		// ones.
		writeActive bool
		// ageOf returns how long ago segment i was last written.
		ageOf         func(i int) time.Duration
		wantFirst     int
		wantRemaining int64
	}{
		{
			name:          "max_bytes evicts the oldest segments",
			ageOf:         func(int) time.Duration { return 0 },
			wantFirst:     closed - 8,
			wantRemaining: 8 * segmentBytes,
		},
		{
			name:          "max_age evicts segments last written before it",
			ageOf:         func(i int) time.Duration { return time.Duration(closed-i)*10*time.Minute + 5*time.Minute },
			wantFirst:     closed - 5,
			wantRemaining: 5 * segmentBytes,
		},
		{
			name:          "max_age evicts the active segment too",
			writeActive:   true,
			ageOf:         func(int) time.Duration { return 2 * time.Hour },
			wantFirst:     closed + 1,
			wantRemaining: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			p := newTestPartition(t, PartitionArguments{Name: "p", MaxBytes: units.MiB, MaxAge: time.Hour, Lookback: time.Minute})

			rng := rand.New(rand.NewPCG(1, 2))
			for range closed {
				writeEntries(t, p, entryAt(now, randomLine(rng, 100*1024)))
				_, err := p.snapshot()
				require.NoError(t, err)
			}
			if tt.writeActive {
				writeEntries(t, p, entryAt(now, "active"))
			}

			segs, err := p.segments()
			require.NoError(t, err)
			for _, s := range segs {
				mtime := now.Add(-tt.ageOf(s.index))
				require.NoError(t, os.Chtimes(wlog.SegmentName(p.dir, s.index), mtime, mtime))
			}

			remaining, err := p.evict(now)
			require.NoError(t, err)
			require.Equal(t, tt.wantRemaining, remaining)

			segs, err = p.segments()
			require.NoError(t, err)
			require.Equal(t, tt.wantFirst, segs[0].index)

			// The newest removed segment bounds what the partition still
			// covers.
			require.WithinDuration(t, now.Add(-tt.ageOf(tt.wantFirst-1)), p.getMeta().EvictedThrough, time.Second)
		})
	}
}

func TestPartitionMetaFor(t *testing.T) {
	now := time.Now()
	p := newTestPartition(t, testPartition("p"))
	require.Equal(t, now, partitionMetaFor(p.dir, now).CreatedAt, "a partition without data starts now")

	writeEntries(t, p, entryAt(now, "line"))
	_, err := p.snapshot()
	require.NoError(t, err)
	written := now.Add(-time.Hour)
	require.NoError(t, os.Chtimes(wlog.SegmentName(p.dir, 0), written, written))
	require.WithinDuration(t, written, partitionMetaFor(p.dir, now).CreatedAt, time.Second, "existing data counts from its oldest write")
}

func TestPartitionSnapshotAndReopen(t *testing.T) {
	cfg := PartitionArguments{Name: "p", MaxBytes: units.MiB, MaxAge: time.Hour, Lookback: time.Minute}
	dir := filepath.Join(t.TempDir(), "p")
	now := time.Now()

	p, err := openPartition(logging.NewSlogNop(), dir, cfg)
	require.NoError(t, err)
	writeEntries(t, p, entryAt(now, "one"), entryAt(now, "two"))
	require.NoError(t, p.close())

	// Data written before a restart is still readable after it.
	p, err = openPartition(logging.NewSlogNop(), dir, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.close() })
	writeEntries(t, p, entryAt(now, "three"))

	cut, err := p.snapshot()
	require.NoError(t, err)

	var lines []string
	for seg := range cut {
		require.NoError(t, readSegment(dir, seg, func(_ int, streams []stream) error {
			for _, s := range streams {
				for _, e := range s.entries {
					lines = append(lines, e.Line)
				}
			}
			return nil
		}))
	}
	require.Equal(t, []string{"one", "two", "three"}, lines)

	// Nothing was written since the last snapshot, so there is nothing to cut.
	again, err := p.snapshot()
	require.NoError(t, err)
	require.Equal(t, cut, again)
}

func newTestPartition(t *testing.T, cfg PartitionArguments) *partition {
	t.Helper()
	p, err := openPartition(logging.NewSlogNop(), filepath.Join(t.TempDir(), cfg.Name), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.close() })
	return p
}

type testEntry struct {
	labels model.LabelSet
	entry  push.Entry
}

func entryAt(ts time.Time, line string) testEntry {
	return testEntry{labels: model.LabelSet{"app": "test"}, entry: push.Entry{Timestamp: ts, Line: line}}
}

func writeEntries(t *testing.T, p *partition, entries ...testEntry) {
	t.Helper()
	b := newBatch()
	for _, e := range entries {
		b.add(e.labels, e.entry)
	}
	require.NoError(t, p.append(b))
}

func randomLine(rng *rand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(rng.UintN(256))
	}
	return string(b)
}
