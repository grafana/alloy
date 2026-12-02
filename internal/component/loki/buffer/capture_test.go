package buffer

import (
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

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
		// wantForwarded holds one stream per entry in the live queue.
		wantForwarded []stream
		wantSpooled   []stream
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
			name:          "spools entries to forward when the live queue is full",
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
			wantSpooled: []stream{{
				labels:  model.LabelSet{"app": "a", spoolPartitionLabel: "p"},
				entries: []push.Entry{{Timestamp: now, Line: "second"}},
			}},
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
			require.Equal(t, tt.wantSpooled, readAll(t, c.spool.p))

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

func TestCaptureQueueOverflow(t *testing.T) {
	tests := []struct {
		name  string
		block bool
	}{
		{name: "waits for space when block_on_overflow is set", block: true},
		{name: "drops entries when block_on_overflow isn't set", block: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := testArgs(testPartition("p"))
			args.BlockOnOverflow = tt.block
			h := startHarness(t, t.TempDir(), args)
			c := h.component(t)
			recv := h.ctrl.Exports().(Exports).Receiver

			// Holding the partition lock stalls the writer on its first
			// flush, so the queue fills up. The cleanup unlocks it before the
			// harness stops.
			p := c.view.Load().partitions["p"]
			p.mu.Lock()
			var once sync.Once
			unlock := func() { once.Do(p.mu.Unlock) }
			t.Cleanup(unlock)

			total := defaultQueueSize + 5_000
			line := string(make([]byte, 1024))
			var sent atomic.Int64
			done := make(chan struct{})
			go func() {
				defer close(done)
				for range total {
					select {
					case recv.Chan() <- testLogEntry("p", "a", time.Now(), line):
						sent.Inc()
					case <-t.Context().Done():
						return
					}
				}
			}()

			if tt.block {
				require.Never(t, func() bool { return sent.Load() == int64(total) }, 500*time.Millisecond, 10*time.Millisecond)
				unlock()
				waitClosed(t, done)
				h.waitCaptured(t, "p", total)
				require.Zero(t, testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull)))
				return
			}

			// Sending doesn't block, and every entry is either written or
			// counted as dropped.
			waitClosed(t, done)
			dropped := testutil.ToFloat64(c.metrics.droppedEntries.WithLabelValues("", reasonQueueFull))
			require.Positive(t, dropped)
			unlock()
			h.waitCaptured(t, "p", total-int(dropped))
		})
	}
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
