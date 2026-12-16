package tapreceiver

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/open-telemetry/opentelemetry-collector-contrib/extension/bearertokenauthextension"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configauth"
	"go.opentelemetry.io/collector/config/configcompression"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/configopaque"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configtls"
	"go.opentelemetry.io/collector/consumer/consumertest"
	"go.opentelemetry.io/collector/extension"
	"go.opentelemetry.io/collector/extension/extensiontest"
	"go.opentelemetry.io/collector/pdata/pcommon"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/grafana/alloy/extension/tap/internal/tap"
	"github.com/grafana/alloy/extension/tap/tapextension"
)

const token = "s3cret"

// host is a collector host with a bearer token authenticator, "bearertokenauth".
type host struct {
	component.Host
	exts map[component.ID]component.Component
}

func (h host) GetExtensions() map[component.ID]component.Component { return h.exts }

func authHost(t *testing.T) host {
	t.Helper()
	f := bearertokenauthextension.NewFactory()
	cfg := f.CreateDefaultConfig().(*bearertokenauthextension.Config)
	cfg.BearerToken = token
	ext, err := f.Create(context.Background(), extension.Settings{ID: component.NewID(f.Type()), TelemetrySettings: componenttest.NewNopTelemetrySettings()}, cfg)
	require.NoError(t, err)
	require.NoError(t, ext.Start(context.Background(), componenttest.NewNopHost()))
	t.Cleanup(func() { _ = ext.Shutdown(context.Background()) })
	return host{Host: componenttest.NewNopHost(), exts: map[component.ID]component.Component{component.NewID(f.Type()): ext}}
}

func freeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()
	return l.Addr().String()
}

// startTap starts a tap extension with a pull destination, "laptop", that
// requires the token, on its session file.
func startTap(t *testing.T, h host, session, addr string) {
	t.Helper()
	f := tapextension.NewFactory()
	cfg := f.CreateDefaultConfig().(*tapextension.Config)
	cfg.Session, cfg.ReloadInterval = session, 100*time.Millisecond
	cfg.Destinations = map[string]map[string]any{"laptop": {"listen": map[string]any{
		"endpoint": addr,
		"auth":     map[string]any{"authenticator": "bearertokenauth"},
	}}}
	require.NoError(t, cfg.Validate())
	ext, err := f.Create(context.Background(), extensiontest.NewNopSettings(f.Type()), cfg)
	require.NoError(t, err)
	require.NoError(t, ext.Start(context.Background(), h))
	t.Cleanup(func() { _ = ext.Shutdown(context.Background()) })
}

type sinks struct {
	traces  *consumertest.TracesSink
	logs    *consumertest.LogsSink
	metrics *consumertest.MetricsSink
}

// startReceiver starts the tap receiver in a traces, a logs and a metrics
// pipeline, as a user would on their computer.
func startReceiver(t *testing.T, cfg *Config) sinks {
	t.Helper()
	require.NoError(t, cfg.Validate())
	s := sinks{new(consumertest.TracesSink), new(consumertest.LogsSink), new(consumertest.MetricsSink)}
	f := NewFactory()
	set := receivertest.NewNopSettings(f.Type())
	tr, err := f.CreateTraces(context.Background(), set, cfg, s.traces)
	require.NoError(t, err)
	lr, err := f.CreateLogs(context.Background(), set, cfg, s.logs)
	require.NoError(t, err)
	mr, err := f.CreateMetrics(context.Background(), set, cfg, s.metrics)
	require.NoError(t, err)
	for _, r := range []component.Component{tr, lr, mr} {
		require.NoError(t, r.Start(context.Background(), componenttest.NewNopHost()))
		t.Cleanup(func() { _ = r.Shutdown(context.Background()) })
	}
	return s
}

// client is the settings of a connection to the tap at addr. Through a
// port-forward there is no TLS, and the stock auth clients refuse to send a
// token without it, so the token is a header.
func client(addr, bearer string) configgrpc.ClientConfig {
	c := configgrpc.NewDefaultClientConfig()
	c.Endpoint = addr
	c.TLS = configtls.ClientConfig{Insecure: true}
	c.Auth = configoptional.None[configauth.Config]()
	c.Headers = configopaque.MapList{{Name: "authorization", Value: configopaque.String("Bearer " + bearer)}}
	return c
}

// batch has n traces of two spans each.
func batch(n int) ptrace.Traces {
	td := ptrace.NewTraces()
	rs := td.ResourceSpans().AppendEmpty()
	rs.Resource().Attributes().PutStr("service.name", "checkout")
	ss := rs.ScopeSpans().AppendEmpty()
	for i := range n {
		id := pcommon.TraceID{1, byte(i), byte(i >> 8)}
		root := ss.Spans().AppendEmpty()
		root.SetTraceID(id)
		root.SetSpanID(pcommon.SpanID{byte(i), 1})
		child := ss.Spans().AppendEmpty()
		child.SetTraceID(id)
		child.SetSpanID(pcommon.SpanID{byte(i), 2})
		child.SetParentSpanID(root.SpanID())
	}
	return td
}

func write(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// TestFromTheTapToTheLaptop is the user's workflow: the receiver connects
// before there is a session and waits; the session file turns the session on;
// the receiver gets the sampled spans, a summary of every trace, and the
// tap's statistics, each in its own pipeline.
func TestFromTheTapToTheLaptop(t *testing.T) {
	minBackoff = 50 * time.Millisecond
	for name, compression := range map[string]configcompression.Type{
		"zstd (the default)": "",
		"gzip":               configcompression.TypeGzip,
		"none":               "none",
	} {
		t.Run(name, func(t *testing.T) {
			session := filepath.Join(t.TempDir(), "session.yaml")
			addr := freeAddr(t)
			startTap(t, authHost(t), session, addr)

			c := client(addr, token)
			c.Compression = compression
			s := startReceiver(t, &Config{
				Endpoints:  []configgrpc.ClientConfig{c},
				Processors: map[string]map[string]any{"probabilistic_sampler": {"sampling_percentage": 10, "hash_seed": 22}},
				Summaries:  true,
			})

			// No session yet: the receiver retries, and nothing is recorded.
			time.Sleep(300 * time.Millisecond)
			tap.Offer(batch(100))
			require.Zero(t, s.traces.SpanCount())

			write(t, session, "sessions:\n  - destination: laptop\n")
			require.Eventually(t, func() bool {
				tap.Offer(batch(100))
				return s.logs.LogRecordCount() >= 100
			}, 10*time.Second, 200*time.Millisecond)

			// The summaries count every trace, the spans only the sample.
			require.Less(t, s.traces.SpanCount(), s.logs.LogRecordCount())
			require.Eventually(t, func() bool { return s.metrics.DataPointCount() > 0 }, 10*time.Second, 100*time.Millisecond,
				"the tap's statistics arrive")
		})
	}
}

func TestAWrongTokenIsRefused(t *testing.T) {
	minBackoff = 50 * time.Millisecond
	session := filepath.Join(t.TempDir(), "session.yaml")
	write(t, session, "sessions:\n  - destination: laptop\n")
	addr := freeAddr(t)
	startTap(t, authHost(t), session, addr)

	wrong := startReceiver(t, &Config{Endpoints: []configgrpc.ClientConfig{client(addr, "wrong")}})
	right := startReceiver(t, &Config{Endpoints: []configgrpc.ClientConfig{client(addr, token)}})
	require.Eventually(t, func() bool {
		tap.Offer(batch(1))
		return right.traces.SpanCount() > 0
	}, 10*time.Second, 100*time.Millisecond)
	require.Zero(t, wrong.traces.SpanCount())
}
