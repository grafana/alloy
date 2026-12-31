package labelstore

import (
	"log/slog"
	"math"
	"os"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
	"weak"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/model/value"
	"github.com/prometheus/prometheus/scrape"
	"github.com/stretchr/testify/require"
)

func TestAddingMarker(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")
	globalID := mapping.GetOrAddGlobalRefID(l)
	shouldBeSameGlobalID := mapping.GetOrAddGlobalRefID(l)
	require.True(t, globalID == shouldBeSameGlobalID)
	require.Len(t, mapping.labelsHashToGlobal, 1)
}

func TestGetGlobalRefIDDoesNotAdd(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	require.Zero(t, mapping.GetGlobalRefID(l))
	require.Empty(t, mapping.labelsHashToGlobal)
	require.Zero(t, mapping.GetGlobalRefID(labels.EmptyLabels()))

	globalID := mapping.GetOrAddGlobalRefID(l)
	require.Equal(t, globalID, mapping.GetGlobalRefID(l))
	require.Len(t, mapping.labelsHashToGlobal, 1)
}

func TestAddingDifferentMarkers(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")
	l2 := labels.FromStrings("__name__", "roar")
	globalID := mapping.GetOrAddGlobalRefID(l)
	shouldBeDifferentID := mapping.GetOrAddGlobalRefID(l2)
	require.True(t, globalID != shouldBeDifferentID)
	require.Len(t, mapping.labelsHashToGlobal, 2)
}

func TestAddingLocalMapping(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	globalID := mapping.GetOrAddGlobalRefID(l)
	mapping.AddLocalLink("1", globalID, 1)
	mapping.GetLocalRefID("1", globalID)
	require.Equal(t, uint64(1), mapping.GetLocalRefID("1", globalID))
	require.Len(t, mapping.labelsHashToGlobal, 1)
	require.Len(t, mapping.mappings, 1)
	require.True(t, mapping.mappings["1"].RemoteWriteID == "1")
	require.True(t, mapping.mappings["1"].globalToLocal[globalID] == 1)
	require.True(t, mapping.mappings["1"].localToGlobal[1] == globalID)
}

func TestAddingLocalMappings(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	globalID := mapping.GetOrAddGlobalRefID(l)
	localRefID := uint64(1)
	mapping.AddLocalLink("1", globalID, localRefID)
	mapping.AddLocalLink("2", globalID, localRefID)
	require.Equal(t, localRefID, mapping.GetLocalRefID("1", globalID))
	require.Equal(t, localRefID, mapping.GetLocalRefID("2", globalID))
	require.Len(t, mapping.labelsHashToGlobal, 1)
	require.Len(t, mapping.mappings, 2)

	require.True(t, mapping.mappings["1"].RemoteWriteID == "1")
	require.True(t, mapping.mappings["1"].globalToLocal[globalID] == localRefID)
	require.True(t, mapping.mappings["1"].localToGlobal[localRefID] == globalID)

	require.True(t, mapping.mappings["2"].RemoteWriteID == "2")
	require.True(t, mapping.mappings["2"].globalToLocal[globalID] == localRefID)
	require.True(t, mapping.mappings["2"].localToGlobal[localRefID] == globalID)
}

func TestReplaceLocalMappings(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	globalID := mapping.GetOrAddGlobalRefID(l)
	localRefID := uint64(1)
	mapping.AddLocalLink("1", globalID, localRefID)
	mapping.AddLocalLink("2", globalID, localRefID)
	require.Equal(t, localRefID, mapping.GetLocalRefID("1", globalID))
	require.Equal(t, localRefID, mapping.GetLocalRefID("2", globalID))

	localRefID = uint64(2)
	mapping.ReplaceLocalLink("1", globalID, 1, localRefID)
	mapping.ReplaceLocalLink("2", globalID, 1, localRefID)
	require.Len(t, mapping.labelsHashToGlobal, 1)
	require.Len(t, mapping.mappings, 2)

	require.True(t, mapping.mappings["1"].RemoteWriteID == "1")
	require.True(t, mapping.mappings["1"].globalToLocal[globalID] == localRefID)
	require.Len(t, mapping.mappings["1"].localToGlobal, 1)
	require.True(t, mapping.mappings["1"].localToGlobal[localRefID] == globalID)

	require.True(t, mapping.mappings["2"].RemoteWriteID == "2")
	require.True(t, mapping.mappings["2"].globalToLocal[globalID] == localRefID)
	require.Len(t, mapping.mappings["2"].localToGlobal, 1)
	require.True(t, mapping.mappings["2"].localToGlobal[localRefID] == globalID)
}

func TestReplaceWithoutAddingLocalMapping(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	globalID := mapping.GetOrAddGlobalRefID(l)
	localRefID := uint64(2)
	mapping.ReplaceLocalLink("1", globalID, 1, localRefID)
	mapping.ReplaceLocalLink("2", globalID, 1, localRefID)

	require.Equal(t, localRefID, mapping.GetLocalRefID("1", globalID))
	require.Equal(t, localRefID, mapping.GetLocalRefID("2", globalID))
}

func TestStaleness(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")
	l2 := labels.FromStrings("__name__", "test2")

	global1 := mapping.GetOrAddGlobalRefID(l)
	global2 := mapping.GetOrAddGlobalRefID(l2)
	mapping.AddLocalLink("1", global1, 1)
	mapping.AddLocalLink("2", global2, 1)
	mapping.TrackStaleness([]StalenessTracker{
		{
			GlobalRefID: global1,
			Value:       math.Float64frombits(value.StaleNaN),
			Labels:      l,
		},
	})
	require.Len(t, mapping.staleGlobals, 1)
	require.Len(t, mapping.labelsHashToGlobal, 2)
	old := staleDuration
	t.Cleanup(func() { staleDuration = old })
	staleDuration = 1 * time.Millisecond
	time.Sleep(10 * time.Millisecond)
	mapping.CheckAndRemoveStaleMarkers()
	require.Len(t, mapping.staleGlobals, 0)
	require.Len(t, mapping.labelsHashToGlobal, 1)
}

func TestRemovingStaleness(t *testing.T) {
	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	l := labels.FromStrings("__name__", "test")

	global1 := mapping.GetOrAddGlobalRefID(l)
	mapping.AddLocalLink("1", global1, 1)
	mapping.TrackStaleness([]StalenessTracker{
		{
			GlobalRefID: global1,
			Value:       math.Float64frombits(value.StaleNaN),
			Labels:      l,
		},
	})

	require.Len(t, mapping.staleGlobals, 1)
	// This should remove it from staleness tracking.
	mapping.TrackStaleness([]StalenessTracker{
		{
			GlobalRefID: global1,
			Value:       1,
			Labels:      l,
		},
	})
	require.Len(t, mapping.staleGlobals, 0)
}

func TestHashCollisions(t *testing.T) {
	// TODO: address hash collisions
	env := os.Getenv("TEST_HASH_COLLISIONS")
	if ok, _ := strconv.ParseBool(env); !ok {
		t.Skip("Skipping TestHashCollisions as TEST_HASH_COLLISIONS is not set")
		return
	}

	mapping := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)
	// These two series have the same XXHash; thanks to https://github.com/pstibrany/labels_hash_collisions
	ls1 := labels.FromStrings("__name__", "metric", "lbl", "HFnEaGl")
	ls2 := labels.FromStrings("__name__", "metric", "lbl", "RqcXatm")

	if ls1.Hash() != ls2.Hash() {
		// These ones are the same when using -tags slicelabels
		ls1 = labels.FromStrings("__name__", "metric", "lbl1", "value", "lbl2", "l6CQ5y")
		ls2 = labels.FromStrings("__name__", "metric", "lbl1", "value", "lbl2", "v7uDlF")
	}

	if ls1.Hash() != ls2.Hash() {
		t.Fatalf("This code needs to be updated: find new labels with colliding hash values.")
	}

	globalID1 := mapping.GetOrAddGlobalRefID(ls1)
	globalID2 := mapping.GetOrAddGlobalRefID(ls2)

	require.NotEqual(t, globalID1, globalID2)
}

func BenchmarkStaleness(b *testing.B) {
	b.StopTimer()
	ls := newLabelStore(slog.New(slog.DiscardHandler), prometheus.DefaultRegisterer)

	tracking := make([]StalenessTracker, 100_000)
	for i := 0; i < 100_000; i++ {
		l := labels.FromStrings("id", strconv.Itoa(i))
		gid := ls.GetOrAddGlobalRefID(l)
		var val float64
		if i%2 == 0 {
			val = float64(i)
		} else {
			val = math.Float64frombits(value.StaleNaN)
		}
		tracking[i] = StalenessTracker{
			GlobalRefID: gid,
			Value:       val,
			Labels:      l,
		}
	}
	b.StartTimer()
	var wg sync.WaitGroup
	for i := 0; i < b.N; i++ {
		wg.Add(1)
		go func() {
			ls.TrackStaleness(tracking)
			wg.Done()
		}()
	}
	wg.Wait()
}

// expireOwner simulates collection without relying on GC timing.
func expireOwner(t *testing.T, s *Service, l labels.Labels) {
	t.Helper()
	hash := l.Hash()
	bucket := s.scraped[uint8(hash)]
	ref, ok := bucket[hash]
	require.True(t, ok)
	ref.target = weak.Pointer[scrape.Target]{}
	bucket[hash] = ref
}

func TestScrapeOwnership(t *testing.T) {
	s := newLabelStore(slog.Default(), prometheus.NewRegistry())
	l := labels.FromStrings("__name__", "counter")
	active := new(scrape.Target)
	defer runtime.KeepAlive(active)
	other := new(scrape.Target)
	defer runtime.KeepAlive(other)
	id := s.GetOrAddScrapeRef(l, other)
	s.AddLocalLink("rw", id, 7)
	require.Equal(t, id, s.GetOrAddScrapeRef(l, active))
	expireOwner(t, s, l)
	s.CheckAndRemoveStaleMarkers()
	require.Empty(t, s.staleGlobals)
	expireOwner(t, s, l)
	s.CheckAndRemoveStaleMarkers()
	require.True(t, s.staleGlobals[id].orphan)
	require.Equal(t, uint64(7), s.GetLocalRefID("rw", id))

	// Reacquisition during grace cancels pending cleanup before the first commit.
	require.Equal(t, id, s.GetOrAddScrapeRef(l, new(scrape.Target)))
	require.Empty(t, s.staleGlobals)
	expireOwner(t, s, l)
	s.CheckAndRemoveStaleMarkers()
	s.staleGlobals[id].lastMarkedStale = time.Time{}
	s.CheckAndRemoveStaleMarkers()
	require.Zero(t, s.GetGlobalRefID(l))
	require.Zero(t, s.GetLocalRefID("rw", id))
	require.Empty(t, s.scraped[uint8(l.Hash())])
}

func TestUnknownScrapeOwner(t *testing.T) {
	for _, mode := range []string{"prior writer", "new writer", "late write"} {
		t.Run(mode, func(t *testing.T) {
			s := newLabelStore(slog.Default(), prometheus.NewRegistry())
			l := labels.FromStrings("__name__", "up")
			if mode == "prior writer" {
				s.GetOrAddGlobalRefID(l)
			}
			id := s.GetOrAddScrapeRef(l, new(scrape.Target))
			if mode == "late write" || mode == "new writer" {
				expireOwner(t, s, l)
				s.markOrphans()
				if mode == "late write" {
					s.TrackStaleness([]StalenessTracker{{GlobalRefID: id, Labels: l, Value: 1}})
				} else {
					require.Equal(t, id, s.GetOrAddGlobalRefID(l))
				}
			}
			s.CheckAndRemoveStaleMarkers()
			require.Empty(t, s.staleGlobals)
			_, tracked := s.scraped[uint8(l.Hash())][l.Hash()]
			require.False(t, tracked)
		})
	}
}
