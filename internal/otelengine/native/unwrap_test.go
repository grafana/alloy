package native

import (
	"context"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/plog"

	"github.com/grafana/alloy/internal/component/common/loki"
)

// Stand-ins for the collector's wrappers, which are internal.
type (
	testWrapper struct{ next consumer.Logs }
	testFanout  struct{ list []consumer.Logs }
	testNative  struct{ consumertest.Consumer }
)

func (testWrapper) Capabilities() consumer.Capabilities          { return consumer.Capabilities{} }
func (testWrapper) ConsumeLogs(context.Context, plog.Logs) error { return nil }
func (*testFanout) Capabilities() consumer.Capabilities          { return consumer.Capabilities{} }
func (*testFanout) ConsumeLogs(context.Context, plog.Logs) error { return nil }
func (*testNative) Consume(context.Context, loki.Batch) error    { return nil }

func TestUnwrap(t *testing.T) {
	pkg := reflect.TypeFor[testWrapper]().PkgPath()
	passThrough[typeName{pkg, "testWrapper"}] = []string{"next"}
	passThrough[typeName{pkg, "testFanout"}] = []string{"list"}
	t.Cleanup(func() {
		delete(passThrough, typeName{pkg, "testWrapper"})
		delete(passThrough, typeName{pkg, "testFanout"})
	})

	var (
		n1, n2   = &testNative{consumertest.NewNop()}, &testNative{consumertest.NewNop()}
		otel     = consumertest.NewNop()
		otelOnly = &testFanout{list: []consumer.Logs{testWrapper{next: otel}}}
	)
	tests := []struct {
		name           string
		next           consumer.Logs
		expectedNative []nativeConsumer
		expectedOtel   []consumer.Logs
	}{
		{name: "native", next: n1, expectedNative: []nativeConsumer{n1}},
		{name: "unknown type", next: otel, expectedOtel: []consumer.Logs{otel}},
		{name: "wrapped native", next: testWrapper{next: n1}, expectedNative: []nativeConsumer{n1}},
		{
			name:           "fanout to native and OTel",
			next:           &testFanout{list: []consumer.Logs{testWrapper{next: n1}, otel, n2}},
			expectedNative: []nativeConsumer{n1, n2},
			expectedOtel:   []consumer.Logs{otel},
		},
		{
			// Without a native component behind it, the wrapper stays, so OTel
			// components keep the collector's telemetry.
			name:         "OTel only",
			next:         otelOnly,
			expectedOtel: []consumer.Logs{otelOnly},
		},
		{name: "nil inside a wrapper", next: testWrapper{}, expectedOtel: []consumer.Logs{testWrapper{}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			native, otel := unwrap(tc.next)
			require.Equal(t, tc.expectedNative, native)
			require.Equal(t, tc.expectedOtel, otel)
		})
	}
}
