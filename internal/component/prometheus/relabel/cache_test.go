package relabel

import (
	"testing"
	"testing/synctest"
	"time"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/stretchr/testify/require"

	prometheus_client "github.com/prometheus/client_golang/prometheus"
)

func newTestEvictionsCounter() prometheus_client.Counter {
	return prometheus_client.NewCounter(prometheus_client.CounterOpts{Name: "test_evictions"})
}

func counterVal(t *testing.T, c prometheus_client.Counter) float64 {
	t.Helper()
	var m dto.Metric
	require.NoError(t, c.Write(&m))
	return *m.Counter.Value
}

func TestLRURelabelCache_FillsToCap(t *testing.T) {
	c, err := newRelabelCache(Arguments{CacheSize: 100_000}, newTestEvictionsCounter())
	require.NoError(t, err)
	defer c.close()
	for i := uint64(0); i < 600_000; i++ {
		c.add(i, labels.FromStrings("k", "v"))
	}
	require.Equal(t, 100_000, c.len())
}

func TestLRURelabelCache_BasicOps(t *testing.T) {
	c, err := newRelabelCache(Arguments{CacheSize: 100}, newTestEvictionsCounter())
	require.NoError(t, err)
	defer c.close()
	require.IsType(t, &lruRelabelCache{}, c)

	lbls := labels.FromStrings("a", "b")
	_, ok := c.get(1)
	require.False(t, ok)

	c.add(1, lbls)
	got, ok := c.get(1)
	require.True(t, ok)
	require.Equal(t, lbls, got)
	require.Equal(t, 1, c.len())

	c.remove(1)
	_, ok = c.get(1)
	require.False(t, ok)
}

// scanN runs n scans, which is how the cache measures time: every scan
// starts a new generation, and ttlScanGenerations scans make up one TTL.
func scanN(c *ttlRelabelCache, n int) {
	for i := 0; i < n; i++ {
		c.scan()
	}
}

// TestTTLRelabelCache_GetReturnsCachedValuePastExpiry confirms that
// scan is the sole arbiter of eviction: a Get on an entry whose TTL
// has passed but which scan hasn't pruned still returns a hit. The
// cached value is always correct since relabel rules can't change
// without rebuilding the cache, so there's no reason to force a
// re-relabel on the caller.
func TestTTLRelabelCache_GetReturnsCachedValuePastExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTTLRelabelCache(time.Minute, newTestEvictionsCounter())
		defer c.close()

		lbls := labels.FromStrings("a", "b")
		c.add(1, lbls)

		// Past the TTL with no scan in between.
		time.Sleep(2 * time.Minute)
		got, ok := c.get(1)
		require.True(t, ok, "Get returns cached value until scan prunes it")
		require.Equal(t, lbls, got)
		require.Equal(t, 1, c.len())
	})
}

// TestTTLRelabelCache_ScanEvicts pins the eviction boundary: an unused
// entry survives ttlScanGenerations scans (one full TTL) and is pruned
// by the next one.
func TestTTLRelabelCache_ScanEvicts(t *testing.T) {
	evictions := newTestEvictionsCounter()
	c := newTTLRelabelCache(time.Minute, evictions)
	defer c.close()

	c.add(1, labels.FromStrings("a", "b"))
	c.add(2, labels.FromStrings("c", "d"))
	require.Equal(t, 2, c.len())

	scanN(c, ttlScanGenerations)
	require.Equal(t, 2, c.len(), "entries must not be evicted before a full TTL has passed")
	require.Equal(t, float64(0), counterVal(t, evictions))

	c.scan()
	require.Equal(t, 0, c.len())
	require.Equal(t, float64(2), counterVal(t, evictions))
}

func TestTTLRelabelCache_ScanLeavesFreshEntries(t *testing.T) {
	evictions := newTestEvictionsCounter()
	c := newTTLRelabelCache(time.Minute, evictions)
	defer c.close()

	c.add(1, labels.FromStrings("old", ""))
	scanN(c, ttlScanGenerations)
	c.add(2, labels.FromStrings("fresh", ""))
	c.scan()

	require.Equal(t, 1, c.len())
	_, ok := c.get(2)
	require.True(t, ok)
	require.Equal(t, float64(1), counterVal(t, evictions))
}

func TestTTLRelabelCache_StaleRemove(t *testing.T) {
	c := newTTLRelabelCache(time.Hour, newTestEvictionsCounter())
	defer c.close()

	c.add(1, labels.FromStrings("a", "b"))
	c.remove(1)

	_, ok := c.get(1)
	require.False(t, ok, "Remove must drop the entry immediately, even with a long TTL")
	require.Equal(t, 0, c.len())
}

// TestTTLRelabelCache_GetKeepsEntryCached asserts that a successful Get
// restarts the entry's TTL, so series that stay active stay cached
// without ever paying for re-relabeling.
func TestTTLRelabelCache_GetKeepsEntryCached(t *testing.T) {
	evictions := newTestEvictionsCounter()
	c := newTTLRelabelCache(time.Minute, evictions)
	defer c.close()

	c.add(1, labels.FromStrings("a", "b"))

	// Most of the way through the TTL: still a hit, and the Get marks
	// the entry as used in the current generation.
	scanN(c, ttlScanGenerations-1)
	_, ok := c.get(1)
	require.True(t, ok)

	// More than a full TTL since the add. Without the Get the first of
	// these scans would have evicted the entry.
	scanN(c, ttlScanGenerations)
	require.Equal(t, 1, c.len(), "Get must restart the TTL")
	require.Equal(t, float64(0), counterVal(t, evictions))

	// One more scan without a Get and the entry is gone.
	c.scan()
	require.Equal(t, 0, c.len())
}

// TestTTLRelabelCache_EvictsBetweenTTLAndNextScan runs the real scan
// ticker on a fake clock and checks the time bound the generations give:
// an unused entry is never evicted before cache_ttl and is always gone
// one scan interval (ttl/4) after it.
func TestTTLRelabelCache_EvictsBetweenTTLAndNextScan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		evictions := newTestEvictionsCounter()
		c := newTTLRelabelCache(time.Minute, evictions)
		c.start()
		defer c.close()

		// Scans run at 15s, 30s, 45s, ... Entry 1 is added just before a
		// scan, the least favourable moment: its first generation lasts
		// one second instead of 15.
		time.Sleep(14 * time.Second)
		c.add(1, labels.FromStrings("a", "b"))

		// t=74s, a full TTL after the add: still cached.
		time.Sleep(time.Minute)
		synctest.Wait()
		require.Equal(t, 1, c.len(), "entry must not be evicted before cache_ttl")

		// The scan at t=75s is the fifth since the add and evicts it.
		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 0, c.len())
		require.Equal(t, float64(1), counterVal(t, evictions))

		// Entry 2 is added at t=76s, just after a scan, the most
		// favourable moment. It is still cached at t=149s and the scan at
		// t=150s, 74 seconds after the add, evicts it.
		c.add(2, labels.FromStrings("c", "d"))
		time.Sleep(73 * time.Second)
		synctest.Wait()
		require.Equal(t, 1, c.len())

		time.Sleep(2 * time.Second)
		synctest.Wait()
		require.Equal(t, 0, c.len(), "entry must be gone within cache_ttl plus one scan interval")
		require.Equal(t, float64(2), counterVal(t, evictions))
	})
}

func TestShouldShrink(t *testing.T) {
	cases := []struct {
		name string
		peak int
		live int
		want bool
	}{
		// Below 1M peak: never shrink — absolute savings too small.
		{"under tier: huge drop on small peak", 100_000, 1_000, false},
		{"under tier: at boundary", 999_999, 0, false},

		// 1M-10M tier: 2x drop required.
		{"1M tier: 50% drop triggers", 1_000_000, 500_000, true},
		{"1M tier: just under 50% drop", 1_000_000, 500_001, false},
		{"1M tier: 40% drop does not trigger", 1_000_000, 600_000, false},

		// >=10M tier: 1.5x drop (33%) triggers.
		{"10M tier: 33% drop triggers", 10_000_000, 6_666_666, true},
		{"10M tier: 30% drop does not trigger", 10_000_000, 7_000_000, false},
		{"10M tier: 50% drop triggers", 10_000_000, 5_000_000, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, shouldShrink(tc.peak, tc.live))
		})
	}
}

// TestTTLRelabelCache_ScanRebuildsAfterDrain verifies that the scanner
// rebuilds the underlying map after a large transient working set
// drains. We can't observe map bucket memory directly, but we can
// observe peak resetting to len(entries), which is the policy's
// internal trigger.
func TestTTLRelabelCache_ScanRebuildsAfterDrain(t *testing.T) {
	c := newTTLRelabelCache(time.Minute, newTestEvictionsCounter())
	defer c.close()

	// Fill past the 1M-tier boundary, then let everything expire
	// except a small live set. Peak should reset to the post-shrink
	// size.
	const peak = 1_000_000
	for i := uint64(0); i < peak; i++ {
		c.add(i, labels.FromStrings("k", "v"))
	}
	require.Equal(t, peak, c.peak)

	// Keep a few entries fresh; let the rest expire.
	const keep = 100
	scanN(c, 2)
	for i := uint64(0); i < keep; i++ {
		_, ok := c.get(i)
		require.True(t, ok)
	}
	scanN(c, 3) // 5 scans in total: past the TTL for the rest

	require.Equal(t, keep, c.len())
	require.Equal(t, keep, c.peak, "peak resets to live size after rebuild")
}

// TestTTLRelabelCache_ScanRebuildsAfterRemoveDrain verifies the
// shrink path fires for drains caused by Remove (stale markers) and
// not just by TTL expiry. The phase-1 RLock peeks at the shrink
// condition specifically for this case, since with no expirations to
// prune scan would otherwise early-return before reaching the rebuild.
func TestTTLRelabelCache_ScanRebuildsAfterRemoveDrain(t *testing.T) {
	c := newTTLRelabelCache(time.Hour, newTestEvictionsCounter())
	defer c.close()

	const peak = 1_000_000
	for i := uint64(0); i < peak; i++ {
		c.add(i, labels.FromStrings("k", "v"))
	}
	require.Equal(t, peak, c.peak)

	// Drain via Remove — no expirations. A single scan is far short
	// of the TTL, so only the shrink-condition peek drives the rebuild
	// here.
	const keep = 100
	for i := uint64(keep); i < peak; i++ {
		c.remove(i)
	}
	require.Equal(t, keep, c.len())
	require.Equal(t, peak, c.peak, "peak preserved until scan rebuilds")

	c.scan()

	require.Equal(t, keep, c.len())
	require.Equal(t, keep, c.peak, "peak resets after rebuild even without expirations")
}

// TestTTLRelabelCache_ScanSkipsShrinkBelowTier confirms small caches
// don't pay the rebuild cost — peak stays at its original high-water
// mark even after a deep drain.
func TestTTLRelabelCache_ScanSkipsShrinkBelowTier(t *testing.T) {
	c := newTTLRelabelCache(time.Minute, newTestEvictionsCounter())
	defer c.close()

	const peak = 10_000 // below the 1M tier
	for i := uint64(0); i < peak; i++ {
		c.add(i, labels.FromStrings("k", "v"))
	}
	require.Equal(t, peak, c.peak)

	scanN(c, ttlScanGenerations+1) // expire all

	require.Equal(t, 0, c.len())
	require.Equal(t, peak, c.peak, "peak preserved — below shrink tier")
}

// TestTTLRelabelCache_ScanLeavesActiveEntries confirms the scanner
// does not evict an entry whose Get keeps refreshing it, however many
// TTLs go by.
func TestTTLRelabelCache_ScanLeavesActiveEntries(t *testing.T) {
	evictions := newTestEvictionsCounter()
	c := newTTLRelabelCache(time.Minute, evictions)
	defer c.close()

	c.add(1, labels.FromStrings("a", "b"))

	// Three full TTLs: each cycle, Get keeps the entry hot just before
	// the scan that would otherwise evict it.
	for cycle := 0; cycle < 3; cycle++ {
		scanN(c, ttlScanGenerations)
		_, ok := c.get(1)
		require.True(t, ok)
	}
	c.scan()

	require.Equal(t, 1, c.len())
	require.Equal(t, float64(0), counterVal(t, evictions))
}

func BenchmarkTTLRelabelCache_Get(b *testing.B) {
	c := newTTLRelabelCache(time.Minute, newTestEvictionsCounter())
	c.start()
	defer c.close()
	c.add(1, labels.FromStrings("a", "b"))

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, ok := c.get(1); !ok {
			b.Fatal("expected a hit")
		}
	}
}
