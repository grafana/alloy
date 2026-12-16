package tap

import (
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/ptrace"
)

// summary is what a test expects of one summary record.
type summary struct {
	spans, errors int64
	start, end    int64
	root          string // "service/span", or empty when the root isn't in the batch.
}

func summaries(t *testing.T, ld plog.Logs) map[pcommon.TraceID]summary {
	out := map[pcommon.TraceID]summary{}
	lrs := ld.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords()
	for i := range lrs.Len() {
		lr := lrs.At(i)
		a := lr.Attributes()
		get := func(k string) int64 { v, _ := a.Get(k); return v.Int() }
		s := summary{spans: get(SummarySpans), errors: get(SummaryErrors), start: get(SummaryStart), end: get(SummaryEnd)}
		if svc, ok := a.Get(SummaryRootService); ok {
			span, _ := a.Get(SummaryRootSpan)
			s.root = svc.Str() + "/" + span.Str()
		}
		bytes, _ := a.Get(SummaryBytes)
		require.Positive(t, bytes.Int(), "a summary has a size")
		out[lr.TraceID()] = s
	}
	return out
}

func TestSummarize(t *testing.T) {
	trace := func(b byte) pcommon.TraceID { return pcommon.TraceID{b} }
	type span struct {
		service    string
		trace      byte
		parent     bool
		start, end int64
		err        bool
	}
	for name, tc := range map[string]struct {
		spans []span
		want  map[pcommon.TraceID]summary
	}{
		"empty": {},
		"one trace, root and child": {
			spans: []span{{service: "api", trace: 1, start: 10, end: 50}, {service: "db", trace: 1, parent: true, start: 20, end: 30, err: true}},
			want:  map[pcommon.TraceID]summary{trace(1): {spans: 2, errors: 1, start: 10, end: 50, root: "api/op"}},
		},
		"the root isn't in this batch": {
			spans: []span{{service: "db", trace: 1, parent: true, start: 20, end: 30}, {service: "db", trace: 1, parent: true, start: 5, end: 60}},
			want:  map[pcommon.TraceID]summary{trace(1): {spans: 2, start: 5, end: 60}},
		},
		"two traces across resources": {
			spans: []span{{service: "api", trace: 1, start: 1, end: 2}, {service: "web", trace: 2, start: 3, end: 4}, {service: "api", trace: 2, parent: true, start: 3, end: 5}},
			want: map[pcommon.TraceID]summary{
				trace(1): {spans: 1, start: 1, end: 2, root: "api/op"},
				trace(2): {spans: 2, start: 3, end: 5, root: "web/op"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			td := ptrace.NewTraces()
			for i, s := range tc.spans {
				rs := td.ResourceSpans().AppendEmpty()
				rs.Resource().Attributes().PutStr("service.name", s.service)
				sp := rs.ScopeSpans().AppendEmpty().Spans().AppendEmpty()
				sp.SetTraceID(trace(s.trace))
				sp.SetSpanID(pcommon.SpanID{byte(i + 1)})
				if s.parent {
					sp.SetParentSpanID(pcommon.SpanID{0xff})
				}
				sp.SetName("op")
				sp.Attributes().PutStr("http.route", "/checkout")
				sp.SetStartTimestamp(pcommon.Timestamp(s.start))
				sp.SetEndTimestamp(pcommon.Timestamp(s.end))
				if s.err {
					sp.Status().SetCode(ptrace.StatusCodeError)
				}
			}
			ld := Summarize(td, "instance-1")
			if len(tc.want) == 0 {
				require.Zero(t, ld.LogRecordCount())
				return
			}
			require.Equal(t, tc.want, summaries(t, ld))
			res := ld.ResourceLogs().At(0).Resource().Attributes()
			name, _ := res.Get("service.name")
			require.Equal(t, "alloy-tap", name.Str(), "the records are the tap's, not the application's")
		})
	}
}
