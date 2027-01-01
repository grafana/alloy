package connector_test

import (
	"context"
	"testing"
	"time"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/otelcol"
	"github.com/grafana/alloy/internal/component/otelcol/connector"
	"github.com/grafana/alloy/internal/component/otelcol/connector/count"
	"github.com/grafana/alloy/internal/component/otelcol/connector/signaltometrics"
	"github.com/grafana/alloy/internal/component/otelcol/internal/fakeconsumer"
	"github.com/grafana/alloy/internal/featuregate"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/syntax"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pprofile"
	"go.opentelemetry.io/collector/pipeline"
)

func TestProfilesToMetrics(t *testing.T) {
	var countArgs, customCountArgs count.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(`output {}`), &countArgs))
	require.NoError(t, syntax.Unmarshal([]byte(`
		profiles {
			name       = "custom.profile.count"
			conditions = ["profile.time_unix_nano == 2000"]
		}
		output {}
	`), &customCountArgs))

	var signalArgs signaltometrics.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(`
		profiles {
			name = "profile.sum"
			sum {
				value = "1"
			}
		}
		output {}
	`), &signalArgs))

	for _, tc := range []struct {
		name      string
		component string
		args      connector.Arguments
		metric    string
		want      int
		stability featuregate.Stability
	}{
		{"default count", "count", countArgs, "profile.count", 2, featuregate.StabilityExperimental},
		{"custom count", "count", customCountArgs, "custom.profile.count", 1, featuregate.StabilityExperimental},
		{"signal to metrics", "signaltometrics", signalArgs, "profile.sum", 2, featuregate.StabilityExperimental},
		{"profiles disabled", "count", count.Arguments{Output: &otelcol.ConsumerArguments{}}, "", 0, featuregate.StabilityGenerallyAvailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			received := make(chan pmetric.Metrics, 1)
			tc.args.NextConsumers().Metrics = []otelcol.Consumer{&fakeconsumer.Consumer{
				ConsumeMetricsFunc: func(ctx context.Context, md pmetric.Metrics) error {
					select {
					case received <- md:
						return nil
					case <-ctx.Done():
						return ctx.Err()
					}
				},
			}}

			ctrl, err := componenttest.NewControllerFromID(nil, "otelcol.connector."+tc.component)
			require.NoError(t, err)
			ctx := componenttest.TestContext(t)
			go func() {
				if err := ctrl.Run(ctx, tc.args, func(opts component.Options) component.Options {
					opts.MinStability = tc.stability
					return opts
				}); err != nil {
					t.Error(err)
				}
			}()
			require.NoError(t, ctrl.WaitRunning(5*time.Second))
			require.NoError(t, ctrl.WaitExports(time.Second))
			input := ctrl.Exports().(otelcol.ConsumerExports).Input

			profiles := pprofile.NewProfiles()
			scopeProfiles := profiles.ResourceProfiles().AppendEmpty().ScopeProfiles().AppendEmpty()
			scopeProfiles.Profiles().AppendEmpty().SetTime(1000)
			scopeProfiles.Profiles().AppendEmpty().SetTime(2000)
			if tc.stability != featuregate.StabilityExperimental {
				require.ErrorIs(t, input.ConsumeProfiles(ctx, profiles), pipeline.ErrSignalNotSupported)
				return
			}
			require.NoError(t, input.ConsumeProfiles(ctx, profiles))
			select {
			case md := <-received:
				require.Equal(t, 1, md.MetricCount())
				metric := md.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0)
				require.Equal(t, tc.metric, metric.Name())
				require.Equal(t, pmetric.MetricTypeSum, metric.Type())
				points := metric.Sum().DataPoints()
				require.Equal(t, 1, points.Len())
				switch points.At(0).ValueType() {
				case pmetric.NumberDataPointValueTypeInt:
					require.EqualValues(t, tc.want, points.At(0).IntValue())
				case pmetric.NumberDataPointValueTypeDouble:
					require.EqualValues(t, tc.want, points.At(0).DoubleValue())
				default:
					t.Fatalf("unexpected data point type %v", points.At(0).ValueType())
				}
			case <-time.After(time.Second):
				t.Fatal("connector did not emit metrics")
			}
		})
	}
}

func TestProfilesToMetricsUpdate(t *testing.T) {
	argsFor := func(deliveries *int) count.Arguments {
		return count.Arguments{Output: &otelcol.ConsumerArguments{
			Metrics: []otelcol.Consumer{&fakeconsumer.Consumer{
				ConsumeMetricsFunc: func(context.Context, pmetric.Metrics) error {
					*deliveries += 1
					return nil
				},
			}},
		}}
	}

	var originalDeliveries, updatedDeliveries int
	ctrl, err := componenttest.NewControllerFromID(nil, "otelcol.connector.count")
	require.NoError(t, err)
	componenttest.RunInBackground(t, func(ctx context.Context) error {
		return ctrl.Run(ctx, argsFor(&originalDeliveries), func(opts component.Options) component.Options {
			opts.MinStability = featuregate.StabilityExperimental
			return opts
		})
	})
	require.NoError(t, ctrl.WaitRunning(5*time.Second))
	require.NoError(t, ctrl.WaitExports(time.Second))
	input := ctrl.Exports().(otelcol.ConsumerExports).Input

	sendProfile := func() {
		t.Helper()
		profiles := pprofile.NewProfiles()
		profiles.ResourceProfiles().AppendEmpty().ScopeProfiles().AppendEmpty().Profiles().AppendEmpty().SetTime(1000)
		require.NoError(t, input.ConsumeProfiles(t.Context(), profiles))
	}

	sendProfile()
	require.Equal(t, 1, originalDeliveries)

	c, err := ctrl.GetComponent()
	require.NoError(t, err)
	healthComponent := c.(component.HealthComponent)
	beforeUpdate := time.Now()
	require.NoError(t, ctrl.Update(argsFor(&updatedDeliveries)))
	require.Eventually(t, func() bool {
		health := healthComponent.CurrentHealth()
		return health.Health == component.HealthTypeHealthy && health.UpdateTime.After(beforeUpdate)
	}, 5*time.Second, 10*time.Millisecond, "updated connector did not start")
	require.Same(t, input, ctrl.Exports().(otelcol.ConsumerExports).Input)
	sendProfile()
	require.Equal(t, 1, updatedDeliveries)
	require.Equal(t, 1, originalDeliveries)
}

func TestConnectorRejectsProfilesOutput(t *testing.T) {
	ctrl, err := componenttest.NewControllerFromID(nil, "otelcol.connector.count")
	require.NoError(t, err)
	args := count.Arguments{Output: &otelcol.ConsumerArguments{
		Metrics:  []otelcol.Consumer{&fakeconsumer.Consumer{}},
		Profiles: []otelcol.Consumer{&fakeconsumer.Consumer{}},
	}}
	err = ctrl.Run(t.Context(), args, func(opts component.Options) component.Options {
		opts.MinStability = featuregate.StabilityExperimental
		return opts
	})
	require.ErrorContains(t, err, "this connector cannot output profiles")
}
