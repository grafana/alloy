package tap

import (
	"context"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"go.uber.org/atomic"
)

const (
	// maxBufferBytes bounds the memory held by copies waiting to be processed.
	maxBufferBytes = 64 << 20
	queueLength    = 256
)

// active is the list of recordings, or nil when there is none: a push
// session, and a recording for each client of a pull destination. The tap
// processors only read it, so a dormant tap costs one atomic load per batch.
var (
	active   atomic.Pointer[[]*recording]
	activeMu sync.Mutex
)

// register adds r to the recordings that receive what the taps see.
func register(r *recording) {
	activeMu.Lock()
	defer activeMu.Unlock()
	var list []*recording
	if old := active.Load(); old != nil {
		list = append(list, *old...)
	}
	list = append(list, r)
	active.Store(&list)
}

// unregister removes r. The last one leaves the tap dormant.
func unregister(r *recording) {
	activeMu.Lock()
	defer activeMu.Unlock()
	old := active.Load()
	if old == nil {
		return
	}
	list := slices.DeleteFunc(slices.Clone(*old), func(x *recording) bool { return x == r })
	if len(list) == 0 {
		active.Store(nil)
		return
	}
	active.Store(&list)
}

// Offer hands a batch to every recording. It never changes td, never blocks,
// and never fails. Each recording copies what it takes, so a slow one drops
// only its own copy.
func Offer(td ptrace.Traces) {
	if list := active.Load(); list != nil {
		for _, r := range *list {
			r.offer(td)
		}
	}
}

type item struct {
	td   ptrace.Traces
	size int64
}

type recording struct {
	queue chan item
	next  consumer.Traces
	// summarize, when set, sees every batch before the processors, so it
	// describes all the traffic, not only what is kept.
	summarize func(ptrace.Traces)
	chain     *chain
	reader    *sdkmetric.ManualReader
	meters    *sdkmetric.MeterProvider

	seen, skipped, kept, bytesReceived atomic.Uint64
	bufferBytes                        atomic.Int64

	stopOnce sync.Once
	quit     chan struct{}
	done     chan struct{}
	sizer    ptrace.ProtoMarshaler
}

// newRecording builds the processors and starts the worker.
func newRecording(procs []Processor, next consumer.Traces) (*recording, error) {
	r := &recording{
		queue: make(chan item, queueLength),
		next:  next,
		quit:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	r.reader = sdkmetric.NewManualReader()
	r.meters = sdkmetric.NewMeterProvider(sdkmetric.WithReader(r.reader))
	sink, _ := consumer.NewTraces(r.sink)
	c, err := buildChain(context.Background(), procs, sink, r.meters)
	if err != nil {
		_ = r.meters.Shutdown(context.Background())
		return nil, err
	}
	r.chain = c
	go r.run()
	return r, nil
}

// offer copies td, if there is room, and queues it for the worker.
func (r *recording) offer(td ptrace.Traces) {
	spans := uint64(td.SpanCount())
	r.seen.Add(spans)
	size := int64(r.sizer.TracesSize(td))
	r.bytesReceived.Add(uint64(size))
	if r.bufferBytes.Load()+size > maxBufferBytes {
		r.skipped.Add(spans)
		return
	}
	cp := ptrace.NewTraces()
	td.CopyTo(cp)
	r.bufferBytes.Add(size)
	select {
	case r.queue <- item{td: cp, size: size}:
	default:
		r.bufferBytes.Add(-size)
		r.skipped.Add(spans)
	}
}

// sink receives what the processors keep, and hands it to the exporter, which
// queues it and retries.
func (r *recording) sink(ctx context.Context, td ptrace.Traces) error {
	spans := uint64(td.SpanCount())
	if spans == 0 {
		return nil
	}
	r.kept.Add(spans)
	return r.next.ConsumeTraces(ctx, td)
}

func (r *recording) run() {
	defer close(r.done)
	for {
		select {
		case it := <-r.queue:
			r.bufferBytes.Add(-it.size)
			if r.summarize != nil {
				r.summarize(it.td)
			}
			// A processor's errors are its own: a bad batch must not stop recording.
			_ = r.chain.first.ConsumeTraces(context.Background(), it.td)
		case <-r.quit:
			return
		}
	}
}

// stop ends the recording. Only the first call does anything.
func (r *recording) stop() {
	r.stopOnce.Do(func() {
		unregister(r)
		close(r.quit)
		<-r.done
		r.chain.shutdown(context.Background())
		_ = r.meters.Shutdown(context.Background())
	})
}

// Metrics returns what the recording reports about itself, as OTLP metrics, with
// the metrics of its processors. The counters are cumulative since the session
// started, so a reader works out rates between two points.
func (r *recording) metrics(instance string, started time.Time, exporterReader *sdkmetric.ManualReader) pmetric.Metrics {
	md := pmetric.NewMetrics()
	rm := md.ResourceMetrics().AppendEmpty()
	rm.Resource().Attributes().PutStr("service.name", "alloy-tap")
	rm.Resource().Attributes().PutStr("service.instance.id", instance)
	sm := rm.ScopeMetrics().AppendEmpty()
	sm.Scope().SetName("alloy.tap")
	now := pcommon.NewTimestampFromTime(time.Now())
	start := pcommon.NewTimestampFromTime(started)

	counter := func(name, unit string, v uint64) {
		m := sm.Metrics().AppendEmpty()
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
	counter("alloy.tap.spans.seen", "{span}", r.seen.Load())
	counter("alloy.tap.spans.skipped", "{span}", r.skipped.Load())
	counter("alloy.tap.spans.kept", "{span}", r.kept.Load())
	counter("alloy.tap.bytes.received", "By", r.bytesReceived.Load())

	g := sm.Metrics().AppendEmpty()
	g.SetName("alloy.tap.buffer.bytes")
	g.SetUnit("By")
	dp := g.SetEmptyGauge().DataPoints().AppendEmpty()
	dp.SetTimestamp(now)
	dp.SetIntValue(r.bufferBytes.Load())

	// The processors report their own metrics, and so does the exporter: what it
	// sent, what failed, and how full its queue is.
	addSDKMetrics(r.reader, sm.Metrics(), start, now)
	addSDKMetrics(exporterReader, sm.Metrics(), start, now)
	return md
}

// addSDKMetrics copies the metrics a component reports about itself, such as
// the items a processor received and sent, into the OTLP metrics. Each data
// point keeps its attributes, including the component's name.
func addSDKMetrics(reader *sdkmetric.ManualReader, out pmetric.MetricSlice, start, now pcommon.Timestamp) {
	if reader == nil {
		return
	}
	var rm metricdata.ResourceMetrics
	if err := reader.Collect(context.Background(), &rm); err != nil {
		return
	}
	add := func(name string, monotonic bool, point func(pmetric.NumberDataPoint), attrs attribute.Set) {
		m := out.AppendEmpty()
		m.SetName(name)
		var dp pmetric.NumberDataPoint
		if monotonic {
			sum := m.SetEmptySum()
			sum.SetIsMonotonic(true)
			sum.SetAggregationTemporality(pmetric.AggregationTemporalityCumulative)
			dp = sum.DataPoints().AppendEmpty()
			dp.SetStartTimestamp(start)
		} else {
			dp = m.SetEmptyGauge().DataPoints().AppendEmpty()
		}
		dp.SetTimestamp(now)
		point(dp)
		for _, kv := range attrs.ToSlice() {
			dp.Attributes().PutStr(string(kv.Key), kv.Value.String())
		}
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range data.DataPoints {
					add(m.Name, data.IsMonotonic, func(dp pmetric.NumberDataPoint) { dp.SetIntValue(p.Value) }, p.Attributes)
				}
			case metricdata.Sum[float64]:
				for _, p := range data.DataPoints {
					add(m.Name, data.IsMonotonic, func(dp pmetric.NumberDataPoint) { dp.SetDoubleValue(p.Value) }, p.Attributes)
				}
			// A histogram becomes the running total of what it recorded, as
			// "<name>_sum", for example the bytes the exporter queued. The
			// buckets aren't kept.
			case metricdata.Histogram[int64]:
				for _, p := range data.DataPoints {
					add(m.Name+"_sum", true, func(dp pmetric.NumberDataPoint) { dp.SetIntValue(p.Sum) }, p.Attributes)
				}
			case metricdata.Histogram[float64]:
				for _, p := range data.DataPoints {
					add(m.Name+"_sum", true, func(dp pmetric.NumberDataPoint) { dp.SetDoubleValue(p.Sum) }, p.Attributes)
				}
			case metricdata.Gauge[int64]:
				for _, p := range data.DataPoints {
					add(m.Name, false, func(dp pmetric.NumberDataPoint) { dp.SetIntValue(p.Value) }, p.Attributes)
				}
			case metricdata.Gauge[float64]:
				for _, p := range data.DataPoints {
					add(m.Name, false, func(dp pmetric.NumberDataPoint) { dp.SetDoubleValue(p.Value) }, p.Attributes)
				}
			}
		}
	}
}
