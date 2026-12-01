package lokiotlp_test

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokiotlp"
)

// These tests show that, with the round-trip options, Loki data that goes to
// OpenTelemetry and back is unchanged, and that the default options keep what
// otelcol.receiver.loki and otelcol.exporter.loki have always done.

var (
	roundTripLogs  = lokiotlp.RoundTripLogs
	roundTripEntry = lokiotlp.RoundTripEntries

	// The defaults of otelcol.receiver.loki and otelcol.exporter.loki.
	defaultLogs  = lokiotlp.LogsOptions{LogFileAttributes: true}
	defaultEntry = lokiotlp.EntryOptions{}
)

type stream struct {
	Labels  model.LabelSet
	Entries []push.Entry
}

func batchOf(streams ...stream) loki.Batch {
	b := loki.NewBatch()
	for _, s := range streams {
		b.Add(loki.NewStream(s.Labels, s.Entries...))
	}
	return b
}

// fromLogs converts every record back, the way otelcol.exporter.loki does.
func fromLogs(t *testing.T, opts lokiotlp.EntryOptions, ld plog.Logs) []loki.Entry {
	t.Helper()
	var out []loki.Entry
	opts.FromLogs(ld, func(e loki.Entry, err error) {
		require.NoError(t, err)
		// Only the instant is sent to Loki; the translator returns local time.
		e.Timestamp = e.Timestamp.UTC()
		out = append(out, e)
	})
	return out
}

func entriesOf(streams []stream) []loki.Entry {
	var out []loki.Entry
	for _, s := range streams {
		for _, e := range s.Entries {
			out = append(out, loki.Entry{Labels: s.Labels, Entry: e})
		}
	}
	return out
}

func requireRoundTrip(t *testing.T, streams []stream) {
	t.Helper()
	require.Equal(t, entriesOf(streams), fromLogs(t, roundTripEntry, roundTripLogs.BatchToLogs(batchOf(streams...))))
}

func TestRoundTrip(t *testing.T) {
	ts := time.Unix(1700000000, 123456789).UTC()

	tests := map[string][]stream{
		"simple": {{
			Labels:  model.LabelSet{"job": "app", "env": "prod"},
			Entries: []push.Entry{{Timestamp: ts, Line: "hello"}},
		}},
		"filename label gets no extra attributes": {{
			Labels:  model.LabelSet{"job": "app", "filename": "/var/log/app.log"},
			Entries: []push.Entry{{Timestamp: ts, Line: "hello"}},
		}},
		"no labels": {{
			Labels:  model.LabelSet{},
			Entries: []push.Entry{{Timestamp: ts, Line: "hello"}},
		}},
		"empty line": {{
			Labels:  model.LabelSet{"job": "app"},
			Entries: []push.Entry{{Timestamp: ts, Line: ""}},
		}},
		"structured metadata keeps its order": {{
			Labels: model.LabelSet{"job": "app"},
			Entries: []push.Entry{{
				Timestamp:          ts,
				Line:               "hello",
				StructuredMetadata: push.LabelsAdapter{{Name: "zeta", Value: "1"}, {Name: "alpha", Value: "2"}},
			}},
		}},
		"structured metadata with the same name as a label": {{
			Labels: model.LabelSet{"job": "app"},
			Entries: []push.Entry{{
				Timestamp:          ts,
				Line:               "hello",
				StructuredMetadata: push.LabelsAdapter{{Name: "job", Value: "other"}},
			}},
		}},
		"JSON line is not rewritten": {{
			Labels:  model.LabelSet{"job": "app"},
			Entries: []push.Entry{{Timestamp: ts, Line: `{"msg":"hi","n":1}`}},
		}},
		"multi-line and unicode": {{
			Labels:  model.LabelSet{"job": "app"},
			Entries: []push.Entry{{Timestamp: ts, Line: "a\nb\tc é 日本"}},
		}},
		"several streams and entries": {
			{
				Labels:  model.LabelSet{"job": "a"},
				Entries: []push.Entry{{Timestamp: ts, Line: "1"}, {Timestamp: ts.Add(time.Nanosecond), Line: "2"}},
			},
			{
				Labels:  model.LabelSet{"job": "b"},
				Entries: []push.Entry{{Timestamp: ts, Line: "3"}},
			},
		},
	}

	for name, streams := range tests {
		t.Run(name, func(t *testing.T) { requireRoundTrip(t, streams) })
	}
}

func TestRoundTripRandom(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	randStr := func(maxLen int) string {
		b := make([]rune, rng.Intn(maxLen))
		for i := range b {
			b[i] = rune(rng.Intn(0x2FF) + 1)
		}
		return string(b)
	}

	for i := range 200 {
		var streams []stream
		for s := range 1 + rng.Intn(4) {
			labels := model.LabelSet{model.LabelName(fmt.Sprintf("l%d", s)): model.LabelValue(randStr(8))}
			var entries []push.Entry
			for range 1 + rng.Intn(5) {
				e := push.Entry{Timestamp: time.Unix(0, 1+rng.Int63n(1<<62)).UTC(), Line: randStr(40)}
				for m := range rng.Intn(3) {
					e.StructuredMetadata = append(e.StructuredMetadata, push.LabelAdapter{Name: fmt.Sprintf("sm%d", m), Value: randStr(10)})
				}
				entries = append(entries, e)
			}
			streams = append(streams, stream{Labels: labels, Entries: entries})
		}
		t.Run(fmt.Sprint(i), func(t *testing.T) { requireRoundTrip(t, streams) })
	}
}

// A processor's change shows up as exactly that change in Loki.
func TestRoundTrip_ProcessorChanges(t *testing.T) {
	ts := time.Unix(1700000000, 0).UTC()
	in := []stream{{
		Labels:  model.LabelSet{"job": "app"},
		Entries: []push.Entry{{Timestamp: ts, Line: "hello", StructuredMetadata: push.LabelsAdapter{{Name: "pod", Value: "p1"}}}},
	}}

	ld := roundTripLogs.BatchToLogs(batchOf(in...))
	// What a transform processor setting an attribute would do.
	ld.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Attributes().PutStr("team", "a")

	require.Equal(t, []loki.Entry{{
		Labels: model.LabelSet{"job": "app"},
		Entry: push.Entry{
			Timestamp:          ts,
			Line:               "hello",
			StructuredMetadata: push.LabelsAdapter{{Name: "pod", Value: "p1"}, {Name: "team", Value: "a"}},
		},
	}}, fromLogs(t, roundTripEntry, ld))
}

// A known limit: the translator normalizes label names, as
// otelcol.exporter.loki always has, so consecutive underscores collapse.
func TestRoundTrip_LabelNamesAreNormalized(t *testing.T) {
	ld := roundTripLogs.EntryToLogs(model.LabelSet{"a__b": "1", "__x": "2"}, push.Entry{Line: "hello"})
	got := fromLogs(t, roundTripEntry, ld)
	require.Len(t, got, 1)
	require.Equal(t, model.LabelSet{"a_b": "1", "_x": "2"}, got[0].Labels)
}

// The defaults are unchanged: existing pipelines keep the log.file
// attributes, the default exporter label and the JSON-encoded line.
func TestDefaults_Unchanged(t *testing.T) {
	ts := time.Unix(1700000000, 0).UTC()
	ld := defaultLogs.EntryToLogs(model.LabelSet{"job": "app", "filename": "/var/log/app.log"}, push.Entry{Timestamp: ts, Line: "hello"})

	require.Equal(t, 1, ld.ResourceLogs().Len())
	require.Equal(t, 0, ld.ResourceLogs().At(0).Resource().Attributes().Len())
	require.Equal(t, map[string]any{
		"log.file.path":         "/var/log/app.log",
		"log.file.name":         "app.log",
		"loki.attribute.labels": "filename,job",
		"filename":              "/var/log/app.log",
		"job":                   "app",
	}, ld.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0).Attributes().AsRaw())

	got := fromLogs(t, defaultEntry, ld)
	require.Len(t, got, 1)
	require.Equal(t, model.LabelSet{"job": "app", "filename": "/var/log/app.log", "exporter": "OTLP"}, got[0].Labels)
	require.JSONEq(t, `{"body":"hello","attributes":{"log.file.name":"app.log","log.file.path":"/var/log/app.log"}}`, got[0].Line)
	require.Empty(t, got[0].StructuredMetadata)
}

// With the default options, all streams of a batch share one resource, as
// they always have.
func TestDefaults_OneResource(t *testing.T) {
	ld := defaultLogs.BatchToLogs(batchOf(
		stream{Labels: model.LabelSet{"job": "a"}, Entries: []push.Entry{{Line: "1"}}},
		stream{Labels: model.LabelSet{"job": "b"}, Entries: []push.Entry{{Line: "2"}}},
	))
	require.Equal(t, 1, ld.ResourceLogs().Len())
	require.Equal(t, 2, ld.LogRecordCount())
}

// StructuredMetadata also works for logs that didn't come from Loki: the
// attributes that aren't labels become structured metadata, and the default
// labels still apply.
func TestStructuredMetadata_OTLPLogs(t *testing.T) {
	ld := plog.NewLogs()
	rl := ld.ResourceLogs().AppendEmpty()
	rl.Resource().Attributes().PutStr("service.name", "checkout")
	rl.Resource().Attributes().PutStr("k8s.pod.name", "p1")
	rl.Resource().Attributes().PutStr("loki.resource.labels", "k8s.pod.name")
	lr := rl.ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
	lr.Body().SetStr("payment failed")
	lr.SetSeverityNumber(plog.SeverityNumberError)
	lr.Attributes().PutStr("order.id", "42")

	got := fromLogs(t, lokiotlp.EntryOptions{StructuredMetadata: true}, ld)
	require.Len(t, got, 1)
	require.Equal(t, model.LabelSet{"exporter": "OTLP", "job": "checkout", "k8s_pod_name": "p1", "level": "ERROR"}, got[0].Labels)
	require.Equal(t, "payment failed", got[0].Line)
	require.Equal(t, push.LabelsAdapter{{Name: "service.name", Value: "checkout"}, {Name: "order.id", Value: "42"}}, got[0].StructuredMetadata)
}
