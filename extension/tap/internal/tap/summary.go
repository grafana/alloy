package tap

import (
	"time"

	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// The attributes of a summary record. A record is one trace as seen in one
// batch on one instance: the instance never knows when a trace ends, so a
// trace whose spans come in several batches, or on several instances, has
// several records, which a reader adds up by trace ID.
const (
	SummaryScope       = "alloy.tap.summary"
	SummaryEventName   = "alloy.tap.trace_summary"
	SummarySpans       = "spans"
	SummaryBytes       = "bytes"
	SummaryErrors      = "errors"
	SummaryStart       = "start_unix_nano"
	SummaryEnd         = "end_unix_nano"
	SummaryRootService = "root_service"
	SummaryRootSpan    = "root_span"
)

type partial struct {
	id                    pcommon.TraceID
	spans, bytes, errors  int64
	start, end            pcommon.Timestamp
	rootService, rootSpan string
	hasRoot               bool
}

// Summarize groups the spans of td by trace, and returns one log record for
// each trace: its spans, their estimated size, its errors, its earliest start
// and latest end, and its root service and root span when the root is in td.
// The log record's trace ID is the trace's. It keeps no state.
func Summarize(td ptrace.Traces, instance string) plog.Logs {
	var order []*partial
	byID := map[pcommon.TraceID]*partial{}

	rss := td.ResourceSpans()
	for i := range rss.Len() {
		rs := rss.At(i)
		service := ""
		if v, ok := rs.Resource().Attributes().Get("service.name"); ok {
			service = v.AsString()
		}
		sss := rs.ScopeSpans()
		for j := range sss.Len() {
			spans := sss.At(j).Spans()
			for k := range spans.Len() {
				span := spans.At(k)
				p := byID[span.TraceID()]
				if p == nil {
					p = &partial{id: span.TraceID(), start: span.StartTimestamp(), end: span.EndTimestamp()}
					byID[span.TraceID()] = p
					order = append(order, p)
				}
				p.spans++
				p.bytes += spanSize(span)
				if span.Status().Code() == ptrace.StatusCodeError {
					p.errors++
				}
				p.start = min(p.start, span.StartTimestamp())
				p.end = max(p.end, span.EndTimestamp())
				if span.ParentSpanID().IsEmpty() {
					p.hasRoot, p.rootService, p.rootSpan = true, service, span.Name()
				}
			}
		}
	}

	ld := plog.NewLogs()
	if len(order) == 0 {
		return ld
	}
	rl := ld.ResourceLogs().AppendEmpty()
	rl.Resource().Attributes().PutStr("service.name", "alloy-tap")
	rl.Resource().Attributes().PutStr("service.instance.id", instance)
	sl := rl.ScopeLogs().AppendEmpty()
	sl.Scope().SetName(SummaryScope)
	now := pcommon.NewTimestampFromTime(time.Now())
	for _, p := range order {
		lr := sl.LogRecords().AppendEmpty()
		lr.SetEventName(SummaryEventName)
		lr.SetTraceID(p.id)
		lr.SetTimestamp(p.start)
		lr.SetObservedTimestamp(now)
		a := lr.Attributes()
		a.PutInt(SummarySpans, p.spans)
		a.PutInt(SummaryBytes, p.bytes)
		a.PutInt(SummaryErrors, p.errors)
		a.PutInt(SummaryStart, int64(p.start))
		a.PutInt(SummaryEnd, int64(p.end))
		if p.hasRoot {
			a.PutStr(SummaryRootService, p.rootService)
			a.PutStr(SummaryRootSpan, p.rootSpan)
		}
	}
	return ld
}

// spanSize estimates the encoded size of a span, without encoding it: a fixed
// part for its IDs, times, kind and status, plus its text. The resource and
// scope, which a batch shares between spans, aren't counted.
func spanSize(span ptrace.Span) int64 {
	const fixed = 16 + 8 + 8 + 8 + 8 + 4 + 8 // IDs, parent, times, kind, status, framing
	n := int64(fixed + len(span.Name()) + len(span.TraceState().AsRaw()) + len(span.Status().Message()))
	n += attributesSize(span.Attributes())
	events := span.Events()
	for i := range events.Len() {
		n += 8 + 8 + int64(len(events.At(i).Name())) + attributesSize(events.At(i).Attributes())
	}
	links := span.Links()
	for i := range links.Len() {
		n += 16 + 8 + 8 + attributesSize(links.At(i).Attributes())
	}
	return n
}

func attributesSize(m pcommon.Map) int64 {
	var n int64
	for k, v := range m.All() {
		n += 4 + int64(len(k)) + valueSize(v)
	}
	return n
}

func valueSize(v pcommon.Value) int64 {
	switch v.Type() {
	case pcommon.ValueTypeStr:
		return 2 + int64(len(v.Str()))
	case pcommon.ValueTypeBytes:
		return 2 + int64(v.Bytes().Len())
	case pcommon.ValueTypeMap:
		return 2 + attributesSize(v.Map())
	case pcommon.ValueTypeSlice:
		var n int64 = 2
		s := v.Slice()
		for i := range s.Len() {
			n += valueSize(s.At(i))
		}
		return n
	default:
		return 9 // A number or a bool, and its tag.
	}
}
