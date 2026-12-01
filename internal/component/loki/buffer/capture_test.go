package buffer

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
)

func TestCapture(t *testing.T) {
	// Round strips the monotonic clock reading so timestamps compare equal
	// after decoding.
	now := time.Now().Round(0)
	meta := push.LabelsAdapter{{Name: "trace_id", Value: "abc"}}
	withMeta := func(e loki.Entry) loki.Entry {
		e.StructuredMetadata = meta
		return e
	}
	live := func(until time.Time) []liveActivation {
		return []liveActivation{{selector: testSelector(t, `{app="a"}`), until: until}}
	}

	tests := []struct {
		name string
		live []liveActivation
		// liveQueueSize overrides the size of the live queue when set.
		liveQueueSize int
		entries       []loki.Entry
		wantStored    []stream
		// wantForwarded holds one stream per forwarded entry.
		wantForwarded []stream
		wantDropped   map[string]float64
	}{
		{
			name:    "stores entries without the partition label",
			entries: []loki.Entry{withMeta(testLogEntry("p", "a", now, "line"))},
			wantStored: []stream{{
				labels:  model.LabelSet{"app": "a"},
				entries: []push.Entry{{Timestamp: now, Line: "line", StructuredMetadata: meta}},
			}},
		},
		{
			name: "drops entries of unknown partitions",
			entries: []loki.Entry{
				testLogEntry("other", "a", now, "line"),
				loki.NewEntry(model.LabelSet{"app": "a"}, push.Entry{Timestamp: now, Line: "no partition label"}),
			},
			wantDropped: map[string]float64{reasonUnknownPartition: 2},
		},
		{
			name: "forwards entries matching a live activation instead of storing them",
			live: live(now.Add(time.Hour)),
			entries: []loki.Entry{
				withMeta(testLogEntry("p", "a", now, "forwarded")),
				testLogEntry("p", "b", now, "stored"),
			},
			wantStored: []stream{{
				labels:  model.LabelSet{"app": "b"},
				entries: []push.Entry{{Timestamp: now, Line: "stored"}},
			}},
			// The structured metadata is as received, without a replay marker.
			wantForwarded: []stream{{
				labels:  model.LabelSet{"app": "a"},
				entries: []push.Entry{{Timestamp: now, Line: "forwarded", StructuredMetadata: meta}},
			}},
		},
		{
			name:    "stores entries again after until",
			live:    live(now.Add(-time.Second)),
			entries: []loki.Entry{testLogEntry("p", "a", now, "stored")},
			wantStored: []stream{{
				labels:  model.LabelSet{"app": "a"},
				entries: []push.Entry{{Timestamp: now, Line: "stored"}},
			}},
		},
		{
			name:          "drops entries to forward when the live queue is full",
			live:          live(now.Add(time.Hour)),
			liveQueueSize: 1,
			entries: []loki.Entry{
				testLogEntry("p", "a", now, "first"),
				testLogEntry("p", "a", now, "second"),
			},
			wantForwarded: []stream{{
				labels:  model.LabelSet{"app": "a"},
				entries: []push.Entry{{Timestamp: now, Line: "first"}},
			}},
			wantDropped: map[string]float64{reasonLiveQueueFull: 1},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newTestPartition(t, testPartition("p"))
			c, _ := newTestComponent(t, p)
			c.view.Store(&view{label: DefaultPartitionLabel, partitions: map[string]*partition{"p": p}, live: tt.live})
			if tt.liveQueueSize > 0 {
				c.live = make(chan liveEntry, tt.liveQueueSize)
			}

			for _, e := range tt.entries {
				c.capture(c.ws, e)
			}
			c.flushAll(c.ws)

			require.Equal(t, tt.wantStored, readAll(t, p))

			var forwarded []stream
			for len(c.live) > 0 {
				le := <-c.live
				require.Equal(t, "p", le.partition)
				forwarded = append(forwarded, stream{labels: le.entry.Labels, entries: []push.Entry{le.entry.Entry}})
			}
			require.Equal(t, tt.wantForwarded, forwarded)

			for reason, want := range tt.wantDropped {
				partition := "p"
				if reason == reasonUnknownPartition {
					partition = ""
				}
				require.Equal(t, want, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues(partition, reason)), reason)
			}
		})
	}
}

func TestCaptureForwardingNeverBlocksWriter(t *testing.T) {
	now := time.Now()
	args := testArgs(testPartition("p"))
	args.Activations = []ActivationArguments{testActivation(t, `{app="a"}`, now, now.Add(time.Hour))}
	h := startHarness(t, t.TempDir(), args)
	c := h.component(t)

	// A paused receiver blocks the forwarder, so the live queue fills up.
	h.out.Pause()
	for i := range liveQueueSize + 100 {
		h.send(t, testLogEntry("p", "a", now, fmt.Sprintf("live %d", i)))
	}
	h.send(t, testLogEntry("p", "b", now, "stored"))

	// The writer still stores entries that don't match.
	h.waitCaptured(t, "p", 1)
	require.Positive(t, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reasonLiveQueueFull)))

	h.out.Resume()
	require.Eventually(t, func() bool {
		forwarded := testutil.ToFloat64(c.metrics.forwardedEntries.WithLabelValues("p"))
		dropped := testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("p", reasonLiveQueueFull))
		return forwarded+dropped == liveQueueSize+100
	}, waitTimeout, 10*time.Millisecond)
	for _, e := range h.out.Entries() {
		require.NotContains(t, e.Labels, model.LabelName(DefaultPartitionLabel))
	}
}

func TestCaptureNeverBlocksSender(t *testing.T) {
	h := startHarness(t, t.TempDir(), testArgs(testPartition("p")))
	c := h.component(t)

	// Holding the partition lock stalls the writer on its first flush, so the
	// queue fills up. The cleanup unlocks it before the harness stops.
	p := c.view.Load().partitions["p"]
	p.mu.Lock()
	var once sync.Once
	unlock := func() { once.Do(p.mu.Unlock) }
	t.Cleanup(unlock)

	total := defaultQueueSize + 5_000
	line := string(make([]byte, 1024))
	for range total {
		h.send(t, testLogEntry("p", "a", time.Now(), line))
	}

	dropped := testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull))
	require.Positive(t, dropped)
	unlock()

	// Every entry was either written or counted as dropped.
	h.waitCaptured(t, "p", total-int(dropped))
}

func TestEffectiveRetention(t *testing.T) {
	cfg := PartitionArguments{MaxBytes: 60 * units.MiB, MaxAge: time.Hour}
	tests := []struct {
		name           string
		bytesPerSecond float64
		want           time.Duration
	}{
		{name: "no ingest", bytesPerSecond: 0, want: time.Hour},
		{name: "max_age is lower", bytesPerSecond: 1024, want: time.Hour},
		{name: "max_bytes is lower", bytesPerSecond: float64(units.MiB), want: time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, effectiveRetention(cfg, tt.bytesPerSecond))
		})
	}
}

// readAll returns every stream stored in a partition, in record order.
func readAll(t *testing.T, p *partition) []stream {
	t.Helper()
	cut, err := p.snapshot()
	require.NoError(t, err)

	segs, err := p.segments()
	require.NoError(t, err)

	var out []stream
	for _, s := range segs {
		if s.index >= cut {
			break
		}
		require.NoError(t, readSegment(p.dir, s.index, func(_ int, streams []stream) error {
			out = append(out, streams...)
			return nil
		}))
	}
	return out
}
