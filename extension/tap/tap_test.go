package tap_test

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/extension/extensiontest"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/receiver/otlpreceiver"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/grafana/alloy/extension/tap/internal/tap"
	"github.com/grafana/alloy/extension/tap/tapextension"
)

// traces builds a batch of n traces for each service, with two spans each.
func traces(n int, services ...string) ptrace.Traces {
	td := ptrace.NewTraces()
	for _, service := range services {
		rs := td.ResourceSpans().AppendEmpty()
		rs.Resource().Attributes().PutStr("service.name", service)
		ss := rs.ScopeSpans().AppendEmpty()
		for i := range n {
			var id pcommon.TraceID
			copy(id[:], []byte(service))
			id[15], id[14] = byte(i), byte(i>>8)
			for j := range 2 {
				span := ss.Spans().AppendEmpty()
				span.SetTraceID(id)
				span.SetSpanID(pcommon.SpanID{byte(i), byte(j + 1), 1})
				span.SetName("op")
			}
		}
	}
	return td
}

func freeAddr(t *testing.T) string {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().String()
}

// startReceiver runs the stock OTLP receiver at addr, into a sink.
func startReceiver(t *testing.T, addr string) *consumertest.TracesSink {
	t.Helper()
	sink := new(consumertest.TracesSink)
	f := otlpreceiver.NewFactory()
	cfg := f.CreateDefaultConfig().(*otlpreceiver.Config)
	cfg.Protocols.GRPC = configoptional.None[configgrpc.ServerConfig]()
	cfg.Protocols.HTTP.GetOrInsertDefault().ServerConfig.NetAddr.Endpoint = addr
	r, err := f.CreateTraces(context.Background(), receivertest.NewNopSettings(f.Type()), cfg, sink)
	require.NoError(t, err)
	metrics := new(consumertest.MetricsSink)
	mr, err := f.CreateMetrics(context.Background(), receivertest.NewNopSettings(f.Type()), cfg, metrics)
	require.NoError(t, err)
	require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
	require.NoError(t, mr.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { _ = r.Shutdown(context.Background()); _ = mr.Shutdown(context.Background()) })
	receivedMetrics.Store(addr, metrics)
	return sink
}

// receivedMetrics holds the metrics sink of each receiver, by address.
var receivedMetrics sync.Map

func spansBy(sink *consumertest.TracesSink) map[string]int {
	out := map[string]int{}
	for _, td := range sink.AllTraces() {
		rss := td.ResourceSpans()
		for i := range rss.Len() {
			svc, _ := rss.At(i).Resource().Attributes().Get("service.name")
			for j := range rss.At(i).ScopeSpans().Len() {
				out[svc.Str()] += rss.At(i).ScopeSpans().At(j).Spans().Len()
			}
		}
	}
	return out
}

// serve creates a tap server, as the extension does, and ends it with the test.
func serve(t *testing.T) *tap.Server {
	t.Helper()
	return serveQueue(t, "")
}

// serveQueue creates a tap server with a persistent queue in dir, if it isn't
// empty. A test can Close it, as a collector's shutdown does.
func serveQueue(t *testing.T, dir string) *tap.Server {
	t.Helper()
	srv := tap.NewServer()
	srv.StatsInterval = 500 * time.Millisecond
	srv.QueueDirectory = dir
	t.Cleanup(srv.Close)
	return srv
}

// destination is a destination that sends to the receiver at recv.
func destination(t *testing.T, recv string) tap.Destination {
	t.Helper()
	d, err := tap.NewDestination("capture", map[string]any{"endpoint": "http://" + recv})
	require.NoError(t, err)
	return d
}

func apply(t *testing.T, srv *tap.Server, recv string, processors ...tap.Processor) {
	t.Helper()
	require.NoError(t, srv.Apply(context.Background(), destination(t, recv), processors))
}

func TestSendsToAStockReceiver(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t)
	sink := startReceiver(t, recv)

	// Dormant: nothing is recorded, and nothing fails.
	tap.Offer(traces(3, "checkout"))

	apply(t, srv, recv)
	tap.Offer(traces(5, "checkout", "healthcheck"))
	require.Eventually(t, func() bool { return sink.SpanCount() == 20 }, 5*time.Second, 50*time.Millisecond)
	require.Equal(t, map[string]int{"checkout": 10, "healthcheck": 10}, spansBy(sink))
}

var (
	dropHealthcheck = tap.Processor{Name: "filter", Config: map[string]any{
		"error_mode": "ignore",
		"traces":     map[string]any{"span": []any{`resource.attributes["service.name"] == "healthcheck"`}},
	}}
	sampleHalf = tap.Processor{Name: "probabilistic_sampler", Config: map[string]any{"sampling_percentage": 50, "hash_seed": 22}}
)

func TestProcessorsApply(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t)
	sink := startReceiver(t, recv)
	apply(t, srv, recv, dropHealthcheck, sampleHalf)
	tap.Offer(traces(50, "checkout", "healthcheck"))
	require.Eventually(t, func() bool { return sink.SpanCount() > 0 }, 5*time.Second, 50*time.Millisecond)
	got := spansBy(sink)
	require.NotContains(t, got, "healthcheck")
	require.Less(t, got["checkout"], 100)
	require.Zero(t, got["checkout"]%2, "a trace is kept whole")
}

func TestTheSameSettingsAreNotARestartAndStopEndsTheSession(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t)
	sink := startReceiver(t, recv)
	apply(t, srv, recv)
	apply(t, srv, recv) // The same settings: the session is the same.
	tap.Offer(traces(1, "checkout"))
	require.Eventually(t, func() bool { return sink.SpanCount() == 2 }, 5*time.Second, 50*time.Millisecond)

	// When the session ends, nothing more is sent.
	srv.Stop()
	tap.Offer(traces(1, "checkout"))
	time.Sleep(500 * time.Millisecond)
	require.Equal(t, 2, sink.SpanCount())
}

func TestDataIsDeliveredAfterAShortOutage(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t) // Nothing listens yet.
	apply(t, srv, recv)
	tap.Offer(traces(5, "checkout"))
	time.Sleep(2 * time.Second)

	sink := startReceiver(t, recv)
	require.Eventually(t, func() bool { return sink.SpanCount() == 10 }, 20*time.Second, 100*time.Millisecond,
		"the exporter's queue and retries deliver what was sent while the receiver was down")
}

func TestBadSettingsAreRefusedAndTheSessionThatRunsKeepsRunning(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t)
	sink := startReceiver(t, recv)
	apply(t, srv, recv)

	require.Error(t, srv.Apply(context.Background(), tap.Destination{}, nil), "no destination")
	for name, p := range map[string]tap.Processor{
		"unknown":  {Name: "transform"},
		"bad type": {Name: "filter", Config: map[string]any{"traces": "not an object"}},
		"bad ottl": {Name: "filter", Config: map[string]any{"traces": map[string]any{"span": []any{"not a condition ("}}}},
	} {
		require.Error(t, srv.Apply(context.Background(), destination(t, recv), []tap.Processor{p}), name)
	}

	tap.Offer(traces(1, "checkout"))
	require.Eventually(t, func() bool { return sink.SpanCount() == 2 }, 5*time.Second, 50*time.Millisecond,
		"the first session still records")
}

func TestReportsItsOwnMetrics(t *testing.T) {
	srv := serve(t)
	recv := freeAddr(t)
	sink := startReceiver(t, recv)
	m, _ := receivedMetrics.Load(recv)
	metrics := m.(*consumertest.MetricsSink)

	apply(t, srv, recv, tap.Processor{Name: "probabilistic_sampler", Config: map[string]any{"sampling_percentage": 100}})
	tap.Offer(traces(5, "checkout"))
	require.Eventually(t, func() bool { return sink.SpanCount() == 10 }, 5*time.Second, 50*time.Millisecond)

	names := map[string]float64{}
	require.Eventually(t, func() bool {
		for _, md := range metrics.AllMetrics() {
			rms := md.ResourceMetrics()
			for i := range rms.Len() {
				ms := rms.At(i).ScopeMetrics().At(0).Metrics()
				for j := range ms.Len() {
					m := ms.At(j)
					if m.Type() == pmetric.MetricTypeSum && m.Sum().DataPoints().Len() > 0 {
						dp := m.Sum().DataPoints().At(0)
						names[m.Name()] = float64(dp.IntValue()) + dp.DoubleValue()
					}
				}
			}
		}
		return names["alloy.tap.spans.kept"] == 10
	}, 5*time.Second, 100*time.Millisecond, "metrics: %v", names)
	require.EqualValues(t, 10, names["alloy.tap.spans.seen"])
	require.NotEmpty(t, names["otelcol_processor_incoming_items"], "the processors' own metrics are reported: %v", names)
}

// queues lists the session queues in dir: one folder for each.
func queues(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestPersistentQueueSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	recv := freeAddr(t) // Nothing listens yet.

	srv := serveQueue(t, dir)
	apply(t, srv, recv)
	tap.Offer(traces(5, "checkout"))
	time.Sleep(2 * time.Second) // The batch is in the queue, on disk, and can't be sent.

	// The collector shuts down. The queue stays.
	srv.Close()
	require.Len(t, queues(t, dir), 1)

	// The collector starts again, the receiver is back, and the same settings
	// are read: the queue is sent.
	sink := startReceiver(t, recv)
	apply(t, serveQueue(t, dir), recv)
	require.Eventually(t, func() bool { return sink.SpanCount() == 10 }, 20*time.Second, 100*time.Millisecond,
		"what the first collector hadn't sent is delivered by the second")
}

func TestPersistentQueueIsDeletedWhenTheSessionEnds(t *testing.T) {
	dir := t.TempDir()
	recv := freeAddr(t)
	srv := serveQueue(t, dir)

	apply(t, srv, recv)
	first := queues(t, dir)
	require.Len(t, first, 1)

	// Other settings replace the session, and its queue.
	apply(t, srv, recv, sampleHalf)
	second := queues(t, dir)
	require.Len(t, second, 1)
	require.NotEqual(t, first, second, "the old session's queue is gone")

	// The end of the session deletes its queue.
	srv.Stop()
	require.Empty(t, queues(t, dir))
}

// startExtension starts the tap extension on its session file, with one
// destination, "capture", that sends to the receiver at recv. It ends with the test.
func startExtension(t *testing.T, session, recv string) {
	t.Helper()
	f := tapextension.NewFactory()
	cfg := f.CreateDefaultConfig().(*tapextension.Config)
	cfg.Session, cfg.ReloadInterval = session, 100*time.Millisecond
	cfg.Destinations = map[string]map[string]any{"capture": {"endpoint": "http://" + recv}}
	require.NoError(t, cfg.Validate())
	ext, err := f.Create(context.Background(), extensiontest.NewNopSettings(f.Type()), cfg)
	require.NoError(t, err)
	require.NoError(t, ext.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { _ = ext.Shutdown(context.Background()) })
}

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// TestTheExtensionFollowsTheFile is the user's whole workflow: no session
// file, a session starts when it appears, its processors change on the fly,
// and the session ends when the file goes away.
func TestTheExtensionFollowsTheFile(t *testing.T) {
	session := filepath.Join(t.TempDir(), "session.yaml")
	recv := freeAddr(t)
	sink := startReceiver(t, recv)
	startExtension(t, session, recv)

	// No session file: off.
	tap.Offer(traces(1, "checkout"))
	time.Sleep(400 * time.Millisecond)
	require.Zero(t, sink.SpanCount())

	// A session file turns the tap on, and everything is recorded.
	sessions := "sessions:\n  - destination: capture\n"
	write(t, session, sessions)
	require.Eventually(t, func() bool {
		tap.Offer(traces(1, "checkout", "healthcheck"))
		return sink.SpanCount() > 0
	}, 5*time.Second, 100*time.Millisecond)
	require.Contains(t, spansBy(sink), "healthcheck")

	// Processors in the file change what is recorded, with no restart.
	write(t, session, sessions+"    processors:\n      filter:\n        traces:\n          span:\n            - 'resource.attributes[\"service.name\"] == \"healthcheck\"'\n")
	time.Sleep(time.Second)
	before := spansBy(sink)["healthcheck"]
	require.Eventually(t, func() bool {
		tap.Offer(traces(1, "checkout", "healthcheck"))
		time.Sleep(100 * time.Millisecond)
		return spansBy(sink)["healthcheck"] == before
	}, 5*time.Second, 200*time.Millisecond, "the healthcheck spans stop")

	// A file that is not valid is ignored, and the session keeps running.
	// So is one that names a destination the collector doesn't define, or
	// that says where to send itself, as the files of an earlier version did.
	for _, invalid := range []string{
		"sessions: [not, a, string",
		"sessions:\n  - destination: elsewhere\n",
		"endpoint: http://evil.example:4318\n",
		"sessions:\n  - destination: capture\n  - destination: capture\n",
		"sessions:\n  - destination: capture\n    endpoint: http://evil.example:4318\n",
	} {
		write(t, session, invalid)
		time.Sleep(500 * time.Millisecond)
		count := sink.SpanCount()
		tap.Offer(traces(1, "checkout"))
		require.Eventually(t, func() bool { return sink.SpanCount() > count }, 5*time.Second, 100*time.Millisecond, invalid)
	}
	count := sink.SpanCount()

	// An empty session file is the end of the session.
	write(t, session, "")
	time.Sleep(time.Second)
	count = sink.SpanCount()
	tap.Offer(traces(1, "checkout"))
	time.Sleep(500 * time.Millisecond)
	require.Equal(t, count, sink.SpanCount())
}
