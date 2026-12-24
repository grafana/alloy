//go:build (linux && arm64) || (linux && amd64)

package beyla

import (
	"bytes"
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup" //nolint:depguard
	"gopkg.in/yaml.v3"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/beyla/ebpf/internal/config"
	"github.com/grafana/alloy/internal/component/beyla/ebpf/internal/subprocess"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/syntax"
)

func TestDeprecatedFields(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	comp := &Component{
		opts: component.Options{
			Logger: logger,
		},
		//nolint:staticcheck // sets the deprecated fields to assert the warnings
		args: Arguments{Config: config.Config{Metrics: config.Metrics{
			Features: []string{"network"},
		}}, Port: "8080", ExecutableName: "test-app"},
	}

	comp.logDeprecationWarnings()

	output := buf.String()
	require.Contains(t, output, "level=WARN")
	require.Contains(t, output, "open_port' field is deprecated")
	require.Contains(t, output, "executable_name' field is deprecated")
}

func TestDeprecatedECSRefreshInterval(t *testing.T) {
	var buf bytes.Buffer
	comp := &Component{
		opts: component.Options{Logger: slog.New(slog.NewTextHandler(&buf, nil))},
		//nolint:staticcheck // sets the deprecated field to assert the warning
		args: Arguments{Config: config.Config{NameResolver: config.NameResolver{ECS: config.ECSNameResolver{RefreshInterval: time.Minute}}}},
	}

	comp.logDeprecationWarnings()

	require.Contains(t, buf.String(), "name_resolver.ecs.refresh_interval is deprecated")
}

func TestBuildConfigRedactsDebugLog(t *testing.T) {
	var buf bytes.Buffer
	comp := &Component{
		opts:       component.Options{Logger: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))},
		subprocess: subprocess.New(),
	}
	comp.subprocess.SetListen(12345, "")
	tls := config.PeerMetadataTLS{Enabled: true, CertFile: "tls.crt", KeyFile: "tls.key"}

	configData, err := comp.buildConfig(Arguments{Config: config.Config{PeerMetadata: config.PeerMetadata{Enabled: true, Token: "test-token", TLS: tls}}})
	require.NoError(t, err)

	require.Contains(t, string(configData), "test-token", "Beyla needs the token")
	require.Contains(t, buf.String(), "generated Beyla YAML config")
	require.Contains(t, buf.String(), "(secret)")
	require.NotContains(t, buf.String(), "test-token")
}

func TestSamplerUpdatesWithoutRestart(t *testing.T) {
	for _, tc := range []struct {
		name, discovery, before, after string
		path                           []string
		want                           map[string]any
	}{
		{
			name: "global sampler", discovery: `instrument { exe_path = "*" }`,
			before: `traces { sampler { name = "always_on" } }`,
			after:  `traces { sampler { name = "always_off" } }`,
			path:   []string{"otel_traces_export", "sampler"}, want: map[string]any{"name": "always_off"},
		},
		{
			name: "global ratio", discovery: `instrument { exe_path = "*" }`,
			before: `traces { sampler { name = "traceidratio"
                arg = "0.5" } }`,
			after: `traces { sampler { name = "traceidratio"
                arg = "0" } }`,
			path: []string{"otel_traces_export", "sampler"}, want: map[string]any{"name": "traceidratio", "arg": "0"},
		},
		{
			name: "local instrumentation", discovery: `instrument_all_local = true`,
			before: `traces { sampler { name = "always_on" } }`,
			after:  `traces { sampler { name = "parentbased_always_off" } }`,
			path:   []string{"otel_traces_export", "sampler"}, want: map[string]any{"name": "parentbased_always_off"},
		},
		{
			name: "service sampler",
			before: `discovery { instrument { service_name = "payment"
                sampler { name = "always_on" } } }`,
			after: `discovery { instrument { service_name = "payment"
                sampler { name = "traceidratio"
                    arg = "0.25" } } }`,
			path: []string{"discovery", "instrument", "sampler"}, want: map[string]any{"name": "traceidratio", "arg": "0.25"},
		},
		{
			name: "remove service override",
			before: `discovery { services { exe_path = ".*"
                sampler { name = "always_off" } } }`,
			after: `discovery { services { exe_path = ".*" } }`,
			path:  []string{"discovery", "services", "sampler"},
		},
		{
			name: "restore global default", discovery: `instrument { exe_path = "*" }`,
			before: `traces { sampler { name = "always_off" } }`,
			path:   []string{"otel_traces_export", "sampler"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			parse := func(input string) Arguments {
				t.Helper()
				if tc.discovery != "" {
					input += "\ndiscovery { " + tc.discovery + " }"
				}
				var args Arguments
				require.NoError(t, syntax.Unmarshal([]byte(input+"\noutput {}"), &args))
				return args
			}
			before, after := parse(tc.before), parse(tc.after)
			output := &otelcol.ConsumerArguments{Traces: []otelcol.Consumer{&testConsumer{}}}
			before.Output, after.Output = output, output
			control, child := newTestConfigControl(t)
			received := fakeBeyla(t, child, "")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			comp := &Component{
				opts: component.Options{Logger: slog.New(slog.DiscardHandler)},
				args: before, argsUpdate: make(chan Arguments, 1),
				subprocess: subprocess.New(), subprocessCancel: cancel,
				subprocessGroup: &errgroup.Group{},
				configControl:   control, otlpReceiverAddr: "@beyla-test-otlp",
				restartTimer: time.NewTimer(time.Hour),
			}
			defer comp.restartTimer.Stop()
			var err error
			comp.configData, err = comp.buildConfig(before)
			require.NoError(t, err)

			comp.handleArgsUpdate(ctx, after)

			require.NoError(t, ctx.Err(), "sampler update must not stop the subprocess")
			require.Same(t, control, comp.configControl)
			var data string
			select {
			case data = <-received:
			default:
				t.Fatal("Beyla did not receive the sampler update")
			}
			require.Equal(t, data, string(comp.configData))
			var cfg map[string]any
			require.NoError(t, yaml.Unmarshal([]byte(data), &cfg))
			var got any = cfg
			for _, key := range tc.path {
				if list, ok := got.([]any); ok {
					got = list[0]
				}
				got = got.(map[string]any)[key]
			}
			if tc.want == nil {
				require.Nil(t, got)
			} else {
				require.Equal(t, tc.want, got)
			}
			// The acknowledged config is remembered, so an identical update needs no refresh.
			comp.handleArgsUpdate(ctx, after)
			require.NoError(t, ctx.Err())
		})
	}
}
