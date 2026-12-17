package relabel

import (
	"errors"
	"fmt"
	"testing"
	"time"

	lru "github.com/hashicorp/golang-lru/v2"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/model/relabel"
	"github.com/stretchr/testify/require"

	"github.com/grafana/alloy/internal/component/common/loki"
	"github.com/grafana/alloy/internal/component/common/loki/lokitest"
	alloy_relabel "github.com/grafana/alloy/internal/component/common/relabel"
	"github.com/grafana/alloy/syntax"
	"github.com/grafana/loki/pkg/push"
)

func TestComponent(t *testing.T) {
	type testCase struct {
		name       string
		rules      []*alloy_relabel.Config
		input      loki.Entry
		wantLabels model.LabelSet
		dropped    bool
	}

	newRule := func(configure func(*alloy_relabel.Config)) *alloy_relabel.Config {
		rule := &alloy_relabel.Config{}
		rule.SetToDefault()
		configure(rule)
		return rule
	}

	now := time.Now()

	tests := []testCase{
		{
			name: "relabels and forwards entries",
			rules: []*alloy_relabel.Config{
				newRule(func(rule *alloy_relabel.Config) {
					rule.Regex = alloy_relabel.Regexp(relabel.MustNewRegexp("kubernetes_(.*)"))
					rule.Replacement = "$1"
					rule.Action = alloy_relabel.LabelMap
				}),
				newRule(func(rule *alloy_relabel.Config) {
					rule.Regex = alloy_relabel.Regexp(relabel.MustNewRegexp("kubernetes_(.*)"))
					rule.Action = alloy_relabel.LabelDrop
				}),
				newRule(func(rule *alloy_relabel.Config) {
					rule.SourceLabels = []string{"namespace"}
					rule.TargetLabel = "environment"
					rule.Action = alloy_relabel.Replace
				}),
			},
			input: loki.NewEntry(
				model.LabelSet{
					"filename":             "/var/log/pods/agent/agent/1.log",
					"kubernetes_namespace": "dev",
					"kubernetes_pod_name":  "agent",
					"foo":                  "bar",
				},
				push.Entry{
					Timestamp: now,
					Line:      "very important log",
				},
			),
			wantLabels: model.LabelSet{
				"filename":    "/var/log/pods/agent/agent/1.log",
				"namespace":   "dev",
				"pod_name":    "agent",
				"environment": "dev",
				"foo":         "bar",
			},
		},
		{
			name: "drops entries with drop rule",
			rules: []*alloy_relabel.Config{
				newRule(func(rule *alloy_relabel.Config) {
					rule.SourceLabels = []string{"foo"}
					rule.Regex = alloy_relabel.Regexp(relabel.MustNewRegexp("bar"))
					rule.Action = alloy_relabel.Drop
				}),
			},
			input: loki.NewEntry(
				model.LabelSet{
					"filename": "/var/log/pods/agent/agent/1.log",
					"foo":      "bar",
				},
				push.Entry{
					Timestamp: now,
					Line:      "very important log",
				},
			),
			dropped: true,
		},
		{
			name: "drops entries when all labels are removed",
			rules: []*alloy_relabel.Config{
				newRule(func(rule *alloy_relabel.Config) {
					rule.Regex = alloy_relabel.Regexp(relabel.MustNewRegexp(".*"))
					rule.Action = alloy_relabel.LabelDrop
				}),
			},
			input: loki.NewEntry(
				model.LabelSet{
					"filename": "/var/log/pods/agent/agent/1.log",
					"foo":      "bar",
				},
				push.Entry{
					Timestamp: now,
					Line:      "very important log",
				},
			),
			dropped: true,
		},
	}

	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				recv1 := env.NewReceiver(t)
				recv2 := env.NewReceiver(t)
				ctrl, _ := env.Run(t, "loki.relabel", Arguments{
					ForwardTo:      []loki.LogsReceiver{recv1, recv2},
					RelabelConfigs: tt.rules,
					MaxCacheSize:   10,
				})

				require.NoError(t, env.Send(t.Context(), ctrl.Exports().(Exports).Receiver, tt.input))

				if tt.dropped {
					require.Never(t, func() bool {
						return len(recv1.Entries()) > 0 || len(recv2.Entries()) > 0
					}, time.Second, 10*time.Millisecond)
					return
				}

				received1 := recv1.Next(t, 1)
				require.Equal(t, now, received1[0].Timestamp)
				require.Equal(t, tt.input.Line, received1[0].Line)
				require.Equal(t, tt.wantLabels, received1[0].Labels)

				received2 := recv2.Next(t, 1)
				require.Equal(t, now, received2[0].Timestamp)
				require.Equal(t, tt.input.Line, received2[0].Line)
				require.Equal(t, tt.wantLabels, received2[0].Labels)
			})
		}
	})
}

func TestComponentV2(t *testing.T) {
	lokitest.TestV2(t, func(t *testing.T, env lokitest.Env) {
		t.Run("stopped component returns ErrConsumerStopped", func(t *testing.T) {
			ctrl, stop := env.Run(t, "loki.relabel", Arguments{MaxCacheSize: 10})
			consumer := ctrl.Exports().(Exports).Receiver.(loki.Consumer)
			stop()

			batch := loki.NewBatch()
			batch.AddEntry(model.LabelSet{"foo": "bar"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "after stop"})

			require.ErrorIs(t, consumer.Consume(t.Context(), batch), loki.ErrConsumerStopped)
		})

		t.Run("failed New returns a receiver that reports ErrConsumerStopped", func(t *testing.T) {
			// Arguments passed directly skip Validate, so a zero max_cache_size
			// makes creating the cache fail.
			ctrl := env.RunFailing(t, "loki.relabel", Arguments{MaxCacheSize: 0})
			consumer := ctrl.Exports().(Exports).Receiver.(loki.Consumer)

			batch := loki.NewBatch()
			batch.AddEntry(model.LabelSet{"foo": "bar"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "after failed new"})

			require.ErrorIs(t, consumer.Consume(t.Context(), batch), loki.ErrConsumerStopped)
		})

		t.Run("batch with all streams dropped is not forwarded", func(t *testing.T) {
			rule := &alloy_relabel.Config{}
			rule.SetToDefault()
			rule.SourceLabels = []string{"foo"}
			rule.Regex = alloy_relabel.Regexp(relabel.MustNewRegexp("bar"))
			rule.Action = alloy_relabel.Drop

			recv := env.NewReceiver(t)
			ctrl, _ := env.Run(t, "loki.relabel", Arguments{
				ForwardTo:      []loki.LogsReceiver{recv},
				RelabelConfigs: []*alloy_relabel.Config{rule},
				MaxCacheSize:   10,
			})
			consumer := ctrl.Exports().(Exports).Receiver.(loki.Consumer)

			batch := loki.NewBatch()
			batch.AddEntry(model.LabelSet{"foo": "bar", "app": "a"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "dropped 1"})
			batch.AddEntry(model.LabelSet{"foo": "bar", "app": "b"}, time.Now().UnixMicro(), push.Entry{Timestamp: time.Now(), Line: "dropped 2"})

			require.NoError(t, consumer.Consume(t.Context(), batch))
			require.Equal(t, 0, recv.ConsumeCalls())
		})

		t.Run("downstream error is returned", func(t *testing.T) {
			recv := env.NewReceiver(t)
			ctrl, _ := env.Run(t, "loki.relabel", Arguments{
				ForwardTo:    []loki.LogsReceiver{recv},
				MaxCacheSize: 10,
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

// Rename the kubernetes_(.*) labels without the suffix and remove them,
// then set the `environment` label to the value of the namespace.
const rc = `rule {
         regex        = "kubernetes_(.*)"
         replacement  = "$1"
         action       = "labelmap"
       }
       rule {
         regex  = "kubernetes_(.*)"
         action = "labeldrop"
       }
       rule {
         source_labels = ["namespace"]
         target_label  = "environment"
         action        = "replace"
       }
`

func TestCache(t *testing.T) {
	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		recv := env.NewReceiver(t)
		ctrl, _ := env.Run(t, "loki.relabel", Arguments{
			ForwardTo: []loki.LogsReceiver{recv},
			RelabelConfigs: []*alloy_relabel.Config{
				{
					SourceLabels: []string{"name", "A"},
					Regex:        alloy_relabel.Regexp(relabel.MustNewRegexp("(.+)")),

					Action:      "replace",
					TargetLabel: "env",
					Replacement: "staging",
				}},
			MaxCacheSize: 4,
		})
		receiver := ctrl.Exports().(Exports).Receiver

		inner, err := ctrl.GetComponent()
		require.NoError(t, err)
		c := inner.(*Component)

		e := loki.NewEntry(
			model.LabelSet{},
			push.Entry{
				Timestamp: time.Now(),
				Line:      "very important log",
			},
		)

		lsets := []model.LabelSet{
			{"name": "foo"},
			{"name": "bar"},
			{"name": "baz"},
			{"name": "qux"},
			{"name": "xyz"},
		}
		rlsets := []model.LabelSet{
			{"env": "staging", "name": "foo"},
			{"env": "staging", "name": "bar"},
			{"env": "staging", "name": "baz"},
			{"env": "staging", "name": "qux"},
			{"env": "staging", "name": "xyz"},
		}
		// Send three entries with different label sets along the receiver.
		e.Labels = lsets[0]
		require.NoError(t, env.Send(t.Context(), receiver, e))
		e.Labels = lsets[1]
		require.NoError(t, env.Send(t.Context(), receiver, e))
		e.Labels = lsets[2]
		require.NoError(t, env.Send(t.Context(), receiver, e))

		received := recv.Next(t, 3)
		require.Equal(t, "very important log", received[0].Line)
		require.Equal(t, "very important log", received[1].Line)
		require.Equal(t, "very important log", received[2].Line)

		// Let's look into the cache's structure now!
		// The cache should have stored each label set by its fingerprint.
		for i := range 3 {
			cached, ok := c.cache.Get(lsets[i].FastFingerprint())
			require.True(t, ok)

			// Each cache value should be a 1-item slice, with the correct initial
			// and relabeled values applied to it.
			require.Len(t, cached, 1)
			require.Equal(t, cached[0].original, lsets[i])
			require.Equal(t, cached[0].relabeled, rlsets[i])
		}

		// Let's send over an entry we've seen before.
		// We should've hit the cached path, with no changes to the cache's length
		// or the underlying stored value.
		e.Labels = lsets[0]
		require.NoError(t, env.Send(t.Context(), receiver, e))

		received = recv.Next(t, 1)
		require.Equal(t, "very important log", received[0].Line)

		require.Equal(t, c.cache.Len(), 3)
		cachedVal, _ := c.cache.Get(lsets[0].FastFingerprint())
		require.Len(t, cachedVal, 1)
		require.Equal(t, cachedVal[0].original, lsets[0])
		require.Equal(t, cachedVal[0].relabeled, rlsets[0])

		// Now, let's try to hit a collision.
		// These LabelSets are known to collide (string: 0f691f0e8b57a7df)
		// https://github.com/pstibrany/fnv-1a-64bit-collisions
		ls1 := model.LabelSet{"A": "K6sjsNNczPl"}
		ls2 := model.LabelSet{"A": "cswpLMIZpwt"}
		envls := model.LabelSet{"env": "staging"}
		require.Equal(t, ls1.FastFingerprint(), ls2.FastFingerprint(), "expected labelset fingerprints to collide; have we changed the hashing algorithm?")

		e.Labels = ls1
		require.NoError(t, env.Send(t.Context(), receiver, e))
		e.Labels = ls2
		require.NoError(t, env.Send(t.Context(), receiver, e))

		received = recv.Next(t, 2)
		require.Equal(t, "very important log", received[0].Line)
		require.Equal(t, "very important log", received[1].Line)

		// Both of these should be under a single, new cache key which will contain
		// both entries.
		require.Equal(t, c.cache.Len(), 4)
		cachedVal, ok := c.cache.Get(ls1.FastFingerprint())
		require.True(t, ok)
		require.Len(t, cachedVal, 2)

		require.Equal(t, cachedVal[0].original, ls1)
		require.Equal(t, cachedVal[1].original, ls2)
		require.Equal(t, cachedVal[0].relabeled, ls1.Merge(envls))
		require.Equal(t, cachedVal[1].relabeled, ls2.Merge(envls))

		// Finally, send two more entries, which should fill up the cache and evict
		// the Least Recently Used items (lsets[1], and lsets[2]).
		e.Labels = lsets[3]
		require.NoError(t, env.Send(t.Context(), receiver, e))
		e.Labels = lsets[4]
		require.NoError(t, env.Send(t.Context(), receiver, e))

		received = recv.Next(t, 2)
		require.Equal(t, "very important log", received[0].Line)
		require.Equal(t, "very important log", received[1].Line)

		require.Equal(t, c.cache.Len(), 4)
		wantKeys := []model.Fingerprint{lsets[0].FastFingerprint(), ls1.FastFingerprint(), lsets[3].FastFingerprint(), lsets[4].FastFingerprint()}
		// Keys returns the cache keys in LRU order.
		require.Equal(t, wantKeys, c.cache.Keys())
	})
}

func TestEntrySentToTwoRelabelComponents(t *testing.T) {
	// Set up two different loki.relabel components.
	stg1 := `
forward_to = []
rule {
	action       = "replace"
	target_label = "lbl"
	replacement  = "foo"
}
`
	stg2 := `
forward_to = []
rule {
	action       = "replace"
	target_label = "lbl"
	replacement  = "bar"
}
`

	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		recv1, recv2 := env.NewReceiver(t), env.NewReceiver(t)
		var args1, args2 Arguments
		require.NoError(t, syntax.Unmarshal([]byte(stg1), &args1))
		require.NoError(t, syntax.Unmarshal([]byte(stg2), &args2))
		args1.ForwardTo = []loki.LogsReceiver{recv1}
		args2.ForwardTo = []loki.LogsReceiver{recv2}

		ctrl1, _ := env.Run(t, "loki.relabel", args1)
		ctrl2, _ := env.Run(t, "loki.relabel", args2)

		// Send the same entry, and so the same labels map, to both components,
		// like a fanout does.
		entry := loki.NewEntry(
			model.LabelSet{"filename": "/var/log/app.log", "somelbl": "somevalue"},
			push.Entry{Timestamp: time.Now(), Line: "writing some text"},
		)
		require.NoError(t, env.Send(t.Context(), ctrl1.Exports().(Exports).Receiver, entry))
		require.NoError(t, env.Send(t.Context(), ctrl2.Exports().(Exports).Receiver, entry))

		received1 := recv1.Next(t, 1)
		require.Equal(t, "writing some text", received1[0].Line)
		require.Equal(t, model.LabelSet{"filename": "/var/log/app.log", "somelbl": "somevalue", "lbl": "foo"}, received1[0].Labels)

		received2 := recv2.Next(t, 1)
		require.Equal(t, "writing some text", received2[0].Line)
		require.Equal(t, model.LabelSet{"filename": "/var/log/app.log", "somelbl": "somevalue", "lbl": "bar"}, received2[0].Labels)
	})
}

func TestRuleGetter(t *testing.T) {
	lokitest.Test(t, func(t *testing.T, env lokitest.Env) {
		// Set up the component Arguments.
		originalCfg := `rule {
         action       = "keep"
		 source_labels = ["__name__"]
         regex        = "up"
       }
		forward_to = []`
		var args Arguments
		require.NoError(t, syntax.Unmarshal([]byte(originalCfg), &args))

		// Set up and start the component.
		ctrl, _ := env.Run(t, "loki.relabel", args)

		// Use the getter to retrieve the original relabeling rules.
		exports := ctrl.Exports().(Exports)
		gotOriginal := exports.Rules

		// Update the component with new relabeling rules and retrieve them.
		updatedCfg := `rule {
         action       = "drop"
		 source_labels = ["__name__"]
         regex        = "up"
       }
		forward_to = []`
		require.NoError(t, syntax.Unmarshal([]byte(updatedCfg), &args))

		require.NoError(t, ctrl.Update(args))
		exports = ctrl.Exports().(Exports)
		gotUpdated := exports.Rules

		require.NotEqual(t, gotOriginal, gotUpdated)
		require.Len(t, gotOriginal, 1)
		require.Len(t, gotUpdated, 1)

		require.Equal(t, gotOriginal[0].Action, alloy_relabel.Keep)
		require.Equal(t, gotUpdated[0].Action, alloy_relabel.Drop)
		require.Equal(t, gotUpdated[0].SourceLabels, gotOriginal[0].SourceLabels)
		require.Equal(t, gotUpdated[0].Regex, gotOriginal[0].Regex)
	})
}

func BenchmarkComponent(b *testing.B) {
	type cfg struct {
		Rcs []*alloy_relabel.Config `alloy:"rule,block,optional"`
	}
	var relabelConfigs cfg
	require.NoError(b, syntax.Unmarshal([]byte(rc), &relabelConfigs))

	// Every worker gets its own label sets, with one entry per stream, so V1
	// looks up every label set once per batch, like V2.
	newBatches := func(workers int) []loki.Batch {
		now := time.Now()
		batches := make([]loki.Batch, workers)
		for w := range batches {
			for i := range 16 {
				batches[w].Add(loki.NewStream(
					model.LabelSet{
						"filename":             model.LabelValue(fmt.Sprintf("/var/log/pods/agent/agent/%d-%d.log", w, i)),
						"kubernetes_namespace": "dev",
						"kubernetes_pod_name":  model.LabelValue(fmt.Sprintf("agent-%d-%d", w, i)),
						"foo":                  "bar",
					},
					push.Entry{Timestamp: now, Line: "very important log"},
				))
			}
		}
		return batches
	}

	newSetup := func(maxCacheSize int) func(b *testing.B, env lokitest.Env, next loki.LogsReceiver) loki.LogsReceiver {
		return func(b *testing.B, env lokitest.Env, next loki.LogsReceiver) loki.LogsReceiver {
			ctrl, _ := env.Run(b, "loki.relabel", Arguments{
				ForwardTo:      []loki.LogsReceiver{next},
				RelabelConfigs: relabelConfigs.Rcs,
				MaxCacheSize:   maxCacheSize,
			})
			return ctrl.Exports().(Exports).Receiver
		}
	}

	// Cache hit holds every label set. Cache miss is smaller than the 16 label
	// sets in one batch, so every lookup evicts the label set needed next.
	b.Run("single sender/cache hit", func(b *testing.B) {
		lokitest.BenchmarkProcessor(b, newBatches(1), newSetup(1024))
	})
	b.Run("single sender/cache miss", func(b *testing.B) {
		lokitest.BenchmarkProcessor(b, newBatches(1), newSetup(8))
	})
	b.Run("multiple senders/cache hit", func(b *testing.B) {
		lokitest.BenchmarkProcessor(b, newBatches(8), newSetup(1024))
	})
	b.Run("multiple senders/cache miss", func(b *testing.B) {
		lokitest.BenchmarkProcessor(b, newBatches(8), newSetup(8))
	})
}

func BenchmarkRelabeler(b *testing.B) {
	type cfg struct {
		Rcs []*alloy_relabel.Config `alloy:"rule,block,optional"`
	}
	var relabelConfigs cfg
	require.NoError(b, syntax.Unmarshal([]byte(rc), &relabelConfigs))
	rcs := alloy_relabel.ComponentToPromRelabelConfigs(relabelConfigs.Rcs)

	lsets := []model.LabelSet{
		{
			"filename":             "/var/log/pods/agent/agent/1.log",
			"kubernetes_namespace": "dev",
			"kubernetes_pod_name":  "agent-1",
			"foo":                  "bar",
		},
		{
			"filename":             "/var/log/pods/agent/agent/2.log",
			"kubernetes_namespace": "dev",
			"kubernetes_pod_name":  "agent-2",
			"foo":                  "bar",
		},
	}

	b.Run("cache hit", func(b *testing.B) {
		cache, err := lru.New[model.Fingerprint, []cacheItem](10)
		require.NoError(b, err)
		r := relabeler{cache: cache, rcs: rcs, metrics: newMetrics(nil)}
		r.relabel(lsets[0])

		b.ReportAllocs()
		for b.Loop() {
			r.relabel(lsets[0])
		}
	})

	b.Run("cache miss", func(b *testing.B) {
		// A cache of size 1 with two alternating label sets evicts on every call.
		cache, err := lru.New[model.Fingerprint, []cacheItem](1)
		require.NoError(b, err)
		r := relabeler{cache: cache, rcs: rcs, metrics: newMetrics(nil)}

		b.ReportAllocs()
		for i := 0; b.Loop(); i++ {
			r.relabel(lsets[i%2])
		}
	})
}
