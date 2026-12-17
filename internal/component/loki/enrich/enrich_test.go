package enrich

import (
	"errors"
	"testing"
	"time"

	"github.com/grafana/loki/pkg/push"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	"github.com/grafana/alloy/internal/component/discovery"
	"github.com/grafana/alloy/syntax"
)

func TestComponent(t *testing.T) {
	type testCase struct {
		name     string
		args     Arguments
		input    loki.Entry
		expected loki.Entry
	}

	tests := []testCase{
		{
			name: "label enrichment with target_labels and differing label names",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"service": "test-service",
						"env":     "prod",
						"owner":   "team-a",
						"foo":     "bar",
					}),
				},
				TargetToLogMatch: map[string]string{"service": "service_name"},
				LabelsToCopy:     []string{"env", "owner"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"service_name": "test-service",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			// foo:bar is not added as it is not in the target labels.
			expected: loki.NewEntry(
				model.LabelSet{
					"service_name": "test-service",
					"env":          "prod",
					"owner":        "team-a",
				},
				push.Entry{Line: "test log"},
			),
		},
		{
			name: "no match found. Copy logs as is.",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"service": "different-service",
						"env":     "prod",
					}),
				},
				TargetToLogMatch: map[string]string{"service": "service_name"},
				LabelsToCopy:     []string{"env"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"service_name": "test-service",
					"foo":          "bar",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			expected: loki.NewEntry(
				model.LabelSet{
					"service_name": "test-service",
					"foo":          "bar",
				},
				push.Entry{Line: "test log"},
			),
		},
		{
			name: "copy all labels when target_labels is empty",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"service": "test-service",
						"env":     "prod",
						"owner":   "team-b",
						"region":  "us-west",
					}),
				},
				TargetToLogMatch: map[string]string{"service": "service"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"service": "test-service",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			expected: loki.NewEntry(
				model.LabelSet{
					"service": "test-service",
					"env":     "prod",
					"owner":   "team-b",
					"region":  "us-west",
				},
				push.Entry{Line: "test log"},
			),
		},
		{
			name: "match when the label name is the same in targets and logs",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"service": "test-service",
						"env":     "prod",
						"owner":   "team-c",
					}),
				},
				TargetToLogMatch: map[string]string{"service": "service"},
				LabelsToCopy:     []string{"env", "owner"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"service":  "test-service", // matches the target_to_log_match label
					"original": "label",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			expected: loki.NewEntry(
				model.LabelSet{
					"service":  "test-service",
					"original": "label",
					"env":      "prod",
					"owner":    "team-c",
				},
				push.Entry{Line: "test log"},
			),
		},
		{
			name: "multi-label match selects the target using all labels",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"__meta_kubernetes_namespace": "production",
						"__meta_kubernetes_pod_name":  "api-0",
						"environment":                 "prod",
					}),
					discovery.NewTargetFromMap(map[string]string{
						"__meta_kubernetes_namespace": "staging",
						"__meta_kubernetes_pod_name":  "api-0",
						"environment":                 "stage",
					}),
				},
				TargetToLogMatch: map[string]string{
					"__meta_kubernetes_namespace": "namespace",
					"__meta_kubernetes_pod_name":  "pod",
				},
				LabelsToCopy: []string{"environment"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"namespace": "staging",
					"pod":       "api-0",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			expected: loki.NewEntry(
				model.LabelSet{
					"namespace":   "staging",
					"pod":         "api-0",
					"environment": "stage",
				},
				push.Entry{Line: "test log"},
			),
		},
		{
			name: "multi-label match requires every log label",
			args: Arguments{
				Targets: []discovery.Target{
					discovery.NewTargetFromMap(map[string]string{
						"__meta_kubernetes_namespace": "staging",
						"__meta_kubernetes_pod_name":  "api-0",
						"environment":                 "stage",
					}),
				},
				TargetToLogMatch: map[string]string{
					"__meta_kubernetes_namespace": "namespace",
					"__meta_kubernetes_pod_name":  "pod",
				},
				LabelsToCopy: []string{"environment"},
			},
			input: loki.NewEntry(
				model.LabelSet{
					"namespace": "staging",
				},
				push.Entry{Timestamp: time.Now(), Line: "test log"},
			),
			expected: loki.NewEntry(
				model.LabelSet{
					"namespace": "staging",
				},
				push.Entry{Line: "test log"},
			),
		},
	}

	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				recv := env.NewReceiver(t)
				args := tt.args
				args.ForwardTo = []loki.LogsReceiver{recv}
				ctrl, _ := env.Run(t, "loki.enrich", args)

				require.NoError(t, env.Send(t.Context(), ctrl.Exports().(Exports).Receiver, tt.input))

				received := recv.Next(t, 1)
				require.Equal(t, tt.expected.Labels, received[0].Labels)
				require.Equal(t, tt.expected.Line, received[0].Line)
			})
		}
	})
}

func TestComponentV2(t *testing.T) {
	lokitest.TestV2(t, func(t *testing.T, env lokitest.Env) {
		t.Run("stopped component returns ErrConsumerStopped", func(t *testing.T) {
			ctrl, stop := env.Run(t, "loki.enrich", Arguments{})
			consumer := ctrl.Exports().(Exports).Receiver.(loki.Consumer)
			stop()

			batch := loki.NewBatch()
			batch.AddEntry(model.LabelSet{"foo": "bar"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "after stop"})

			require.ErrorIs(t, consumer.Consume(t.Context(), batch), loki.ErrConsumerStopped)
		})

		t.Run("downstream error is returned", func(t *testing.T) {
			recv := env.NewReceiver(t)
			ctrl, _ := env.Run(t, "loki.enrich", Arguments{
				ForwardTo: []loki.LogsReceiver{recv},
			})
			consumer := ctrl.Exports().(Exports).Receiver.(loki.Consumer)

			errDownstream := errors.New("downstream error")
			recv.FailNext(errDownstream)

			batch := loki.NewBatch()
			batch.AddEntry(model.LabelSet{"foo": "bar"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "downstream fails"})

			require.ErrorIs(t, consumer.Consume(t.Context(), batch), errDownstream)
		})
	})
}

func TestUpdate(t *testing.T) {
	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		recv := env.NewReceiver(t)
		ctrl, _ := env.Run(t, "loki.enrich", Arguments{
			Targets: []discovery.Target{
				discovery.NewTargetFromMap(map[string]string{
					"service": "svc-a",
					"env":     "prod",
					"owner":   "team-a",
				}),
			},
			TargetToLogMatch: map[string]string{"service": "service_name"},
			LabelsToCopy:     []string{"env"},
			ForwardTo:        []loki.LogsReceiver{recv},
		})
		receiver := ctrl.Exports().(Exports).Receiver

		require.NoError(t, env.Send(t.Context(), receiver, loki.NewEntry(
			model.LabelSet{"service_name": "svc-a"},
			push.Entry{Timestamp: time.Now(), Line: "before update"},
		)))

		received := recv.Next(t, 1)
		require.Equal(t, model.LabelSet{"service_name": "svc-a", "env": "prod"}, received[0].Labels)
		require.Equal(t, "before update", received[0].Line)

		require.NoError(t, ctrl.Update(Arguments{
			Targets: []discovery.Target{
				discovery.NewTargetFromMap(map[string]string{
					"service": "svc-a",
					"env":     "staging",
					"owner":   "team-b",
				}),
			},
			TargetToLogMatch: map[string]string{"service": "service_name"},
			LabelsToCopy:     []string{"env", "owner"},
			ForwardTo:        []loki.LogsReceiver{recv},
		}))

		require.NoError(t, env.Send(t.Context(), receiver, loki.NewEntry(
			model.LabelSet{"service_name": "svc-a"},
			push.Entry{Timestamp: time.Now(), Line: "after update"},
		)))

		received = recv.Next(t, 1)
		require.Equal(t, model.LabelSet{"service_name": "svc-a", "env": "staging", "owner": "team-b"}, received[0].Labels)
		require.Equal(t, "after update", received[0].Line)
	})
}

func TestUnmarshalAlloy(t *testing.T) {
	type testCase struct {
		name      string
		cfg       string
		expectErr bool
		expected  Arguments
	}

	tests := []testCase{
		{
			name: "valid multi-label match",
			cfg: `
			targets             = []
			forward_to          = []
			target_to_log_match = { namespace = "namespace", pod_name = "pod" }
			`,
			expected: Arguments{
				Targets:          []discovery.Target{},
				TargetToLogMatch: map[string]string{"namespace": "namespace", "pod_name": "pod"},
				ForwardTo:        []loki.LogsReceiver{},
			},
		},
		{
			name: "missing match mechanism",
			cfg: `
			targets             = []
			forward_to          = []
			target_to_log_match = {}
			`,
			expectErr: true,
		},
		{
			name: "empty target label in target_to_log_match",
			cfg: `
			targets             = []
			forward_to          = []
			target_to_log_match = { "" = "namespace" }
			`,
			expectErr: true,
		},
		{
			name: "empty log label in target_to_log_match",
			cfg: `
			targets             = []
			forward_to          = []
			target_to_log_match = { namespace = "" }
			`,
			expectErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var args Arguments
			err := syntax.Unmarshal([]byte(tt.cfg), &args)
			if tt.expectErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.expected, args)
		})
	}
}
