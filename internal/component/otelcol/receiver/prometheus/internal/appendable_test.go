package internal

import (
	"testing"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"
)

// prometheus.receive_http writes through AppenderV2. The appender must not
// panic, must support exemplars, and must deliver samples to the sink.
func TestAppendable_AppenderV2(t *testing.T) {
	sink := new(consumertest.MetricsSink)
	a, err := NewAppendable(sink, receivertest.NewNopSettings(receivertest.NopType), false, nil, false, labels.EmptyLabels(), false)
	require.NoError(t, err)

	app := a.AppenderV2(scrapeCtx)
	exemplarApp, ok := app.(storage.ExemplarAppenderV2)
	require.True(t, ok, "appender must implement storage.ExemplarAppenderV2")

	lbls := labels.FromStrings("__name__", "test_metric", "job", "test", "instance", "localhost:1234")
	ref, err := app.Append(0, lbls, 0, 1000, 42, nil, nil, storage.AppendV2Options{})
	require.NoError(t, err)

	_, err = exemplarApp.AppendExemplars(ref, lbls, []exemplar.Exemplar{{Labels: labels.FromStrings("trace_id", "abc"), Value: 1, Ts: 1000, HasTs: true}})
	require.NoError(t, err)

	require.NoError(t, app.Commit())
	require.Equal(t, 1, sink.DataPointCount())
}
