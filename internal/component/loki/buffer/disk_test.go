package buffer

import (
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/tsdb/wlog"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component"
)

func TestMakeRoomKeepsNewestEntries(t *testing.T) {
	p := newTestPartition(t, testPartition("p"))
	c, _ := newTestComponent(t, p)

	// The disk holds 2 MiB, and loki.buffer keeps two 512 KiB segments of it
	// free, so the partition can't keep every record below.
	c.diskFree = fakeDisk(2*units.MiB, p.dir)

	const records = 20
	rng := rand.New(rand.NewPCG(3, 4))
	for i := range records {
		b := newBatch()
		b.add(model.LabelSet{"app": "a"}, push.Entry{Timestamp: time.Now(), Line: fmt.Sprintf("%02d %s", i, randomLine(rng, 100*1024))})
		c.flush(c.ws, p, b)
		_, err := p.snapshot()
		require.NoError(t, err)
	}

	// The oldest records made room for the newest, and nothing was dropped.
	stored := readAll(t, p)
	require.Less(t, len(stored), records)
	require.Equal(t, fmt.Sprintf("%02d", records-1), stored[len(stored)-1].entries[0].Line[:2])
	require.Zero(t, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reasonDiskFull)))
	require.Zero(t, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reasonWriteError)))

	// Removing entries to make room moves where the partition's coverage
	// starts.
	require.False(t, p.getMeta().EvictedThrough.IsZero())
}

func TestSpoolTakesRoomFromPartitions(t *testing.T) {
	now := time.Now()
	older := newTestPartition(t, testPartition("older"))
	newer := newTestPartition(t, testPartition("newer"))
	c, _ := newTestComponent(t, older, newer)

	// Give each partition six closed 128 KiB segments. Every segment of
	// "older" was written before every segment of "newer".
	rng := rand.New(rand.NewPCG(5, 6))
	for _, tc := range []struct {
		p   *partition
		age time.Duration
	}{{older, 2 * time.Hour}, {newer, time.Hour}} {
		for range 6 {
			writeEntries(t, tc.p, entryAt(now, randomLine(rng, 100*1024)))
			_, err := tc.p.snapshot()
			require.NoError(t, err)
		}
		segs, err := tc.p.segments()
		require.NoError(t, err)
		for i, s := range segs[:len(segs)-1] {
			mtime := now.Add(-tc.age + time.Duration(i)*time.Minute)
			require.NoError(t, os.Chtimes(wlog.SegmentName(tc.p.dir, s.index), mtime, mtime))
		}
	}

	// The spool keeps two 4 MiB segments free. Leave it 512 KiB short of
	// that, which four of the 128 KiB segments make up for.
	dirs := []string{older.dir, newer.dir, c.spool.p.dir}
	c.diskFree = fakeDisk(units.Base2Bytes(dirSize(t, dirs...))+8*units.MiB-512*units.KiB, dirs...)

	b := newBatch()
	b.add(spoolLabels(model.LabelSet{"app": "a"}, "older", ""), entryAt(now, "live line").entry)
	require.True(t, c.flushSpool(b, spoolKeep))

	// The globally oldest segments went first, all from "older".
	firstIndex := func(p *partition) int {
		segs, err := p.segments()
		require.NoError(t, err)
		return segs[0].index
	}
	require.Equal(t, 4, firstIndex(older))
	require.Equal(t, 0, firstIndex(newer))
	require.Len(t, readAll(t, c.spool.p), 1)
}

func TestCurrentHealth(t *testing.T) {
	tests := []struct {
		name string
		err  error
		ago  time.Duration
		want component.HealthType
	}{
		{name: "healthy without disk errors", want: component.HealthTypeHealthy},
		{name: "unhealthy right after a disk error", err: errors.New("no space left on device"), want: component.HealthTypeUnhealthy},
		{name: "healthy again a minute later", err: errors.New("no space left on device"), ago: 2 * unhealthyFor, want: component.HealthTypeHealthy},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := newTestComponent(t)
			if tt.err != nil {
				c.noteDiskError(tt.err)
				c.health.at = time.Now().Add(-tt.ago)
			}

			h := c.CurrentHealth()
			require.Equal(t, tt.want, h.Health)
			if tt.want == component.HealthTypeUnhealthy {
				require.Contains(t, h.Message, tt.err.Error())
			}
		})
	}
}

// fakeDisk reports free space as capacity minus the size of the files in
// dirs, as if they were alone on a disk of that capacity.
func fakeDisk(capacity units.Base2Bytes, dirs ...string) diskFreeFunc {
	return func(string) (uint64, error) {
		used := uint64(0)
		for _, d := range dirs {
			_ = filepath.WalkDir(d, func(_ string, e fs.DirEntry, err error) error {
				if err == nil && !e.IsDir() {
					if fi, err := e.Info(); err == nil {
						used += uint64(fi.Size())
					}
				}
				return nil
			})
		}
		if used >= uint64(capacity) {
			return 0, nil
		}
		return uint64(capacity) - used, nil
	}
}

func dirSize(t *testing.T, dirs ...string) uint64 {
	t.Helper()
	free, err := fakeDisk(units.Base2Bytes(1<<62), dirs...)("")
	require.NoError(t, err)
	return uint64(1<<62) - free
}
