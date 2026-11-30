package buffer

import (
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
)

func TestRecordRoundTrip(t *testing.T) {
	ts := time.Unix(1_700_000_000, 123)
	tests := []struct {
		name    string
		entries []struct {
			labels model.LabelSet
			entry  push.Entry
		}
		want []stream
	}{
		{
			name: "empty batch",
			want: []stream{},
		},
		{
			name: "streams keep entry order and structured metadata",
			entries: []struct {
				labels model.LabelSet
				entry  push.Entry
			}{
				{model.LabelSet{"app": "a"}, push.Entry{Timestamp: ts, Line: "a1"}},
				{model.LabelSet{"app": "b", "env": "prod"}, push.Entry{Timestamp: ts.Add(time.Second), Line: "b1", StructuredMetadata: push.LabelsAdapter{{Name: "trace_id", Value: "abc"}}}},
				{model.LabelSet{"app": "a"}, push.Entry{Timestamp: ts.Add(-time.Second), Line: ""}},
			},
			want: []stream{
				{labels: model.LabelSet{"app": "a"}, entries: []push.Entry{
					{Timestamp: ts, Line: "a1"},
					{Timestamp: ts.Add(-time.Second), Line: ""},
				}},
				{labels: model.LabelSet{"app": "b", "env": "prod"}, entries: []push.Entry{
					{Timestamp: ts.Add(time.Second), Line: "b1", StructuredMetadata: push.LabelsAdapter{{Name: "trace_id", Value: "abc"}}},
				}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := newBatch()
			for _, e := range tt.entries {
				b.add(e.labels, e.entry)
			}

			got, err := decodeRecord(encodeRecord(b, nil))
			require.NoError(t, err)
			require.Len(t, got, len(tt.want))
			for i := range tt.want {
				require.Equal(t, tt.want[i].labels, got[i].labels)
				require.Len(t, got[i].entries, len(tt.want[i].entries))
				for j, want := range tt.want[i].entries {
					require.True(t, want.Timestamp.Equal(got[i].entries[j].Timestamp))
					require.Equal(t, want.Line, got[i].entries[j].Line)
					require.Equal(t, want.StructuredMetadata, got[i].entries[j].StructuredMetadata)
				}
			}
		})
	}
}

func TestDecodeRecordErrors(t *testing.T) {
	b := newBatch()
	b.add(model.LabelSet{"app": "a"}, push.Entry{Timestamp: time.Unix(1, 0), Line: "line"})
	valid := encodeRecord(b, nil)

	tests := []struct {
		name string
		rec  []byte
	}{
		{name: "empty", rec: nil},
		{name: "unknown version", rec: append([]byte{9}, valid[1:]...)},
		{name: "truncated", rec: valid[:len(valid)-2]},
		{name: "trailing bytes", rec: append(append([]byte{}, valid...), 0)},
		{name: "too many streams", rec: []byte{recordV1, 0xff, 0x01}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := decodeRecord(tt.rec)
			require.Error(t, err)
		})
	}
}

func TestWithoutLabel(t *testing.T) {
	in := model.LabelSet{"app": "a", DefaultPartitionLabel: "p"}
	out := withoutLabel(in, DefaultPartitionLabel)

	require.Equal(t, model.LabelSet{"app": "a"}, out)
	require.Equal(t, model.LabelSet{"app": "a", DefaultPartitionLabel: "p"}, in, "input must not be modified")
}
