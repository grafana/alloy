package tap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"go.uber.org/atomic"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// MaxClients is how many clients a pull destination serves at once. Each has
// its own recording, with its own buffer, so this bounds the memory the
// clients of a destination can use.
const MaxClients = 4

// Listener is the gRPC server of a pull destination. A client connects, sends
// what it wants to record, and receives the copy on the same stream. The
// listener serves clients only while the session file names its destination.
type Listener struct {
	dest      Destination
	logger    *zap.Logger
	telemetry component.TelemetrySettings
	instance  string
	// StatsInterval is how often each client receives the tap's statistics. A
	// field so tests can shorten it.
	StatsInterval time.Duration

	srv  *grpc.Server
	addr net.Addr
	done chan struct{}

	mu       sync.Mutex
	enabled  bool
	defaults []Processor
	clients  map[*client]struct{}
}

// NewListener creates the listener of a pull destination. It listens once
// started.
func NewListener(dest Destination, telemetry component.TelemetrySettings) (*Listener, error) {
	if !dest.IsPull() {
		return nil, fmt.Errorf("destination %q is not a pull destination", dest.Name)
	}
	instance, _ := os.Hostname()
	logger := telemetry.Logger
	if logger == nil {
		logger = zap.NewNop()
	}
	return &Listener{
		dest:          dest,
		logger:        logger.With(zap.String("destination", dest.Name)),
		telemetry:     telemetry,
		instance:      instance,
		StatsInterval: statsInterval,
		clients:       map[*client]struct{}{},
	}, nil
}

// Name is the name of the listener's destination.
func (l *Listener) Name() string { return l.dest.Name }

// Addr is the address the listener listens on, once started.
func (l *Listener) Addr() net.Addr { return l.addr }

// Start listens, with the stock gRPC server settings of the destination: TLS,
// authentication through the collector's auth extensions, keepalive...
func (l *Listener) Start(ctx context.Context, host component.Host) error {
	srv, err := l.dest.Listen.ToServer(ctx, host.GetExtensions(), l.telemetry,
		configgrpc.WithGrpcServerOption(grpc.ForceServerCodec(Codec{})))
	if err != nil {
		return fmt.Errorf("destination %q: %w", l.dest.Name, err)
	}
	srv.RegisterService(&grpc.ServiceDesc{
		ServiceName: ServiceName,
		HandlerType: (*any)(nil),
		Streams: []grpc.StreamDesc{{
			StreamName:    MethodSession,
			Handler:       func(_ any, stream grpc.ServerStream) error { return l.serve(stream) },
			ServerStreams: true,
			ClientStreams: true,
		}},
	}, l)
	ln, err := l.dest.Listen.NetAddr.Listen(ctx)
	if err != nil {
		return fmt.Errorf("destination %q: listen on %s: %w", l.dest.Name, l.dest.Endpoint(), err)
	}
	l.srv, l.addr, l.done = srv, ln.Addr(), make(chan struct{})
	go func() {
		defer close(l.done)
		if err := srv.Serve(ln); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			l.logger.Error("the tap's listener stopped", zap.Error(err))
		}
	}()
	l.logger.Info("the tap listens for clients", zap.String("endpoint", ln.Addr().String()))
	return nil
}

// Close ends every client's stream and stops listening.
func (l *Listener) Close() {
	l.Disable()
	if l.srv == nil {
		return
	}
	l.srv.Stop()
	<-l.done
}

// Enable lets clients stream, with these processors for the clients that
// don't send their own. The clients that use the defaults start a new
// recording when the defaults change.
func (l *Listener) Enable(defaults []Processor) {
	l.mu.Lock()
	changed := !l.enabled || processorsKey(l.defaults) != processorsKey(defaults)
	l.enabled, l.defaults = true, defaults
	var update []*client
	for c := range l.clients {
		if !c.custom.Load() {
			update = append(update, c)
		}
	}
	l.mu.Unlock()
	if !changed {
		return
	}
	for _, c := range update {
		if err := c.useDefaults(defaults); err != nil {
			c.cancel(status.Errorf(codes.InvalidArgument, "the session file's processors are not valid: %v", err))
		}
	}
}

// Disable ends every client's stream, and refuses new ones, because the
// session file no longer names the destination.
func (l *Listener) Disable() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.enabled = false
	for c := range l.clients {
		c.cancel(status.Error(codes.Unavailable, "the session ended: the session file doesn't name this destination"))
	}
}

// serve is one client's stream, from its first Configure to its end.
func (l *Listener) serve(stream grpc.ServerStream) error {
	ctx, cancel := context.WithCancelCause(stream.Context())
	defer cancel(nil)
	c := &client{l: l, stream: stream, cancel: cancel, started: time.Now()}

	l.mu.Lock()
	switch {
	case !l.enabled:
		l.mu.Unlock()
		return status.Errorf(codes.FailedPrecondition, "no session: the session file doesn't name the destination %q", l.dest.Name)
	case len(l.clients) >= MaxClients:
		l.mu.Unlock()
		return status.Errorf(codes.ResourceExhausted, "the destination %q already serves %d clients", l.dest.Name, MaxClients)
	}
	l.clients[c] = struct{}{}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.clients, c)
		l.mu.Unlock()
		c.stop()
		l.logger.Info("a client of the tap left", zap.Uint64("spans_sent", c.sentSpans.Load()))
	}()

	frames := make(chan *Frame)
	recvErr := make(chan error, 1)
	go func() {
		for {
			f := new(Frame)
			if err := stream.RecvMsg(f); err != nil {
				recvErr <- err
				return
			}
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()

	configured := false
	for {
		select {
		case <-ctx.Done():
			if st, ok := status.FromError(context.Cause(ctx)); ok && st.Code() != codes.OK {
				return st.Err()
			}
			return status.FromContextError(ctx.Err()).Err()
		case err := <-recvErr:
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		case f := <-frames:
			if f.Tag != TagConfigure {
				return status.Errorf(codes.InvalidArgument, "a client sends only Configure frames (tag %d), not tag %d", TagConfigure, f.Tag)
			}
			var cfg Configure
			if err := json.Unmarshal(f.Payload, &cfg); err != nil {
				return status.Errorf(codes.InvalidArgument, "Configure is not valid JSON: %v", err)
			}
			if err := c.configure(cfg); err != nil {
				return status.Errorf(codes.InvalidArgument, "Configure is not valid: %v", err)
			}
			if !configured {
				configured = true
				l.logger.Info("a client of the tap started a stream", zap.Bool("summaries", cfg.Summaries), zap.Bool("own_processors", len(cfg.Processors) > 0))
				go c.report(ctx)
			}
		}
	}
}

// client is one stream of a pull destination: its own recording, whose
// buffer is the client's, so a slow client drops only its own copy.
type client struct {
	l       *Listener
	stream  grpc.ServerStream
	cancel  context.CancelCauseFunc
	started time.Time

	sendMu sync.Mutex

	recMu     sync.Mutex
	rec       *recording
	summaries bool
	custom    atomic.Bool

	sentSpans, sentSummaries atomic.Uint64
}

// configure applies what the client asked for. Without processors of its own,
// the client uses the session file's.
func (c *client) configure(cfg Configure) error {
	c.custom.Store(len(cfg.Processors) > 0)
	procs := ProcessorsFromMap(cfg.Processors)
	if !c.custom.Load() {
		c.l.mu.Lock()
		procs = c.l.defaults
		c.l.mu.Unlock()
	}
	return c.start(procs, cfg.Summaries)
}

func (c *client) useDefaults(procs []Processor) error {
	c.recMu.Lock()
	summaries := c.summaries
	c.recMu.Unlock()
	return c.start(procs, summaries)
}

// start replaces the client's recording. If the processors aren't valid, the
// recording that runs keeps running.
func (c *client) start(procs []Processor, summaries bool) error {
	c.recMu.Lock()
	defer c.recMu.Unlock()
	rec, err := newRecording(procs, consumer.Traces(tracesFunc(c.sendTraces)))
	if err != nil {
		return err
	}
	if summaries {
		rec.summarize = c.sendSummaries
	}
	if c.rec != nil {
		c.rec.stop()
	}
	c.rec, c.summaries = rec, summaries
	register(rec)
	return nil
}

func (c *client) stop() {
	c.recMu.Lock()
	defer c.recMu.Unlock()
	if c.rec != nil {
		c.rec.stop()
	}
}

// send writes one frame. gRPC's flow control makes it wait while the client
// is behind, which only holds up this client's recording: its buffer fills,
// and the tap drops, and counts, what doesn't fit.
func (c *client) send(tag Tag, payload []byte) error {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	if err := c.stream.SendMsg(&Frame{Tag: tag, Payload: payload}); err != nil {
		c.cancel(err)
		return err
	}
	return nil
}

func (c *client) sendTraces(_ context.Context, td ptrace.Traces) error {
	b, err := ptraceotlp.NewExportRequestFromTraces(td).MarshalProto()
	if err != nil {
		return err
	}
	if err := c.send(TagTraces, b); err != nil {
		return err
	}
	c.sentSpans.Add(uint64(td.SpanCount()))
	return nil
}

func (c *client) sendSummaries(td ptrace.Traces) {
	ld := Summarize(td, c.l.instance)
	if ld.LogRecordCount() == 0 {
		return
	}
	b, err := plogotlp.NewExportRequestFromLogs(ld).MarshalProto()
	if err != nil {
		return
	}
	if c.send(TagLogs, b) == nil {
		c.sentSummaries.Add(uint64(ld.LogRecordCount()))
	}
}

// report sends the tap's statistics for this client now, so the client
// knows at once that the stream works, and then every StatsInterval until its
// stream ends.
func (c *client) report(ctx context.Context) {
	t := time.NewTicker(c.l.StatsInterval)
	defer t.Stop()
	for {
		c.sendStats()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (c *client) sendStats() {
	c.recMu.Lock()
	rec := c.rec
	c.recMu.Unlock()
	if rec == nil {
		return
	}
	md := rec.metrics(c.l.instance, c.started, nil)
	ms := md.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics()
	now := pcommon.NewTimestampFromTime(time.Now())
	start := pcommon.NewTimestampFromTime(c.started)
	addCounter(ms, "alloy.tap.spans.sent", "{span}", c.sentSpans.Load(), start, now)
	addCounter(ms, "alloy.tap.summaries.sent", "{trace}", c.sentSummaries.Load(), start, now)
	b, err := pmetricotlp.NewExportRequestFromMetrics(md).MarshalProto()
	if err == nil {
		_ = c.send(TagMetrics, b)
	}
}

func addCounter(ms pmetric.MetricSlice, name, unit string, v uint64, start, now pcommon.Timestamp) {
	m := ms.AppendEmpty()
	m.SetName(name)
	m.SetUnit(unit)
	sum := m.SetEmptySum()
	sum.SetIsMonotonic(true)
	sum.SetAggregationTemporality(pmetric.AggregationTemporalityCumulative)
	dp := sum.DataPoints().AppendEmpty()
	dp.SetStartTimestamp(start)
	dp.SetTimestamp(now)
	dp.SetIntValue(int64(v))
}

// tracesFunc is a consumer of traces, from a function.
type tracesFunc func(context.Context, ptrace.Traces) error

func (f tracesFunc) ConsumeTraces(ctx context.Context, td ptrace.Traces) error { return f(ctx, td) }
func (tracesFunc) Capabilities() consumer.Capabilities                         { return consumer.Capabilities{} }
