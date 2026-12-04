package processor

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/processor/processortest"
)

func TestPassesDataOnUnchanged(t *testing.T) {
	next := new(consumertest.TracesSink)
	p, err := NewFactory().CreateTraces(context.Background(), processortest.NewNopSettings(Type), NewFactory().CreateDefaultConfig(), next)
	require.NoError(t, err)
	require.NoError(t, p.Start(context.Background(), componentHost{}))
	t.Cleanup(func() { require.NoError(t, p.Shutdown(context.Background())) })
	require.False(t, p.Capabilities().MutatesData)

	td := ptrace.NewTraces()
	span := td.ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	span.SetName("op")
	require.NoError(t, p.ConsumeTraces(context.Background(), td))

	require.Equal(t, 1, next.SpanCount())
	got := next.AllTraces()[0].ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
	require.Equal(t, "op", got.Name())
}

type componentHost struct{}

func (componentHost) GetExtensions() map[component.ID]component.Component { return nil }
