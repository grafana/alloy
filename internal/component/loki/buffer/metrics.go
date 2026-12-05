package buffer

import (
	"maps"
	"slices"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.uber.org/atomic"

	"github.com/grafana/alloy/internal/util"
)

// Reasons an entry was neither stored nor forwarded.
const (
	reasonQueueFull        = "queue_full"
	reasonUnknownPartition = "unknown_partition"
	reasonSpoolFull        = "forward_spool_full"
	reasonDiskFull         = "disk_full"
	reasonWriteError       = "write_error"
)

type metrics struct {
	capturedEntries    *prometheus.CounterVec
	capturedBytes      *prometheus.CounterVec
	droppedEntries     *prometheus.CounterVec
	flushedEntries     *prometheus.CounterVec
	flushedBytes       *prometheus.CounterVec
	forwardedEntries   *prometheus.CounterVec
	forwardedBytes     *prometheus.CounterVec
	spooledEntries     *prometheus.CounterVec
	skippedEntries     *prometheus.CounterVec
	unreadableSegments *prometheus.CounterVec
	bytes              *prometheus.GaugeVec
	effectiveRetention *prometheus.GaugeVec
}

func newMetrics(reg prometheus.Registerer) *metrics {
	m := &metrics{
		capturedEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_captured_entries_total",
			Help: "Number of entries written to a partition.",
		}, []string{"partition"}),
		capturedBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_captured_bytes_total",
			Help: "Estimated bytes of entries written to a partition, before compression.",
		}, []string{"partition"}),
		droppedEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_dropped_entries_total",
			Help: "Number of entries that were neither stored nor forwarded, by reason. The partition label is empty for queue_full and unknown_partition.",
		}, []string{"partition", "reason"}),
		flushedEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_flushed_entries_total",
			Help: "Number of buffered entries replayed to forward_to.",
		}, []string{"partition"}),
		flushedBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_flushed_bytes_total",
			Help: "Estimated bytes of buffered entries replayed to forward_to.",
		}, []string{"partition"}),
		forwardedEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_forwarded_entries_total",
			Help: "Number of entries that match a live activation and were sent to forward_to instead of stored.",
		}, []string{"partition"}),
		forwardedBytes: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_forwarded_bytes_total",
			Help: "Estimated bytes of entries that match a live activation and were sent to forward_to instead of stored.",
		}, []string{"partition"}),
		spooledEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_forward_spooled_entries_total",
			Help: "Number of entries to forward that waited on disk because the live queue was full or Alloy was stopping.",
		}, []string{"partition"}),
		skippedEntries: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_replay_skipped_entries_total",
			Help: "Number of matching entries not replayed because an earlier activation already replayed them.",
		}, []string{"partition"}),
		unreadableSegments: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "loki_buffer_unreadable_segments_total",
			Help: "Number of segments whose rest a replay skipped because it couldn't be read.",
		}, []string{"partition"}),
		bytes: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "loki_buffer_bytes",
			Help: "Bytes a partition uses on disk.",
		}, []string{"partition"}),
		effectiveRetention: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "loki_buffer_effective_retention_seconds",
			Help: "Estimated time a partition retains entries: the lower of max_age and max_bytes divided by the recent ingest rate.",
		}, []string{"partition"}),
	}

	if reg != nil {
		m.capturedEntries = util.MustRegisterOrGet(reg, m.capturedEntries).(*prometheus.CounterVec)
		m.capturedBytes = util.MustRegisterOrGet(reg, m.capturedBytes).(*prometheus.CounterVec)
		m.droppedEntries = util.MustRegisterOrGet(reg, m.droppedEntries).(*prometheus.CounterVec)
		m.flushedEntries = util.MustRegisterOrGet(reg, m.flushedEntries).(*prometheus.CounterVec)
		m.flushedBytes = util.MustRegisterOrGet(reg, m.flushedBytes).(*prometheus.CounterVec)
		m.forwardedEntries = util.MustRegisterOrGet(reg, m.forwardedEntries).(*prometheus.CounterVec)
		m.forwardedBytes = util.MustRegisterOrGet(reg, m.forwardedBytes).(*prometheus.CounterVec)
		m.spooledEntries = util.MustRegisterOrGet(reg, m.spooledEntries).(*prometheus.CounterVec)
		m.skippedEntries = util.MustRegisterOrGet(reg, m.skippedEntries).(*prometheus.CounterVec)
		m.unreadableSegments = util.MustRegisterOrGet(reg, m.unreadableSegments).(*prometheus.CounterVec)
		m.bytes = util.MustRegisterOrGet(reg, m.bytes).(*prometheus.GaugeVec)
		m.effectiveRetention = util.MustRegisterOrGet(reg, m.effectiveRetention).(*prometheus.GaugeVec)
	}
	return m
}

// deletePartition removes the series of a partition that was removed from
// the config.
func (m *metrics) deletePartition(name string) {
	labels := prometheus.Labels{"partition": name}
	m.capturedEntries.DeletePartialMatch(labels)
	m.capturedBytes.DeletePartialMatch(labels)
	m.droppedEntries.DeletePartialMatch(labels)
	m.flushedEntries.DeletePartialMatch(labels)
	m.flushedBytes.DeletePartialMatch(labels)
	m.forwardedEntries.DeletePartialMatch(labels)
	m.forwardedBytes.DeletePartialMatch(labels)
	m.spooledEntries.DeletePartialMatch(labels)
	m.skippedEntries.DeletePartialMatch(labels)
	m.unreadableSegments.DeletePartialMatch(labels)
	m.bytes.DeletePartialMatch(labels)
	m.effectiveRetention.DeletePartialMatch(labels)
}

// activationCollector exposes what each activation replayed, forwarded and
// lost. It reads the saved state on every scrape, so the counters continue
// across restarts instead of resetting.
type activationCollector struct {
	store atomic.Pointer[stateStore]

	replayed  *prometheus.Desc
	forwarded *prometheus.Desc
	lost      *prometheus.Desc
	coverage  *prometheus.Desc
	done      *prometheus.Desc
	unclean   *prometheus.Desc
}

var _ prometheus.Collector = (*activationCollector)(nil)

// registerActivationCollector registers the collector of store's activation
// metrics with reg. If a collector is already registered, for example by an
// earlier instance of the component, it reads from store from now on.
func registerActivationCollector(reg prometheus.Registerer, store *stateStore) {
	if reg == nil {
		return
	}
	c := &activationCollector{
		replayed: prometheus.NewDesc("loki_buffer_activation_replayed_entries_total",
			"Number of entries replayed for an activation from a partition.", []string{"activation", "partition"}, nil),
		forwarded: prometheus.NewDesc("loki_buffer_activation_forwarded_entries_total",
			"Number of entries of a partition forwarded for an activation.", []string{"activation", "partition"}, nil),
		lost: prometheus.NewDesc("loki_buffer_activation_lost_entries_total",
			"Number of entries of a partition that match an activation but weren't replayed or forwarded, by reason.", []string{"activation", "partition", "reason"}, nil),
		coverage: prometheus.NewDesc("loki_buffer_activation_coverage_start_timestamp_seconds",
			"Earliest time from which a partition held everything it captured when an activation's replay read it, never earlier than the start of the replay window.", []string{"activation", "partition"}, nil),
		done: prometheus.NewDesc("loki_buffer_activation_replay_done",
			"1 once the replay of an activation finished or stopped at replay_max_bytes, 0 before.", []string{"activation"}, nil),
		unclean: prometheus.NewDesc("loki_buffer_unclean_restarts_total",
			"Number of starts after a run that didn't stop cleanly. Entries not yet written to disk may have been lost then.", nil, nil),
	}
	c.store.Store(store)
	util.MustRegisterOrGet(reg, c).(*activationCollector).store.Store(store)
}

func (c *activationCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- c.replayed
	ch <- c.forwarded
	ch <- c.lost
	ch <- c.coverage
	ch <- c.done
	ch <- c.unclean
}

func (c *activationCollector) Collect(ch chan<- prometheus.Metric) {
	reports, unclean := c.store.Load().reports(time.Now())
	ch <- prometheus.MustNewConstMetric(c.unclean, prometheus.CounterValue, float64(unclean))

	for _, rep := range reports {
		done := 0.0
		if rep.done {
			done = 1
		}
		ch <- prometheus.MustNewConstMetric(c.done, prometheus.GaugeValue, done, rep.label)

		for _, name := range slices.Sorted(maps.Keys(rep.partitions)) {
			p := rep.partitions[name]
			ch <- prometheus.MustNewConstMetric(c.replayed, prometheus.CounterValue, float64(p.replayed), rep.label, name)
			ch <- prometheus.MustNewConstMetric(c.forwarded, prometheus.CounterValue, float64(p.forwarded), rep.label, name)
			for _, reason := range slices.Sorted(maps.Keys(p.lost)) {
				ch <- prometheus.MustNewConstMetric(c.lost, prometheus.CounterValue, float64(p.lost[reason]), rep.label, name, reason)
			}
			if !p.coverage.IsZero() {
				ch <- prometheus.MustNewConstMetric(c.coverage, prometheus.GaugeValue, float64(p.coverage.UnixNano())/1e9, rep.label, name)
			}
		}
	}
}
