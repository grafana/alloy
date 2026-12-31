package lokitest

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/component/common/loki"
)

// BenchmarkSink runs a sub-benchmark for V1 and V2 Loki pipelines, with an Env set up for
// that pipeline. setup returns the receiver to send to and must call delivered with
// the number of entries the component delivered.
func BenchmarkSink(
	b *testing.B,
	batches []loki.Batch,
	setup func(b *testing.B, env Env, delivered func(n int)) loki.LogsReceiver,
) {

	b.Helper()
	require.NotEmpty(b, batches)

	b.Run("pipeline v1", func(b *testing.B) {
		env := Env{pipelineV2: false}
		counter := &atomic.Int64{}
		benchmarkV1(b, batches, setup(b, env, func(n int) { counter.Add(int64(n)) }))
		waitDelivered(b, batches, counter)
		reportEntries(b, batches)
	})

	b.Run("pipeline v2", func(b *testing.B) {
		env := Env{pipelineV2: true}
		counter := &atomic.Int64{}
		benchmarkV2(b, batches, setup(b, env, func(n int) { counter.Add(int64(n)) }))
		waitDelivered(b, batches, counter)
		reportEntries(b, batches)
	})
}

// BenchmarkProcessor runs a sub-benchmark for V1 and V2 Loki pipelines, with an Env set up for
// that pipeline, for a component that receives entries and forwards them. setup builds the
// component with next as its only forward_to and returns the receiver to send to.
func BenchmarkProcessor(
	b *testing.B,
	batches []loki.Batch,
	setup func(b *testing.B, env Env, next loki.LogsReceiver) loki.LogsReceiver,
) {

	b.Helper()
	require.NotEmpty(b, batches)

	b.Run("pipeline v1", func(b *testing.B) {
		next := loki.NewLogsReceiver()
		go func() {
			for {
				select {
				case <-next.Chan():
				case <-b.Context().Done():
					return
				}
			}
		}()

		benchmarkV1(b, batches, setup(b, Env{pipelineV2: false}, next))
		reportEntries(b, batches)
	})

	b.Run("pipeline v2", func(b *testing.B) {
		next := loki.NewLogsReceiverV2(ConsumerFunc(func(context.Context, loki.Batch) error {
			return nil
		}), "lokitest")

		benchmarkV2(b, batches, setup(b, Env{pipelineV2: true}, next))
		reportEntries(b, batches)
	})
}

// benchmarkV1 sends batches to recv as entries, split across workers, and stops
// the timer.
func benchmarkV1(b *testing.B, batches []loki.Batch, recv loki.LogsReceiver) {
	workerEntries := make([][]loki.Entry, len(batches))
	for w, batch := range batches {
		for _, stream := range batch.Streams() {
			for _, e := range stream.Entries {
				workerEntries[w] = append(workerEntries[w], loki.NewEntryWithCreatedUnixMicro(stream.Labels, stream.Created(), e))
			}
		}
	}

	b.ResetTimer()
	b.ReportAllocs()

	distribute(b.N, len(batches), func(worker, iters int) {
		for range iters {
			for _, e := range workerEntries[worker] {
				// The receiver may modify the entry, so each send needs its own copy.
				// It also matches V2, where each batch must be cloned.
				select {
				case recv.Chan() <- e.Clone():
				case <-b.Context().Done():
					return
				}
			}
		}
	})
	b.StopTimer()
}

// benchmarkV2 sends batches to recv, split across workers, and stops the timer.
func benchmarkV2(b *testing.B, batches []loki.Batch, recv loki.LogsReceiver) {
	c, ok := recv.(loki.Consumer)
	require.True(b, ok, "receiver does not support Loki pipeline V2")

	b.ResetTimer()
	b.ReportAllocs()

	distribute(b.N, len(batches), func(worker, iters int) {
		for range iters {
			// Consume may modify the batch, so each call needs its own copy.
			assert.NoError(b, c.Consume(b.Context(), batches[worker].Clone()))
		}
	})
	b.StopTimer()
}

// waitDelivered waits until counter has counted every sent entry. The timer is
// stopped, so delivery is not part of the measurement.
func waitDelivered(b *testing.B, batches []loki.Batch, counter *atomic.Int64) {
	total := sentEntries(b, batches)
	require.EventuallyWithT(b, func(c *assert.CollectT) {
		assert.Equal(c, total, counter.Load())
	}, time.Minute, 10*time.Millisecond)
}

// reportEntries reports the sent entries per second.
func reportEntries(b *testing.B, batches []loki.Batch) {
	b.ReportMetric(float64(sentEntries(b, batches))/b.Elapsed().Seconds(), "entries/s")
}

// sentEntries returns how many entries the benchmark sent across all workers.
func sentEntries(b *testing.B, batches []loki.Batch) int64 {
	var total int64
	for w, batch := range batches {
		total += int64(workerIters(b.N, len(batches), w) * batch.EntryLen())
	}
	return total
}

// distribute splits n iterations across workers and runs them concurrently.
func distribute(n, workers int, work func(worker, iters int)) {
	var wg sync.WaitGroup
	for w := range workers {
		wg.Go(func() {
			work(w, workerIters(n, workers, w))
		})
	}
	wg.Wait()
}

// workerIters returns how many of n iterations worker runs.
func workerIters(n, workers, worker int) int {
	iters := n / workers
	if worker < n%workers {
		iters++
	}
	return iters
}
