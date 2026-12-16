package tap

import (
	"context"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

// batch builds n traces for each service, with two spans each: a root, and a
// child with an error.
func batch(n int, services ...string) ptrace.Traces {
	td := ptrace.NewTraces()
	for _, service := range services {
		rs := td.ResourceSpans().AppendEmpty()
		rs.Resource().Attributes().PutStr("service.name", service)
		ss := rs.ScopeSpans().AppendEmpty()
		for i := range n {
			var id pcommon.TraceID
			copy(id[:], service)
			id[15], id[14] = byte(i), byte(i>>8)
			root := ss.Spans().AppendEmpty()
			root.SetTraceID(id)
			root.SetSpanID(pcommon.SpanID{byte(i), 1})
			root.SetName("root")
			child := ss.Spans().AppendEmpty()
			child.SetTraceID(id)
			child.SetSpanID(pcommon.SpanID{byte(i), 2})
			child.SetParentSpanID(root.SpanID())
			child.SetName("child")
			child.Status().SetCode(ptrace.StatusCodeError)
		}
	}
	return td
}

// listen starts a pull destination on a free port, enabled without default
// processors, unless enabled is false.
func listen(t *testing.T, enabled bool) *Listener {
	t.Helper()
	d, err := NewDestination("laptop", map[string]any{"listen": map[string]any{"endpoint": "127.0.0.1:0"}})
	require.NoError(t, err)
	l, err := NewListener(d, componenttest.NewNopTelemetrySettings())
	require.NoError(t, err)
	l.StatsInterval = 100 * time.Millisecond
	require.NoError(t, l.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(l.Close)
	if enabled {
		l.Enable(nil)
	}
	return l
}

// testClient is a client of a listener, which records what it receives.
type testClient struct {
	stream grpc.ClientStream
	done   chan struct{}

	mu      sync.Mutex
	spans   map[string]int // By service.
	records int
	metrics map[string]int64
	err     error
}

// connect opens a stream and sends cfg. Unless stalled, it reads everything.
func connect(t *testing.T, l *Listener, cfg Configure, stalled bool) *testClient {
	t.Helper()
	conn, err := grpc.NewClient(l.Addr().String(),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.ForceCodec(Codec{})))
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() { cancel(); _ = conn.Close() })
	stream, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true, ClientStreams: true}, FullMethodSession)
	require.NoError(t, err)
	c := &testClient{stream: stream, done: make(chan struct{}), spans: map[string]int{}, metrics: map[string]int64{}}
	c.configure(t, cfg)
	if stalled {
		return c
	}
	go func() {
		defer close(c.done)
		for {
			var f Frame
			if err := stream.RecvMsg(&f); err != nil {
				c.mu.Lock()
				c.err = err
				c.mu.Unlock()
				return
			}
			c.receive(t, f)
		}
	}()
	return c
}

func (c *testClient) configure(t *testing.T, cfg Configure) {
	t.Helper()
	b, err := json.Marshal(cfg)
	require.NoError(t, err)
	require.NoError(t, c.stream.SendMsg(&Frame{Tag: TagConfigure, Payload: b}))
}

func (c *testClient) receive(t *testing.T, f Frame) {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch f.Tag {
	case TagTraces:
		req := ptraceotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(f.Payload))
		rss := req.Traces().ResourceSpans()
		for i := range rss.Len() {
			svc, _ := rss.At(i).Resource().Attributes().Get("service.name")
			for j := range rss.At(i).ScopeSpans().Len() {
				c.spans[svc.Str()] += rss.At(i).ScopeSpans().At(j).Spans().Len()
			}
		}
	case TagLogs:
		req := plogotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(f.Payload))
		c.records += req.Logs().LogRecordCount()
	case TagMetrics:
		req := pmetricotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(f.Payload))
		ms := req.Metrics().ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics()
		for i := range ms.Len() {
			if m := ms.At(i); m.Type() == pmetric.MetricTypeSum && m.Sum().DataPoints().Len() > 0 {
				c.metrics[m.Name()] = m.Sum().DataPoints().At(0).IntValue()
			}
		}
	}
}

func (c *testClient) snapshot() (map[string]int, int, map[string]int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	spans := map[string]int{}
	for k, v := range c.spans {
		spans[k] = v
	}
	metrics := map[string]int64{}
	for k, v := range c.metrics {
		metrics[k] = v
	}
	return spans, c.records, metrics
}

// waitRecordings waits until n recordings receive what the taps see.
func waitRecordings(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		list := active.Load()
		return (list == nil && n == 0) || (list != nil && len(*list) == n)
	}, 5*time.Second, 10*time.Millisecond)
}

var dropHealthcheck = map[string]map[string]any{"filter": {
	"error_mode": "ignore",
	"traces":     map[string]any{"span": []any{`resource.attributes["service.name"] == "healthcheck"`}},
}}

func TestEachClientGetsWhatItAsksFor(t *testing.T) {
	l := listen(t, true)
	all := connect(t, l, Configure{Summaries: true}, false)
	noHealthcheck := connect(t, l, Configure{Processors: dropHealthcheck}, false)
	waitRecordings(t, 2)

	Offer(batch(5, "checkout", "healthcheck"))
	require.Eventually(t, func() bool {
		a, records, metrics := all.snapshot()
		b, _, _ := noHealthcheck.snapshot()
		return a["checkout"] == 10 && a["healthcheck"] == 10 && records == 10 && b["checkout"] == 10 &&
			metrics["alloy.tap.spans.sent"] == 20 && metrics["alloy.tap.summaries.sent"] == 10
	}, 5*time.Second, 20*time.Millisecond)

	b, records, _ := noHealthcheck.snapshot()
	require.NotContains(t, b, "healthcheck")
	require.Zero(t, records, "no summaries unless the client asks for them")
}

func TestConfigureDuringAStreamChangesWhatIsRecorded(t *testing.T) {
	l := listen(t, true)
	c := connect(t, l, Configure{}, false)
	waitRecordings(t, 1)
	Offer(batch(1, "checkout", "healthcheck"))
	require.Eventually(t, func() bool { s, _, _ := c.snapshot(); return s["healthcheck"] == 2 }, 5*time.Second, 20*time.Millisecond)

	old := (*active.Load())[0]
	c.configure(t, Configure{Processors: dropHealthcheck})
	waitReplaced(t, old)
	Offer(batch(1, "checkout", "healthcheck"))
	require.Eventually(t, func() bool { s, _, _ := c.snapshot(); return s["checkout"] == 4 }, 5*time.Second, 20*time.Millisecond)
	s, _, _ := c.snapshot()
	require.Equal(t, 2, s["healthcheck"], "the new processors drop the healthcheck spans")
}

// waitReplaced waits until old no longer receives what the taps see, and a
// recording replaced it.
func waitReplaced(t *testing.T, old *recording) {
	t.Helper()
	require.Eventually(t, func() bool {
		list := active.Load()
		return list != nil && !slices.Contains(*list, old)
	}, 5*time.Second, 10*time.Millisecond)
}

func TestTheSessionFileDefaultsApplyToClientsWithoutTheirOwn(t *testing.T) {
	l := listen(t, true)
	own := connect(t, l, Configure{Processors: map[string]map[string]any{"probabilistic_sampler": {"sampling_percentage": 100}}}, false)
	defaults := connect(t, l, Configure{}, false)
	waitRecordings(t, 2)

	// The session file changes its processors: only the client that has none
	// of its own follows.
	var old *recording
	l.mu.Lock()
	for c := range l.clients {
		if !c.custom.Load() {
			c.recMu.Lock()
			old = c.rec
			c.recMu.Unlock()
		}
	}
	l.mu.Unlock()
	l.Enable(ProcessorsFromMap(dropHealthcheck))
	waitReplaced(t, old)
	Offer(batch(1, "checkout", "healthcheck"))
	require.Eventually(t, func() bool {
		a, _, _ := own.snapshot()
		b, _, _ := defaults.snapshot()
		return a["healthcheck"] == 2 && b["checkout"] == 2
	}, 5*time.Second, 20*time.Millisecond)
	b, _, _ := defaults.snapshot()
	require.NotContains(t, b, "healthcheck")
}

func TestClientsThatCantStream(t *testing.T) {
	notJSON := func(t *testing.T, c *testClient) {
		require.NoError(t, c.stream.SendMsg(&Frame{Tag: TagConfigure, Payload: []byte("{")}))
	}
	traces := func(t *testing.T, c *testClient) {
		require.NoError(t, c.stream.SendMsg(&Frame{Tag: TagTraces, Payload: nil}))
	}
	for name, tc := range map[string]struct {
		enabled bool
		cfg     Configure
		then    func(*testing.T, *testClient)
		code    codes.Code
	}{
		"no session":         {enabled: false, code: codes.FailedPrecondition},
		"unknown processor":  {enabled: true, cfg: Configure{Processors: map[string]map[string]any{"transform": {}}}, code: codes.InvalidArgument},
		"invalid OTTL":       {enabled: true, cfg: Configure{Processors: map[string]map[string]any{"filter": {"traces": map[string]any{"span": []any{"not ("}}}}}, code: codes.InvalidArgument},
		"Configure not JSON": {enabled: true, then: notJSON, code: codes.InvalidArgument},
		"sends spans":        {enabled: true, then: traces, code: codes.InvalidArgument},
	} {
		t.Run(name, func(t *testing.T) {
			l := listen(t, tc.enabled)
			c := connect(t, l, tc.cfg, false)
			if tc.then != nil {
				tc.then(t, c)
			}
			<-c.done
			require.Equal(t, tc.code, status.Code(c.err), c.err)
		})
	}
}

func TestTooManyClientsAreRefused(t *testing.T) {
	l := listen(t, true)
	for range MaxClients {
		connect(t, l, Configure{}, false)
	}
	waitRecordings(t, MaxClients)
	extra := connect(t, l, Configure{}, false)
	<-extra.done
	require.Equal(t, codes.ResourceExhausted, status.Code(extra.err))
}

func TestTheEndOfTheSessionEndsTheStreams(t *testing.T) {
	l := listen(t, true)
	c := connect(t, l, Configure{}, false)
	waitRecordings(t, 1)
	l.Disable()
	<-c.done
	require.Equal(t, codes.Unavailable, status.Code(c.err))
	waitRecordings(t, 0) // The tap is dormant again.
}

func TestASlowClientDropsOnlyItsOwnCopy(t *testing.T) {
	l := listen(t, true)
	stalled := connect(t, l, Configure{}, true) // Never reads.
	reader := connect(t, l, Configure{}, false)
	waitRecordings(t, 2)

	const batches = 2 * queueLength
	big := batch(200, "checkout")
	start := time.Now()
	for range batches {
		Offer(big)
	}
	require.Less(t, time.Since(start), 5*time.Second, "the pipeline never waits for a client")

	require.Eventually(t, func() bool { s, _, _ := reader.snapshot(); return s["checkout"] == batches*400 }, 30*time.Second, 50*time.Millisecond,
		"the client that reads gets everything")
	_ = stalled
	var skipped uint64
	for _, r := range *active.Load() {
		skipped += r.skipped.Load()
	}
	require.Positive(t, skipped, "the stalled client's recording dropped what didn't fit in its buffer")
}
