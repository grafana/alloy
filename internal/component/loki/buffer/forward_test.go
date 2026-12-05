package buffer

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/loki"
)

func TestForwardSpoolsWhileReceiverIsSlow(t *testing.T) {
	now := time.Now()
	h := startHarness(t, t.TempDir(), testArgsWithActivation(t, now))
	c := h.component(t)

	// A paused receiver blocks the forwarder, so the live queue fills up.
	h.out.Pause()
	total := liveQueueSize + 100
	for i := range total {
		h.send(t, testLogEntry("p", "a", now, fmt.Sprintf("live %04d", i)))
	}
	h.send(t, testLogEntry("p", "b", now, "stored"))

	// The writer still stores entries that don't match, and the entries that
	// didn't fit in the live queue wait on disk.
	h.waitCaptured(t, "p", 1)
	require.Positive(t, testutil.ToFloat64(c.metrics.spooledEntries.WithLabelValues("p")))

	h.out.Resume()
	requireForwardedOnce(t, h, total)
}

func TestForwardSpoolOverflow(t *testing.T) {
	tests := []struct {
		name  string
		block bool
		// brokenSpool makes every write to the spool fail, like a failing
		// disk would.
		brokenSpool bool
	}{
		{name: "waits for space when block_on_overflow is set", block: true},
		{name: "keeps entries in memory when the spool can't be written", block: true, brokenSpool: true},
		{name: "drops entries when block_on_overflow isn't set", block: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			now := time.Now()
			args := testArgsWithActivation(t, now)
			args.BlockOnOverflow = tt.block
			h := startHarness(t, t.TempDir(), args)
			c := h.component(t)
			recv := h.ctrl.Exports().(Exports).Receiver

			// With a paused receiver and a small or broken spool, the spool
			// can't take every entry.
			c.spool.maxBytes.Store(64 * 1024)
			if tt.brokenSpool {
				require.NoError(t, c.spool.p.close())
			}
			h.out.Pause()

			total := defaultQueueSize + liveQueueSize + 3_000
			pad := strings.Repeat("x", 512)
			var sent atomic.Int64
			done := make(chan struct{})
			go func() {
				defer close(done)
				for i := range total {
					select {
					case recv.Chan() <- testLogEntry("p", "a", now, fmt.Sprintf("live %05d %s", i, pad)):
						sent.Inc()
					case <-t.Context().Done():
						return
					}
				}
			}()

			if tt.block {
				require.Never(t, func() bool { return sent.Load() == int64(total) }, 500*time.Millisecond, 10*time.Millisecond)
				if tt.brokenSpool {
					require.Equal(t, component.HealthTypeUnhealthy, c.CurrentHealth().Health)
				}
				h.out.Resume()
				waitClosed(t, done)
				requireForwardedOnce(t, h, total)
				return
			}

			waitClosed(t, done)
			dropped := func() float64 {
				return testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reasonSpoolFull)) +
					testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull))
			}
			require.Eventually(t, func() bool { return dropped() > 0 }, waitTimeout, 10*time.Millisecond)
			h.out.Resume()
			require.Eventually(t, func() bool {
				return testutil.ToFloat64(c.metrics.forwardedEntries.WithLabelValues("p"))+dropped() == float64(total)
			}, waitTimeout, 10*time.Millisecond)

			// The activation is told about every entry it didn't get. The
			// forwarder adds its counts once a second.
			label := activationLabel("", identityKey(args.Activations[0]))
			require.Eventually(t, func() bool {
				return activationReportFor(t, c, label).partitions["p"].forwarded == int64(total)-int64(dropped())
			}, waitTimeout, 10*time.Millisecond)
			rep := activationReportFor(t, c, label).partitions["p"]
			require.Equal(t, int64(dropped()), rep.lost[reasonSpoolFull]+rep.lost[reasonQueueFull])
		})
	}
}

func TestForwardActivation(t *testing.T) {
	now := time.Now()
	activation := func(id string, from time.Time, partitions ...string) ActivationArguments {
		act := testActivation(t, `{app="a"}`, from, now.Add(time.Hour))
		act.ID = id
		if len(partitions) > 0 {
			act.Partitions = partitions
		}
		return act
	}

	tests := []struct {
		name        string
		activations []ActivationArguments
		// wantID is the activation entries are forwarded for, or empty if
		// they are stored instead.
		wantID string
	}{
		{
			name:        "marks and counts entries for the matching activation",
			activations: []ActivationArguments{activation("act-1", now)},
			wantID:      "act-1",
		},
		{
			name:        "the activation with the earliest from wins",
			activations: []ActivationArguments{activation("b", now), activation("z", now.Add(-time.Minute))},
			wantID:      "z",
		},
		{
			name:        "doesn't forward entries of partitions the activation doesn't name",
			activations: []ActivationArguments{activation("act-1", now, "q")},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := testArgs(testPartition("p"), testPartition("q"))
			args.Activations = tt.activations
			h := startHarness(t, t.TempDir(), args)
			c := h.component(t)

			const total = 10
			for i := range total {
				h.send(t, testLogEntry("p", "a", now, fmt.Sprintf("live %02d", i)))
			}

			if tt.wantID == "" {
				h.waitCaptured(t, "p", total)
				require.Empty(t, h.out.Entries())
				return
			}
			requireForwardedOnce(t, h, total)
			for _, e := range h.out.Entries() {
				require.Equal(t, tt.wantID, metadataValue(e, ActivationMetadataName))
			}
			require.Eventually(t, func() bool {
				return activationReportFor(t, c, tt.wantID).partitions["p"].forwarded == total
			}, waitTimeout, 10*time.Millisecond)
		})
	}
}

func TestDrainForward(t *testing.T) {
	tests := []struct {
		name    string
		timeout time.Duration
		paused  bool
		// want is how many of the three waiting entries are forwarded.
		want int
	}{
		{name: "forwards spooled and queued entries", timeout: time.Minute, want: 3},
		{name: "gives up at the timeout", timeout: 100 * time.Millisecond, paused: true},
		{name: "does nothing without a timeout", timeout: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, out := newTestComponent(t)
			c.forwardDrainTimeout.Store(int64(tt.timeout))
			if tt.paused {
				out.Pause()
				t.Cleanup(out.Resume)
			}

			b := newBatch()
			for _, line := range []string{"s0", "s1"} {
				b.add(spoolLabels(model.LabelSet{"app": "a"}, "p", ""), entryAt(time.Now(), line).entry)
			}
			c.flushSpool(b, spoolForce)
			c.live <- liveEntry{partition: "p", entry: loki.NewEntry(model.LabelSet{"app": "a"}, entryAt(time.Now(), "l0").entry)}

			start := time.Now()
			c.drainForward()
			require.Less(t, time.Since(start), tt.timeout+waitTimeout)
			if tt.want > 0 {
				require.Eventually(t, func() bool { return len(out.Entries()) == tt.want }, waitTimeout, 10*time.Millisecond)
			} else {
				require.Empty(t, out.Entries())
			}

			// Like the next run would, forward what is on disk: every waiting
			// entry, including the ones the drain sent.
			out.Resume()
			c.spoolLive()
			require.NoError(t, c.forwardSpooled(t.Context(), true))
			require.Eventually(t, func() bool { return len(out.Entries()) == tt.want+3 }, waitTimeout, 10*time.Millisecond)
		})
	}
}

// activationReportFor returns what the metrics show for the activation with
// label.
func activationReportFor(t *testing.T, c *Component, label string) activationReport {
	t.Helper()
	reports, _ := c.store.reports(time.Now())
	for _, r := range reports {
		if r.label == label {
			return r
		}
	}
	require.FailNow(t, "no report for activation "+label)
	return activationReport{}
}

func TestForwardSurvivesRestart(t *testing.T) {
	dataPath := t.TempDir()
	now := time.Now()
	args := testArgsWithActivation(t, now)

	// Entries waiting to be forwarded when Alloy stops are forwarded after it
	// starts again.
	h := startHarness(t, dataPath, args)
	h.out.Pause()
	const total = 50
	for i := range total {
		h.send(t, testLogEntry("p", "a", now, fmt.Sprintf("live %04d", i)))
	}
	h.stop()
	require.Empty(t, h.out.Entries())

	h = startHarness(t, dataPath, args)
	requireForwardedOnce(t, h, total)
}

func TestForwardSpooledResumesFromCursor(t *testing.T) {
	c, out := newTestComponent(t)
	for _, line := range []string{"r0", "r1", "r2"} {
		b := newBatch()
		b.add(spoolLabels(model.LabelSet{"app": "a"}, "p", ""), entryAt(time.Now(), line).entry)
		require.NoError(t, c.spool.append(b, false))
	}
	segs, err := c.spool.p.segments()
	require.NoError(t, err)
	first := segs[0].index

	// The first two records were forwarded before a restart.
	c.spool.cursor = spoolCursor{Segment: first, Record: 2}
	require.NoError(t, c.forwardSpooled(t.Context(), true))

	require.Eventually(t, func() bool { return len(out.Entries()) == 1 }, waitTimeout, 10*time.Millisecond)
	e := out.Entries()[0]
	require.Equal(t, "r2", e.Line)
	require.Equal(t, model.LabelSet{"app": "a"}, e.Labels)
	require.Equal(t, 1.0, testutil.ToFloat64(c.metrics.forwardedEntries.WithLabelValues("p")))

	// Forwarded segments are removed and the cursor is saved.
	segs, err = c.spool.p.segments()
	require.NoError(t, err)
	require.Greater(t, segs[0].index, first)

	b, err := os.ReadFile(c.spool.cursorPath)
	require.NoError(t, err)
	var saved spoolCursor
	require.NoError(t, json.Unmarshal(b, &saved))
	require.Equal(t, spoolCursor{Segment: first + 1}, saved)
}

func testArgsWithActivation(t *testing.T, now time.Time) Arguments {
	args := testArgs(testPartition("p"))
	args.Activations = []ActivationArguments{testActivation(t, `{app="a"}`, now, now.Add(time.Hour))}
	return args
}

// requireForwardedOnce waits until h forwarded total entries and checks that
// each was forwarded once, without the partition label or a replay marker,
// and that nothing was dropped.
func requireForwardedOnce(t *testing.T, h *harness, total int) {
	t.Helper()
	require.Eventually(t, func() bool { return len(h.out.Entries()) >= total }, waitTimeout, 10*time.Millisecond)

	seen := make(map[string]int, total)
	for _, e := range h.out.Entries() {
		seen[e.Line]++
		require.NotContains(t, e.Labels, model.LabelName(DefaultPartitionLabel))
		require.NotContains(t, e.Labels, spoolPartitionLabel)
		require.False(t, hasReplayMarker(e))
	}
	require.Len(t, seen, total)
	for line, n := range seen {
		require.Equal(t, 1, n, "%s was forwarded %d times", line, n)
	}

	c := h.component(t)
	for _, reason := range []string{reasonSpoolFull, reasonDiskFull, reasonWriteError} {
		require.Zero(t, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reason)), reason)
	}
}

func hasReplayMarker(e loki.Entry) bool {
	for _, m := range e.StructuredMetadata {
		if m.Name == ReplayedMetadataName {
			return true
		}
	}
	return false
}

func waitClosed(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(waitTimeout):
		require.FailNow(t, "timed out")
	}
}
