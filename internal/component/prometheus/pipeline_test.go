package prometheus_test

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"testing"
	"time"

	promclient "github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/prometheus/model/labels"
	"github.com/prometheus/prometheus/storage"
	"github.com/prometheus/prometheus/tsdb/tsdbutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"
	"golang.org/x/exp/maps"

	"github.com/grafana/alloy/internal/component"
	"github.com/grafana/alloy/internal/component/prometheus"
	"github.com/grafana/alloy/internal/component/prometheus/appenders"
	"github.com/grafana/alloy/internal/component/prometheus/relabel"
	"github.com/grafana/alloy/internal/component/prometheus/remotewrite"
	"github.com/grafana/alloy/internal/component/prometheus/scrape"
	"github.com/grafana/alloy/internal/runtime/componenttest"
	"github.com/grafana/alloy/internal/service/labelstore"
	"github.com/grafana/alloy/internal/service/livedebugging"
	"github.com/grafana/alloy/internal/static/metrics/wal"
	"github.com/grafana/alloy/internal/util"
	"github.com/grafana/alloy/internal/util/testappender"
	"github.com/grafana/alloy/syntax"
)

// This test simulates a scrape -> remote_write pipeline, without actually scraping
func TestPipeline(t *testing.T) {
	tests := []struct {
		name          string
		useLabelStore bool
	}{
		{"without_labelstore", false},
		{"with_labelstore", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			destination := testappender.NewCollectingAppender()
			cfg := refTrackingConfig{useLabelStore: tt.useLabelStore}
			pipeline, ls, _ := newRemoteWritePipeline(t, util.TestLogger(t), 1, destination, cfg)
			sampleTimestamp := time.Now().UnixMilli()

			// Send metrics to our component. These will be written to the WAL and to the collecting appender
			lset1 := labels.FromStrings("foo", "bar")
			ref1 := sendMetric(t, pipeline.(storage.Appendable).Appender(t.Context()), lset1, sampleTimestamp, 12)
			require.NotZero(t, ref1)

			lset2 := labels.FromStrings("fizz", "buzz")
			ref2 := sendMetric(t, pipeline.(storage.Appendable).Appender(t.Context()), lset2, sampleTimestamp, 34)
			require.NotZero(t, ref2)

			expect := []*testappender.MetricSample{{
				Labels:    lset1,
				Timestamp: sampleTimestamp,
				Value:     12,
			}, {
				Labels:    lset2,
				Timestamp: sampleTimestamp,
				Value:     34,
			}}

			require.EventuallyWithT(t, func(t *assert.CollectT) {
				require.Len(t, destination.CollectedSamples(), 2)
				require.ElementsMatch(t, expect, maps.Values(destination.CollectedSamples()))
			}, 5*time.Second, 10*time.Millisecond, "timed out waiting for metrics to be written to destination")

			if tt.useLabelStore {
				ref := ls.GetOrAddGlobalRefID(lset1)
				require.NotZero(t, ref)
				// Append result ref should match the labelstore ref
				require.Equal(t, ref, ref1)
				localRef := ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.NotZero(t, localRef)

				ref = ls.GetOrAddGlobalRefID(lset2)
				require.NotZero(t, ref)
				// Append result ref should match the labelstore ref
				require.Equal(t, ref, ref2)
				localRef = ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.NotZero(t, localRef)
			}
		})
	}
}

// This test simulates a scrape -> relabel -> remote_write pipeline, without actually scraping
func TestRelabelPipeline(t *testing.T) {
	tests := []struct {
		name          string
		useLabelStore bool
	}{
		{"without_labelstore", false},
		{"with_labelstore", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			destination := testappender.NewCollectingAppender()
			cfg := refTrackingConfig{useLabelStore: tt.useLabelStore}
			pipeline, ls, _ := newRelabelPipeline(t, util.TestLogger(t), destination, cfg)
			sampleTimestamp := time.Now().UnixMilli()

			// Send metrics to our component. These will be written to the WAL and to the collecting appender
			lset1 := labels.FromStrings("foo", "bar")
			ref1 := sendMetric(t, pipeline.(storage.Appendable).Appender(t.Context()), lset1, sampleTimestamp, 12)
			require.NotZero(t, ref1)

			lset2 := labels.FromStrings("fizz", "buzz")
			ref2 := sendMetric(t, pipeline.(storage.Appendable).Appender(t.Context()), lset2, sampleTimestamp, 34)
			require.NotZero(t, ref2)

			expect := []*testappender.MetricSample{{
				Labels:    labels.NewBuilder(lset1).Set("lbl", "foo").Labels(),
				Timestamp: sampleTimestamp,
				Value:     12,
			}, {
				Labels:    labels.NewBuilder(lset2).Set("lbl", "foo").Labels(),
				Timestamp: sampleTimestamp,
				Value:     34,
			}}

			require.EventuallyWithT(t, func(t *assert.CollectT) {
				require.Len(t, destination.CollectedSamples(), 2)
				require.ElementsMatch(t, expect, maps.Values(destination.CollectedSamples()))
			}, 5*time.Second, 100*time.Millisecond, "timed out waiting for metrics to be written to destination")

			// ST zero samples go to the relabeled series too. Sent before the
			// local ref checks below so those also cover the ST hooks.
			hist := labels.FromStrings("hist", "x")
			app := pipeline.AppenderV2(t.Context())
			_, err := app.Append(0, lset1, sampleTimestamp+500, sampleTimestamp+1000, 56, nil, nil, storage.AppendV2Options{})
			require.NoError(t, err)
			_, err = app.Append(0, hist, sampleTimestamp+500, sampleTimestamp+1000, 0, tsdbutil.GenerateTestHistogram(1), nil, storage.AppendV2Options{})
			require.NoError(t, err)
			require.NoError(t, app.Commit())

			require.Contains(t, destination.CollectedSTZeroSamples(), labels.NewBuilder(lset1).Set("lbl", "foo").Labels().String())
			require.NotContains(t, destination.CollectedSTZeroSamples(), lset1.String())
			require.Contains(t, destination.CollectedSTZeroHistograms(), labels.NewBuilder(hist).Set("lbl", "foo").Labels().String())
			require.NotContains(t, destination.CollectedSTZeroHistograms(), hist.String())

			if tt.useLabelStore {
				ref := ls.GetOrAddGlobalRefID(lset1)
				require.NotZero(t, ref)
				// Append result ref should match the labelstore ref
				require.Equal(t, ref, ref1)
				// This was relabeled, so we shouldn't have a local ref
				localRef := ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.Zero(t, localRef)

				ref = ls.GetOrAddGlobalRefID(lset2)
				require.NotZero(t, ref)
				// Append result ref should match the labelstore ref
				require.Equal(t, ref, ref2)

				// This was relabeled, so we shouldn't have a local ref
				localRef = ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.Zero(t, localRef)

				lset1Relabeled := labels.NewBuilder(lset1).Set("lbl", "foo").Labels()
				ref = ls.GetOrAddGlobalRefID(lset1Relabeled)
				require.NotZero(t, ref)
				localRef = ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.NotZero(t, localRef)

				lset2Relabeled := labels.NewBuilder(lset2).Set("lbl", "foo").Labels()
				ref = ls.GetOrAddGlobalRefID(lset2Relabeled)
				require.NotZero(t, ref)
				localRef = ls.GetLocalRefID("prometheus.remote_write.test", ref)
				require.NotZero(t, localRef)
			}
		})
	}
}

type refTrackingConfig struct {
	useLabelStore bool
}

func (ref refTrackingConfig) TestNameString() string {
	if ref.useLabelStore {
		return "labelstore"
	}

	return "seriesrefmapping"
}

// go test -bench="BenchmarkPipelines" ./internal/component/prometheus -run ^$ -benchmem -count 6 -benchtime 5s | tee benchmarks
// benchstat -row ".name /pipeline /remotewritecomponents /new-metrics" -filter "/new-metrics:(10 OR 1000)" -col /reftrackingconfig benchmarks
// benchstat -row ".name /pipeline /remotewritecomponents /concurrent-existing-metrics" -filter "/concurrent-existing-metrics:(10 OR 1000)" -col /reftrackingconfig benchmarks
func BenchmarkPipelines(b *testing.B) {
	pipelineTypes := []struct {
		name            string
		pipelineBuilder func(t testing.TB, logger *slog.Logger, rwComponents int, refTrackingConfig refTrackingConfig) (storage.AppendableV2, labelstore.LabelStore, clearCacheFunc)
	}{
		{
			name: "remote_write",
			pipelineBuilder: func(t testing.TB, logger *slog.Logger, rwComponents int, refTrackingConfig refTrackingConfig) (storage.AppendableV2, labelstore.LabelStore, clearCacheFunc) {
				return newRemoteWritePipeline(t, logger, rwComponents, appenders.Noop{}, refTrackingConfig)
			},
		},
		{
			name: "relabel-remote_write",
			pipelineBuilder: func(t testing.TB, logger *slog.Logger, _ int, refTrackingConfig refTrackingConfig) (storage.AppendableV2, labelstore.LabelStore, clearCacheFunc) {
				return newRelabelPipeline(t, logger, appenders.Noop{}, refTrackingConfig)
			},
		},
	}

	testConfigs := []struct {
		numberOfRWComponents int
		refTrackingConfig    refTrackingConfig
		skipFor              map[string]struct{}
	}{
		{
			numberOfRWComponents: 1,
			refTrackingConfig: refTrackingConfig{
				useLabelStore: true,
			},
		},
		{
			numberOfRWComponents: 1,
			refTrackingConfig: refTrackingConfig{
				useLabelStore: false,
			},
		},
		{
			numberOfRWComponents: 2,
			refTrackingConfig: refTrackingConfig{
				useLabelStore: true,
			},
			skipFor: map[string]struct{}{"relabel-remote_write": {}},
		},
		{
			numberOfRWComponents: 2,
			refTrackingConfig: refTrackingConfig{
				useLabelStore: false,
			},
			skipFor: map[string]struct{}{"relabel-remote_write": {}},
		},
	}

	// Simulates appending various numbers of new metrics sequentially
	numberOfMetrics := []int{10, 1000}
	for _, n := range numberOfMetrics {
		for _, pipelineType := range pipelineTypes {
			for _, config := range testConfigs {
				if _, skip := config.skipFor[pipelineType.name]; skip {
					continue
				}

				testName := fmt.Sprintf("pipeline=%s/remotewritecomponents=%d/reftrackingconfig=%s/new-metrics=%d",
					pipelineType.name, config.numberOfRWComponents, config.refTrackingConfig.TestNameString(), n)

				b.Run(testName, func(b *testing.B) {
					pipeline, _, clearCache := pipelineType.pipelineBuilder(b, util.TestLogger(b), config.numberOfRWComponents, config.refTrackingConfig)
					metrics := setupMetrics(n)
					b.ReportAllocs()
					b.ResetTimer()

					for b.Loop() {
						a := pipeline.(storage.Appendable).Appender(b.Context())
						for i, metric := range metrics {
							a.Append(0, metric, time.Now().UnixMilli(), float64(i))
						}
						a.Commit()

						b.StopTimer()
						clearCache()
						b.StartTimer()
					}
				})
			}
		}
	}

	// Simulate concurrently appending from multiple scrapers for known metrics
	concurrency := []int{10, 1000}
	for _, c := range concurrency {
		for _, pipelineType := range pipelineTypes {
			for _, config := range testConfigs {
				if _, skip := config.skipFor[pipelineType.name]; skip {
					continue
				}
				testName := fmt.Sprintf("pipeline=%s/remotewritecomponents=%d/reftrackingconfig=%s/concurrent-existing-metrics=%d",
					pipelineType.name, config.numberOfRWComponents, config.refTrackingConfig.TestNameString(), c)

				b.Run(testName, func(b *testing.B) {
					pipeline, _, _ := pipelineType.pipelineBuilder(b, util.TestLogger(b), config.numberOfRWComponents, config.refTrackingConfig)
					var metricsForAppenders [][]labels.Labels
					numMetrics := 1000
					for appenderIndex := range c {
						metrics := setupMetrics(numMetrics, fmt.Sprintf("concurrency-%d", appenderIndex))

						// Send them through once so further appends can use "known refs"
						a := pipeline.(storage.Appendable).Appender(b.Context())
						for metricIndex, metric := range metrics {
							expectedRef := storage.SeriesRef(appenderIndex*numMetrics + metricIndex + 1)
							ref, err := a.Append(expectedRef, metric, time.Now().UnixMilli(), float64(metricIndex))
							require.NoError(b, err)
							require.Equal(b, expectedRef, ref)
						}
						require.NoError(b, a.Commit())

						metricsForAppenders = append(metricsForAppenders, metrics)
					}
					b.ReportAllocs()
					b.ResetTimer()

					for b.Loop() {
						var wg sync.WaitGroup
						errCh := make(chan error, 1)

						reportErr := func(err error) {
							if err == nil {
								return
							}
							select {
							case errCh <- err:
							default:
							}
						}

						for appenderIndex := range c {
							wg.Add(1)
							go func(appenderIndex int) {
								defer wg.Done()

								a := pipeline.(storage.Appendable).Appender(b.Context())
								for metricIndex, metric := range metricsForAppenders[appenderIndex] {
									ref := storage.SeriesRef(appenderIndex*numMetrics + metricIndex + 1)
									_, err := a.Append(ref, metric, time.Now().UnixMilli(), float64(metricIndex))
									if err != nil {
										reportErr(fmt.Errorf("append failed for appender=%d metric=%d: %w", appenderIndex, metricIndex, err))
										return
									}
								}
								if err := a.Commit(); err != nil {
									reportErr(fmt.Errorf("commit failed for appender=%d: %w", appenderIndex, err))
								}
							}(appenderIndex)
						}

						wg.Wait()
						select {
						case err := <-errCh:
							b.Fatal(err)
						default:
						}
					}
				})
			}
		}
	}
}

func setupMetrics(numberOfMetrics int, extraLabels ...string) []labels.Labels {
	metrics := make([]labels.Labels, 0, numberOfMetrics)
	for i := range numberOfMetrics {
		key := fmt.Sprintf("metric-%d", i)
		value := strconv.Itoa(i)
		lbls := labels.FromStrings(key, value)
		for _, extraLabel := range extraLabels {
			lbls = labels.NewBuilder(lbls).Set(extraLabel, "value").Labels()
		}
		metrics = append(metrics, lbls)
	}
	return metrics
}

type clearCacheFunc = func()

func newRemoteWritePipeline(t testing.TB, logger *slog.Logger, numberOfRemoteWriteComponents int, destination storage.Appender, config refTrackingConfig) (storage.AppendableV2, labelstore.LabelStore, clearCacheFunc) {
	ls := labelstore.New(logger, promclient.DefaultRegisterer, config.useLabelStore)

	destAppendable := testappender.ConstantAppendable{Inner: destination}

	rwAppendables := make([]storage.AppendableV2, 0, numberOfRemoteWriteComponents)
	for range numberOfRemoteWriteComponents {
		rwAppendable := newRemoteWriteComponent(t, logger, ls, destAppendable)
		rwAppendables = append(rwAppendables, rwAppendable)
	}
	pipelineAppendable := prometheus.NewFanout(rwAppendables, "", promclient.DefaultRegisterer, ls)
	scrapeInterceptor := scrape.NewInterceptor("prometheus.scrape.test", noopDebugDataPublisher{}, pipelineAppendable, func() string { return "" })

	return scrapeInterceptor, ls, func() {
		pipelineAppendable.Clear()
		ls.Clear()
	}
}

func newRelabelPipeline(t testing.TB, logger *slog.Logger, destination storage.Appender, config refTrackingConfig) (storage.AppendableV2, labelstore.LabelStore, clearCacheFunc) {
	ls := labelstore.New(logger, promclient.DefaultRegisterer, config.useLabelStore)

	destAppendable := testappender.ConstantAppendable{Inner: destination}
	rwAppendable := newRemoteWriteComponent(t, logger, ls, destAppendable)
	relabelAppendable := newRelabelComponent(t, logger, []storage.AppendableV2{rwAppendable}, ls)
	pipelineAppendable := prometheus.NewFanout([]storage.AppendableV2{relabelAppendable}, "", promclient.DefaultRegisterer, ls)
	scrapeInterceptor := scrape.NewInterceptor("prometheus.scrape.test", noopDebugDataPublisher{}, pipelineAppendable, func() string { return "" })

	return scrapeInterceptor, ls, func() {
		pipelineAppendable.Clear()
		ls.Clear()
	}
}

func newRemoteWriteComponent(t testing.TB, logger *slog.Logger, ls labelstore.LabelStore, destination storage.AppendableV2) storage.AppendableV2 {
	walDir := t.TempDir()

	walStorage, err := wal.NewStorage(logger, promclient.NewRegistry(), walDir)
	require.NoError(t, err)

	store := storage.NewFanout(logger.With("subcomponent", "fanout"), walStorage, testStorage{destination: destination})

	t.Cleanup(func() {
		store.Close()
		walStorage.Close()
	})

	return remotewrite.NewInterceptor("prometheus.remote_write.test", &atomic.Bool{}, noopDebugDataPublisher{}, ls, store)
}

type testStorage struct {
	// Embed Queryable/ChunkQueryable for compatibility, but don't actually implement it.
	storage.Queryable
	storage.ChunkQueryable

	destination storage.AppendableV2
}

func (t testStorage) Appender(ctx context.Context) storage.Appender {
	return t.destination.(storage.Appendable).Appender(ctx)
}

func (t testStorage) StartTime() (int64, error) {
	return 0, nil
}

func (t testStorage) Close() error {
	return nil
}

func (t testStorage) AppenderV2(_ context.Context) storage.AppenderV2 {
	panic("AppenderV2 not implemented")
}

func newRelabelComponent(t testing.TB, logger *slog.Logger, forwardTo []storage.AppendableV2, ls labelstore.LabelStore) storage.AppendableV2 {
	cfg := `forward_to = []
			rule {
				action       = "replace"
				target_label = "lbl"
				replacement  = "foo"
			}`
	var args relabel.Arguments
	require.NoError(t, syntax.Unmarshal([]byte(cfg), &args))
	args.ForwardTo = forwardTo

	tc, err := componenttest.NewControllerFromID(logger, "prometheus.relabel")
	require.NoError(t, err)
	go func() {
		err = tc.Run(componenttest.TestContext(t), args, func(opts component.Options) component.Options {
			inner := opts.GetServiceData
			opts.GetServiceData = func(name string) (any, error) {
				if name == labelstore.ServiceName {
					return ls, nil
				}
				return inner(name)
			}
			return opts
		})
		require.NoError(t, err)
	}()
	require.NoError(t, tc.WaitRunning(5*time.Second))

	return tc.Exports().(relabel.Exports).Receiver
}

func sendMetric(t testing.TB, appender storage.Appender, labels labels.Labels, time int64, value float64) uint64 {
	ref, err := appender.Append(0, labels, time, value)
	require.NoError(t, err)
	require.NoError(t, appender.Commit())

	return uint64(ref)
}

// noopDebugDataPublisher is a no-op implementation of livedebugging.DebugDataPublisher for testing.
type noopDebugDataPublisher struct{}

func (n noopDebugDataPublisher) IsActive(livedebugging.ComponentID) bool { return false }

func (n noopDebugDataPublisher) PublishIfActive(livedebugging.Data) {}
