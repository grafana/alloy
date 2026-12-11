package internal

import (
	"errors"
	"testing"

	"github.com/prometheus/prometheus/model/exemplar"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/grafana/alloy/internal/util/testappender"
)

// prometheus.receive_http writes through AppenderV2. The appender must not
// panic, must support exemplars, and must deliver samples to the sink.
func TestAppendableAppenders(t *testing.T) {
	lbls := labels.FromStrings("__name__", "test_metric", "job", "test", "instance", "localhost:1234")
	ex := exemplar.Exemplar{Labels: labels.FromStrings("trace_id", "abc"), Value: 1, Ts: 1000, HasTs: true}
	appends := testappender.Appends{
		V1: func(app storage.Appender) error {
			ref, err := app.Append(0, lbls, 1000, 42)
			if err != nil {
				return err
			}
			_, err = app.AppendExemplar(ref, lbls, ex)
			return err
		},
		V2: func(app storage.AppenderV2) error {
			exemplarApp, ok := app.(storage.ExemplarAppenderV2)
			if !ok {
				return errors.New("appender must implement storage.ExemplarAppenderV2")
			}
			ref, err := app.Append(0, lbls, 0, 1000, 42, nil, nil, storage.AppendV2Options{})
			if err != nil {
				return err
			}
			_, err = exemplarApp.AppendExemplars(ref, lbls, []exemplar.Exemplar{ex})
			return err
		},
	}

	for _, version := range testappender.Versions {
		t.Run(version, func(t *testing.T) {
			sink := new(consumertest.MetricsSink)
			a, err := NewAppendable(sink, receivertest.NewNopSettings(receivertest.NopType), false, nil, false, labels.EmptyLabels(), false)
			require.NoError(t, err)

			require.NoError(t, appends.AppendAndCommit(scrapeCtx, version, a))
			require.Equal(t, 1, sink.DataPointCount())
		})
	}
}
