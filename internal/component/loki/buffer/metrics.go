package buffer

import (
	"github.com/prometheus/client_golang/prometheus"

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
	m.bytes.DeletePartialMatch(labels)
	m.effectiveRetention.DeletePartialMatch(labels)
}
