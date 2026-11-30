package buffer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/alecthomas/units"
	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"golang.org/x/time/rate"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/common/logql"
	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/runtime/logging"
)

const waitTimeout = 10 * time.Second

func TestBufferRestart(t *testing.T) {
	dataPath := t.TempDir()
	now := time.Now()
	args := testArgs(testPartition("p"))

	// Entries buffered before a restart are replayed after it.
	h := startHarness(t, dataPath, args)
	h.send(t, testLogEntry("p", "a", now.Add(-5*time.Minute), "before restart"))
	h.waitCaptured(t, "p", 1)
	h.stop()

	activeA := testActivation(t, `{app="a"}`, now, now.Add(time.Hour))
	args.Activations = []ActivationArguments{activeA}
	h = startHarness(t, dataPath, args)
	h.waitReplayed(t)
	require.Equal(t, []string{"before restart"}, h.replayedLines())
	h.stop()

	// Re-applying the same config after a restart doesn't replay again. The
	// second activation finishing shows the first one had its chance to.
	h = startHarness(t, dataPath, args)
	h.send(t, testLogEntry("p", "b", now.Add(-time.Minute), "for b"))
	h.waitCaptured(t, "p", 1)
	args.Activations = append(args.Activations, testActivation(t, `{app="b"}`, now, now.Add(time.Hour)))
	h.update(t, args)
	h.waitReplayed(t)
	require.Equal(t, []string{"for b"}, h.replayedLines())
}

func TestBufferRemovePartition(t *testing.T) {
	dataPath := t.TempDir()
	h := startHarness(t, dataPath, testArgs(testPartition("keep"), testPartition("drop")))
	h.send(t, testLogEntry("drop", "a", time.Now(), "line"))
	h.waitCaptured(t, "drop", 1)

	h.update(t, testArgs(testPartition("keep")))

	_, err := os.Stat(filepath.Join(dataPath, partitionsDir, "drop"))
	require.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(filepath.Join(dataPath, partitionsDir, "keep"))
	require.NoError(t, err)

	// Entries for the removed partition are dropped from now on.
	h.send(t, testLogEntry("drop", "a", time.Now(), "line"))
	require.Eventually(t, func() bool {
		return testutil.ToFloat64(h.component(t).metrics.droppedEntries.WithLabelValues("", reasonUnknownPartition)) == 1
	}, waitTimeout, 10*time.Millisecond)
}

func TestBufferRemovesUnconfiguredPartitionsOnStart(t *testing.T) {
	dataPath := t.TempDir()
	h := startHarness(t, dataPath, testArgs(testPartition("old")))
	h.stop()

	startHarness(t, dataPath, testArgs(testPartition("new")))

	_, err := os.Stat(filepath.Join(dataPath, partitionsDir, "old"))
	require.ErrorIs(t, err, os.ErrNotExist)
}

// harness runs a loki.buffer component that forwards to a collecting
// receiver.
type harness struct {
	ctrl   *componenttest.Controller
	out    *lokitest.CollectingReceiver
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
}

func startHarness(t *testing.T, dataPath string, args Arguments) *harness {
	t.Helper()

	out := lokitest.NewCollectingReceiver()
	t.Cleanup(out.Stop)
	args.ForwardTo = []loki.LogsReceiver{out}

	ctrl, err := componenttest.NewControllerFromID(nil, "loki.buffer")
	require.NoError(t, err)

	ctx, cancel := context.WithCancel(t.Context())
	h := &harness{ctrl: ctrl, out: out, cancel: cancel, done: make(chan error, 1)}
	go func() {
		h.done <- ctrl.Run(ctx, args, func(o component.Options) component.Options {
			o.DataPath = dataPath
			return o
		})
	}()
	t.Cleanup(h.stop)

	require.NoError(t, ctrl.WaitRunning(waitTimeout))
	require.NoError(t, ctrl.WaitExports(waitTimeout))
	return h
}

func (h *harness) stop() {
	h.once.Do(func() {
		h.cancel()
		<-h.done
	})
}

func (h *harness) component(t *testing.T) *Component {
	t.Helper()
	c, err := h.ctrl.GetComponent()
	require.NoError(t, err)
	return c.(*Component)
}

func (h *harness) update(t *testing.T, args Arguments) {
	t.Helper()
	args.ForwardTo = []loki.LogsReceiver{h.out}
	require.NoError(t, h.ctrl.Update(args))
}

func (h *harness) send(t *testing.T, entries ...loki.Entry) {
	t.Helper()
	recv := h.ctrl.Exports().(Exports).Receiver
	for _, e := range entries {
		select {
		case recv.Chan() <- e:
		case <-time.After(waitTimeout):
			require.FailNow(t, "loki.buffer did not accept an entry")
		}
	}
}

func (h *harness) waitCaptured(t *testing.T, partition string, n int) {
	t.Helper()
	m := h.component(t).metrics.capturedEntries.WithLabelValues(partition)
	require.Eventually(t, func() bool { return testutil.ToFloat64(m) == float64(n) }, waitTimeout, 10*time.Millisecond)
}

// waitReplayed waits until no replay is pending.
func (h *harness) waitReplayed(t *testing.T) {
	t.Helper()
	c := h.component(t)
	require.Eventually(t, func() bool { return len(c.store.pending()) == 0 }, waitTimeout, 10*time.Millisecond)
}

func (h *harness) replayedLines() []string {
	var lines []string
	for _, e := range h.out.Entries() {
		lines = append(lines, e.Line)
	}
	return lines
}

func testArgs(partitions ...PartitionArguments) Arguments {
	args := DefaultArguments
	args.Partitions = partitions
	return args
}

func testPartition(name string) PartitionArguments {
	p := DefaultPartitionArguments
	p.Name = name
	p.MaxBytes = 4 * minPartitionBytes
	return p
}

func testLogEntry(partition, app string, ts time.Time, line string) loki.Entry {
	return testLogEntryWithLabels(partition, model.LabelSet{"app": model.LabelValue(app)}, ts, line)
}

func testLogEntryWithLabels(partition string, lbls model.LabelSet, ts time.Time, line string) loki.Entry {
	l := lbls.Clone()
	l[DefaultPartitionLabel] = model.LabelValue(partition)
	return loki.NewEntry(l, push.Entry{Timestamp: ts, Line: line})
}

func sortedLines(entries []loki.Entry) []string {
	lines := make([]string, 0, len(entries))
	for _, e := range entries {
		lines = append(lines, e.Line)
	}
	slices.Sort(lines)
	return lines
}

// newTestComponent returns a component that isn't running, for testing the
// capture and replay steps directly. It forwards to the returned receiver.
func newTestComponent(t *testing.T, partitions ...*partition) (*Component, *lokitest.CollectingReceiver) {
	t.Helper()
	out := lokitest.NewCollectingReceiver()
	t.Cleanup(out.Stop)

	c := &Component{
		opts:          component.Options{ID: "loki.buffer.test", Logger: logging.NewSlogNop()},
		metrics:       newMetrics(nil),
		fanout:        loki.NewFanout([]loki.LogsReceiver{out}),
		store:         newStateStore(filepath.Join(t.TempDir(), stateFileName)),
		limiter:       rate.NewLimiter(rate.Inf, int(units.GiB)),
		replaySignal:  make(chan struct{}, 1),
		flushRequests: make(chan chan struct{}),
	}
	c.replayMaxBytes.Store(int64(units.GiB))

	byName := make(map[string]*partition, len(partitions))
	for _, p := range partitions {
		byName[p.name] = p
	}
	c.view.Store(&view{label: DefaultPartitionLabel, partitions: byName})
	return c, out
}

func testSelector(t *testing.T, s string) logql.Selector {
	t.Helper()
	var sel logql.Selector
	require.NoError(t, sel.UnmarshalText([]byte(s)))
	return sel
}
