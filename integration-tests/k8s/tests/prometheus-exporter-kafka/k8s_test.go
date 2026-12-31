package prometheusexporterkafka

import (
	"testing"

	"github.com/grafana/alloy/integration-tests/k8s/deps"
	"github.com/grafana/alloy/integration-tests/k8s/harness"
)

const testName = "prometheus-exporter-kafka"

var kafkaMetrics = []string{
	"kafka_broker_info",
	"kafka_brokers",
	// kafka_consumer_lag_extrapolation is not reported, because the exporter
	// uses interpolation here.
	"kafka_consumer_lag_interpolation",
	"kafka_consumer_lag_millis",
	"kafka_consumergroup_current_offset",
	"kafka_consumergroup_current_offset_sum",
	"kafka_consumergroup_members",
	"kafka_consumergroup_uncommitted_offsets",
	"kafka_consumergroup_uncommitted_offsets_sum",
	"kafka_exporter_build_info",
	"kafka_topic_partition_current_offset",
	"kafka_topic_partition_in_sync_replica",
	"kafka_topic_partition_leader",
	"kafka_topic_partition_leader_is_preferred",
	"kafka_topic_partition_oldest_offset",
	"kafka_topic_partition_replicas",
	"kafka_topic_partition_under_replicated_partition",
	"kafka_topic_partitions",
}

// TestPrometheusExporterKafka keeps a consumer group busy on a real broker.
// prometheus.exporter.kafka must report broker, topic and consumer group
// metrics.
func TestPrometheusExporterKafka(t *testing.T) {
	const (
		topic = "test_topic"
		// ignoredTopic exists on the broker but the exporter excludes it.
		ignoredTopic = "ignored_topic"
		group        = "test_consumer_group"
	)

	ns := deps.NewNamespace(deps.NamespaceOptions{
		Name:   "test-prometheus-exporter-kafka",
		Labels: map[string]string{"alloy-integration-test": "true"},
	})
	kafka := deps.NewKafka(deps.KafkaOptions{
		Namespace: ns.Name(),
		Topics:    []string{topic, ignoredTopic},
	})
	kafkaGen := deps.NewKafkaGen(deps.KafkaGenOptions{
		Kafka: kafka,
		Topic: topic,
		Group: group,
	})
	mimir := deps.NewMimir(deps.MimirOptions{Namespace: ns.Name()})
	alloy := deps.NewAlloy(deps.AlloyOptions{
		Namespace:  ns.Name(),
		Release:    "alloy-test-prometheus-exporter-kafka",
		ConfigPath: "./config/config.alloy",
		ValuesPath: "./config/alloy-values.yaml",
	})
	harness.Setup(t, harness.Options{
		Dependencies: []harness.Dependency{ns, kafka, kafkaGen, mimir, alloy},
	})

	mimir.AssertMetricNames(t, testName, kafkaMetrics)

	// The broker, topic and consumer group values must be real, not just
	// present.
	mimir.AssertSamplesPositive(t, testName, []string{
		"kafka_brokers",
		"kafka_topic_partition_current_offset",
		"kafka_consumergroup_current_offset",
	})

	mimir.AssertMetricWithLabels(t, testName, "kafka_broker_info", "id", "address")

	// Label names are part of the metrics' contract. A single partition topic
	// is read by a single group.
	topicLabels := map[string]string{"topic": topic}
	partitionLabels := map[string]string{"topic": topic, "partition": "0"}
	groupLabels := map[string]string{"consumergroup": group, "topic": topic}
	groupPartitionLabels := map[string]string{"consumergroup": group, "topic": topic, "partition": "0"}
	for metric, labels := range map[string]map[string]string{
		"kafka_topic_partitions":                      topicLabels,
		"kafka_topic_partition_current_offset":        partitionLabels,
		"kafka_topic_partition_oldest_offset":         partitionLabels,
		"kafka_topic_partition_leader":                partitionLabels,
		"kafka_topic_partition_replicas":              partitionLabels,
		"kafka_consumergroup_current_offset":          groupPartitionLabels,
		"kafka_consumergroup_uncommitted_offsets":     groupPartitionLabels,
		"kafka_consumergroup_current_offset_sum":      groupLabels,
		"kafka_consumergroup_uncommitted_offsets_sum": groupLabels,
		"kafka_consumergroup_members":                 {"consumergroup": group},
	} {
		mimir.AssertMetricNamesWithLabels(t, testName, []string{metric}, labels)
	}

	// kafka_cluster_name = "exporter=filtered" becomes a constant label on
	// broker, topic and group metrics, and topics_exclude_regex drops the
	// ignored topic. The topic exists on the broker, so its absence is the
	// filter's doing.
	mimir.AssertMetricNamesWithLabels(t, testName, []string{
		"kafka_brokers",
		"kafka_broker_info",
		"kafka_topic_partitions",
		"kafka_consumergroup_members",
	}, map[string]string{"exporter": "filtered"})
	mimir.AssertNoSeries(t, testName, "kafka_topic_partitions", map[string]string{"topic": ignoredTopic})
	mimir.AssertNoSeries(t, testName, "kafka_topic_partition_current_offset", map[string]string{"topic": ignoredTopic})
}
