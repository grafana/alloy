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

	"github.com/grafana/alloy/internal/component/common/loki"
)

func TestCapture(t *testing.T) {
	// Round strips the monotonic clock reading so timestamps compare equal
	// after decoding.
	now := time.Now().Round(0)
	meta := push.LabelsAdapter{{Name: "trace_id", Value: "abc"}}

	tests := []struct {
		name        string
		exclusions  []exclusion
		entries     []loki.Entry
		wantStored  []stream
		wantDropped map[string]float64
	}{
		{
			name: "retains entries without the partition label",
			entries: []loki.Entry{
				func() loki.Entry {
					e := testLogEntry("p", "a", now, "line")
					e.StructuredMetadata = meta
					return e
				}(),
			},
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
			name:       "doesn't retain entries matching an active activation",
			exclusions: []exclusion{{selector: testSelector(t, `{app="a"}`), until: now.Add(time.Hour)}},
			entries: []loki.Entry{
				testLogEntry("p", "a", now, "excluded"),
				testLogEntry("p", "b", now, "kept"),
			},
			wantStored: []stream{{
				labels:  model.LabelSet{"app": "b"},
				entries: []push.Entry{{Timestamp: now, Line: "kept"}},
			}},
			wantDropped: map[string]float64{reasonActive: 1},
		},
		{
			name:       "retains entries again after until",
			exclusions: []exclusion{{selector: testSelector(t, `{app="a"}`), until: now.Add(-time.Second)}},
			entries:    []loki.Entry{testLogEntry("p", "a", now, "kept")},
			wantStored: []stream{{
				labels:  model.LabelSet{"app": "a"},
				entries: []push.Entry{{Timestamp: now, Line: "kept"}},
			}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := newTestPartition(t, testPartition("p"))
			c, _ := newTestComponent(t, p)
			c.view.Store(&view{label: DefaultPartitionLabel, partitions: map[string]*partition{"p": p}, exclusions: tt.exclusions})

			ws := newWriterState()
			for _, e := range tt.entries {
				c.capture(ws, e)
			}
			c.flushAll(ws)

			require.Equal(t, tt.wantStored, readAll(t, p))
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
