---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.kafka/
aliases:
  - ../otelcol.receiver.kafka/ # /docs/alloy/latest/reference/otelcol.receiver.kafka/
description: Learn about otelcol.receiver.kafka
labels:
  stage: general-availability
  products:
    - oss
title: otelcol.receiver.kafka
---

# `otelcol.receiver.kafka`

`otelcol.receiver.kafka` accepts telemetry data from a Kafka broker and forwards it to other `otelcol.*` components.

{{< admonition type="note" >}}
`otelcol.receiver.kafka` is a wrapper over the upstream OpenTelemetry Collector [`kafka`][] receiver.
Bug reports or feature requests will be redirected to the upstream repository, if necessary.

[`kafka`]: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/{{< param "OTEL_VERSION" >}}/receiver/kafkareceiver
{{< /admonition >}}

You can specify multiple `otelcol.receiver.kafka` components by giving them different labels.

## Usage

```alloy
otelcol.receiver.kafka "<LABEL>" {
  brokers          = ["<BROKER_ADDR>"]
  protocol_version = "<PROTOCOL_VERSION>"

  output {
    metrics = [...]
    logs    = [...]
    traces  = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.receiver.kafka`:

| Name                                       | Type           | Description                                                                                                           | Default            | Required |
| ------------------------------------------ | -------------- | --------------------------------------------------------------------------------------------------------------------- | ------------------ | -------- |
| `brokers`                                  | `list(string)` | Kafka brokers to connect to.                                                                                          | `[]`               | yes      |
| `protocol_version`                         | `string`       | Kafka protocol version to use.                                                                                        | `""`               | yes      |
| `client_id`                                | `string`       | Consumer client ID to use.                                                                                            | `"otel-collector"` | no       |
| `dial_timeout`                             | `duration`     | Timeout for establishing a connection to a broker.                                                                    | `"10s"`            | no       |
| `conn_idle_timeout`                        | `duration`     | Time after which idle connections are not reused and may be closed.                                                   | `"9m"`             | no       |
| `encoding`                                 | `string`       | (Deprecated) Encoding of payload read from Kafka.                                                                     | `"otlp_proto"`     | no       |
| `group_id`                                 | `string`       | Consumer group to consume messages from.                                                                              | `"otel-collector"` | no       |
| `group_instance_id`                        | `string`       | A unique identifier for the consumer instance within a consumer group.                                                | `""`               | no       |
| `group_rebalance_strategy`                 | `string`       | (Deprecated: use `group_rebalance_strategies` instead) The strategy used to assign partitions to consumers within a consumer group. Mutually exclusive with `group_rebalance_strategies`. | `"range"`          | no       |
| `group_rebalance_strategies`               | `list(string)` | The ordered list of strategies to advertise to the group coordinator. Mutually exclusive with `group_rebalance_strategy`. | `[]`               | no       |
| `heartbeat_interval`                       | `duration`     | The expected time between heartbeats to the consumer coordinator when using Kafka group management.                   | `"3s"`             | no       |
| `initial_offset`                           | `string`       | Initial offset to use if no offset was previously committed.                                                          | `"latest"`         | no       |
| `max_fetch_size`                           | `int`          | The maximum number of message bytes to fetch in a request.                                                            | `1048576`          | no       |
| `max_fetch_wait`                           | `duration`     | The maximum amount of time the broker should wait for `min_fetch_size` bytes to be available before returning anyway. | `"250ms"`          | no       |
| `max_decompress_batch_bytes`               | `int`          | Maximum size in bytes of a decompressed record batch. Larger batches are rejected.                                    | `1073741824`       | no       |
| `max_partition_fetch_size`                 | `int`          | The default number of message bytes to fetch per partition in a request.                                              | `1048576`          | no       |
| `min_fetch_size`                           | `int`          | The minimum number of message bytes to fetch in a request.                                                            | `1`                | no       |
| `rack_id`                                  | `string`       | The rack identifier for this client. Used for rack-aware replica selection when supported by the brokers.             | `""`               | no       |
| `resolve_canonical_bootstrap_servers_only` | `bool`         | Whether to resolve then reverse-lookup broker IP addresses during startup. Deprecated: now a no-op after the upstream Kafka client migration from `sarama` to `franz-go`. | `false`            | no       |
| `session_timeout`                          | `duration`     | The request timeout for detecting client failures when using Kafka group management.                                  | `"10s"`            | no       |
| `use_leader_epoch`                         | `bool`         | Whether to use leader epoch for log truncation detection (KIP-320).                                                   | `true`             | no       |

For `max_fetch_size`, the value `0` means no limit.

For `max_partition_fetch_size`, this setting controls the maximum bytes to fetch per partition.
If a single record batch is larger than this value, the broker will still return it to ensure the consumer can make progress.
This setting only applies when using the franz-go client.

The `rack_id` setting enables rack-aware replica selection.
When configured and brokers support a rack-aware replica selector, the client will prefer fetching from the closest replica.

The `use_leader_epoch` setting is experimental and controls whether the consumer uses leader epochs (KIP-320) for detecting log truncation.
When enabled, the consumer uses the leader epoch returned by brokers to detect log truncation.
Setting this to `false` clears the leader epoch from fetch offsets, disabling KIP-320.
Disabling can improve compatibility with brokers that don't fully support leader epochs (for example, Azure Event Hubs), but you lose automatic log-truncation safety.

`initial_offset` must be either `"latest"` or `"earliest"`.

The `group_rebalance_strategy` argument determines how Kafka distributes topic partitions among the consumers in the group during rebalances.
Supported strategies are:

- `range`: This strategy assigns partitions to consumers based on a range.
  It aims to distribute partitions evenly across consumers, but it can lead to uneven distribution if the number of partitions is not a multiple of the number of consumers.
  For more information, refer to the Kafka RangeAssignor documentation, see [RangeAssignor][].
- `roundrobin`: This strategy assigns partitions to consumers in a round-robin fashion.
  It ensures a more even distribution of partitions across consumers, especially when the number of partitions is not a multiple of the number of consumers.
  For more information, refer to the Kafka RoundRobinAssignor documentation, see [RoundRobinAssignor][].
- `sticky`: This strategy aims to maintain the same partition assignments during rebalances as much as possible.
  It minimizes the number of partition movements, which can be beneficial for stateful consumers.
  For more information, refer to the Kafka StickyAssignor documentation, see [StickyAssignor][].
- `cooperative-sticky`: This strategy uses incremental cooperative rebalancing to reduce partition movement during rebalances.
  For more information, refer to the Kafka CooperativeStickyAssignor documentation, refer to [CooperativeStickyAssignor][].

Use `group_rebalance_strategies` to advertise more than one strategy to the group coordinator, in order of preference.
It accepts the same values as `group_rebalance_strategy`:

```alloy
group_rebalance_strategies = ["cooperative-sticky", "range"]
```

{{< admonition type="note" >}}
The upstream OpenTelemetry Collector setting behind `group_rebalance_strategy` is deprecated in favor of `group_rebalance_strategies`.
`group_rebalance_strategy` continues to work, and the `range` default is unchanged.
The two arguments are mutually exclusive, so setting both fails to load.
{{< /admonition >}}

Using a `group_instance_id` is useful for stateful consumers or when you need to ensure that a specific consumer instance is always assigned the same set of partitions.

- If `group_instance_id` is set to a non-empty string, the consumer is treated as a static member of the group.
  This means that the consumer will maintain its partition assignments across restarts and rebalances, as long as it rejoins the group with the same `group_instance_id`.
- If `group_instance_id` is set to an empty string (or not set), the consumer is treated as a dynamic member.
  In this case, the consumer's partition assignments may change during rebalances.

[RangeAssignor]: https://kafka.apache.org/31/javadoc/org/apache/kafka/clients/consumer/RangeAssignor.html
[RoundRobinAssignor]: https://kafka.apache.org/31/javadoc/org/apache/kafka/clients/consumer/RoundRobinAssignor.html
[StickyAssignor]: https://kafka.apache.org/31/javadoc/org/apache/kafka/clients/consumer/StickyAssignor.html
[CooperativeStickyAssignor]: https://kafka.apache.org/31/javadoc/org/apache/kafka/clients/consumer/CooperativeStickyAssignor.html

## Blocks

You can use the following blocks with `otelcol.receiver.kafka`:

{{< docs/alloy-config >}}

| Block                                            | Description                                                                                | Required |
| ------------------------------------------------ | ------------------------------------------------------------------------------------------ | -------- |
| [`output`][output]                               | Configures where to send received telemetry data.                                          | yes      |
| [`authentication`][authentication]               | Configures authentication for connecting to Kafka brokers.                                 | no       |
| `authentication` > [`kerberos`][kerberos]        | Authenticates against Kafka brokers with Kerberos.                                         | no       |
| `authentication` > [`plaintext`][plaintext]      | (Deprecated) Authenticates against Kafka brokers with plaintext.                           | no       |
| `authentication` > [`sasl`][sasl]                | Authenticates against Kafka brokers with SASL.                                             | no       |
| `authentication` > `sasl` > [`aws_msk`][aws_msk] | Additional SASL parameters when using AWS_MSK_IAM_OAUTHBEARER.                             | no       |
| `authentication` > [`tls`][tls]                  | (Deprecated) Configures TLS for connecting to the Kafka brokers.                           | no       |
| `authentication` > `tls` > [`tpm`][tpm]          | (Deprecated) Configures TPM settings for the TLS `key_file`.                               | no       |
| [`autocommit`][autocommit]                       | Configures how to automatically commit updated topic offsets to back to the Kafka brokers. | no       |
| [`debug_metrics`][debug_metrics]                 | Configures the metrics which this component generates to monitor its state.                | no       |
| [`logs`][logs]                                   | Configures how to send logs to Kafka brokers.                                              | no       |
| [`error_backoff`][error_backoff]                 | Configures how to handle errors when receiving messages from Kafka.                        | no       |
| [`header_extraction`][header_extraction]         | Extract headers from Kafka records.                                                        | no       |
| [`message_marking`][message_marking]             | Configures when Kafka messages are marked as read.                                         | no       |
| [`metadata`][metadata]                           | Configures how to retrieve metadata from Kafka brokers.                                    | no       |
| `metadata` > [`retry`][retry]                    | Configures how to retry metadata retrieval.                                                | no       |
| [`metrics`][metrics]                             | Configures how to send metrics to Kafka brokers.                                           | no       |
| [`partition_processing`][partition_processing]   | Configures optional independent processing of assigned Kafka partitions.                   | no       |
| [`traces`][traces]                               | Configures how to send traces to Kafka brokers.                                            | no       |
| [`tls`][tls][]                                   | Configures TLS for connecting to the Kafka brokers.                                        | no       |
| `tls` > [`tpm`][tpm]                             | Configures TPM settings for the TLS `key_file`.                                            | no       |

[logs]: #logs
[metrics]: #metrics
[traces]: #traces
[authentication]: #authentication
[plaintext]: #plaintext
[sasl]: #sasl
[aws_msk]: #aws_msk
[tls]: #tls
[tpm]: #tpm
[kerberos]: #kerberos
[metadata]: #metadata
[retry]: #retry
[autocommit]: #autocommit
[message_marking]: #message_marking
[header_extraction]: #header_extraction
[partition_processing]: #partition_processing
[debug_metrics]: #debug_metrics
[output]: #output
[error_backoff]: #error_backoff

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block-with-profiles.md" source="alloy" version="<ALLOY_VERSION>" >}}

For profiles, the receiver consumes OTLP protobuf messages from the `otlp_profiles` topic.

### `logs`

The `logs` block configures how to receive logs from Kafka brokers.

| Name                 | Type                       | Description                                                                                         | Default         | Required |
| -------------------- | -------------------------- | --------------------------------------------------------------------------------------------------- | --------------- | -------- |
| `encoding`           | `string`                   | The built-in encoding for logs. Refer to [Supported encodings](#supported-encodings).               | `"otlp_proto"`  | no       |
| `encoding_extension` | `capsule(otelcol.Handler)` | An encoding extension handler to decode logs. Refer to [Encoding extensions](#encoding-extensions). |                 | no       |
| `topic`              | `string`                   | (Deprecated: use `topics` instead) The name of the Kafka topic to receive logs from.                | `""`            | no       |
| `topics`             | `list(string)`             | The names of the Kafka topics to receive logs from.                                                 | `["otlp_logs"]` | no       |

You can't set `encoding` and `encoding_extension` in the same block.

{{< admonition type="warning" >}}
The `topic` argument is deprecated in favor of `topics`.
If `topic` is set, it will take precedence over default value of `topics`.
{{< /admonition >}}

### `metrics`

The `metrics` block configures how to receive metrics from Kafka brokers.

| Name                 | Type                       | Description                                                                                            | Default            | Required |
| -------------------- | -------------------------- | ------------------------------------------------------------------------------------------------------ | ------------------ | -------- |
| `encoding`           | `string`                   | The built-in encoding for metrics. Refer to [Supported encodings](#supported-encodings).               | `"otlp_proto"`     | no       |
| `encoding_extension` | `capsule(otelcol.Handler)` | An encoding extension handler to decode metrics. Refer to [Encoding extensions](#encoding-extensions). |                    | no       |
| `topic`              | `string`                   | (Deprecated: use `topics` instead) The name of the Kafka topic to receive metrics from.                | `""`               | no       |
| `topics`             | `list(string)`             | The names of the Kafka topics to receive metrics from.                                                 | `["otlp_metrics"]` | no       |

You can't set `encoding` and `encoding_extension` in the same block.

{{< admonition type="warning" >}}
The `topic` argument is deprecated in favor of `topics`.
If `topic` is set, it will take precedence over default value of `topics`.
{{< /admonition >}}

### `traces`

The `traces` block configures how to receive traces from Kafka brokers.

| Name                 | Type                       | Description                                                                                           | Default          | Required |
| -------------------- | -------------------------- | ----------------------------------------------------------------------------------------------------- | ---------------- | -------- |
| `encoding`           | `string`                   | The built-in encoding for traces. Refer to [Supported encodings](#supported-encodings).               | `"otlp_proto"`   | no       |
| `encoding_extension` | `capsule(otelcol.Handler)` | An encoding extension handler to decode traces. Refer to [Encoding extensions](#encoding-extensions). |                  | no       |
| `topic`              | `string`                   | (Deprecated: use `topics` instead) The name of the Kafka topic to receive traces from.                | `""`             | no       |
| `topics`             | `list(string)`             | The names of the Kafka topics to receive traces from.                                                 | `["otlp_spans"]` | no       |

You can't set `encoding` and `encoding_extension` in the same block.

{{< admonition type="warning" >}}
The `topic` argument is deprecated in favor of `topics`.
If `topic` is set, it will take precedence over default value of `topics`.
{{< /admonition >}}

### `authentication`

{{< docs/shared lookup="reference/components/otelcol-kafka-authentication.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `kerberos`

{{< docs/shared lookup="reference/components/otelcol-kafka-authentication-kerberos.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `plaintext`

{{< docs/shared lookup="reference/components/otelcol-kafka-authentication-plaintext.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `sasl`

{{< docs/shared lookup="reference/components/otelcol-kafka-authentication-sasl.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `aws_msk`

{{< docs/shared lookup="reference/components/otelcol-kafka-authentication-sasl-aws_msk.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tls`

The `tls` block configures TLS settings used for connecting to the Kafka brokers.
If the `tls` block isn't provided, TLS won't be used for communication.

{{< docs/shared lookup="reference/components/otelcol-tls-client-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tpm`

The `tpm` block configures retrieving the TLS `key_file` from a trusted device.

{{< docs/shared lookup="reference/components/otelcol-tls-tpm-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `autocommit`

The `autocommit` block configures how to automatically commit updated topic offsets back to the Kafka brokers.

The following arguments are supported:

| Name       | Type       | Description                                  | Default | Required |
| ---------- | ---------- | -------------------------------------------- | ------- | -------- |
| `enable`   | `bool`     | Enable autocommitting updated topic offsets. | `true`  | no       |
| `interval` | `duration` | How frequently to autocommit.                | `"1s"`  | no       |

### `debug_metrics`

{{< docs/shared lookup="reference/components/otelcol-debug-metrics-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `error_backoff`

The `error_backoff` block configures how failed requests to Kafka are retried.

The following arguments are supported:

| Name                   | Type       | Description                                            | Default | Required |
| ---------------------- | ---------- | ------------------------------------------------------ | ------- | -------- |
| `enabled`              | `boolean`  | Enables retrying failed requests.                      | `false` | no       |
| `initial_interval`     | `duration` | Initial time to wait before retrying a failed request. | `"0s"`  | no       |
| `max_elapsed_time`     | `duration` | Maximum time to wait before discarding a failed batch. | `"0s"`  | no       |
| `max_interval`         | `duration` | Maximum time to wait between retries.                  | `"0s"`  | no       |
| `multiplier`           | `number`   | Factor to grow wait time before retrying.              | `0`     | no       |
| `randomization_factor` | `number`   | Factor to randomize wait time before retrying.         | `0`     | no       |

When `enabled` is `true`, failed batches are retried after a given interval.
The `initial_interval` argument specifies how long to wait before the first retry attempt.
If requests continue to fail, the time to wait before retrying increases by the factor specified by the `multiplier` argument, which must be greater than `1.0`.
The `max_interval` argument specifies the upper bound of how long to wait between retries.

The `randomization_factor` argument is useful for adding jitter between retrying Alloy instances.
If `randomization_factor` is greater than `0`, the wait time before retries is multiplied by a random factor in the range `[ I - randomization_factor * I, I + randomization_factor * I]`, where `I` is the current interval.

If a batch hasn't been sent successfully, it's discarded after the time specified by `max_elapsed_time` elapses.
If `max_elapsed_time` is set to `"0s"`, failed requests are retried forever until they succeed.

### `header_extraction`

The `header_extraction` block configures how to extract headers from Kafka records.

The following arguments are supported:

| Name              | Type           | Description                                             | Default | Required |
| ----------------- | -------------- | ------------------------------------------------------- | ------- | -------- |
| `extract_headers` | `bool`         | Enables attaching header fields to resource attributes. | `false` | no       |
| `headers`         | `list(string)` | A list of headers to extract from the Kafka record.     | `[]`    | no       |

Regular expressions aren't allowed in the `headers` argument.
Only exact matching will be performed.

### `message_marking`

The `message_marking` block configures when Kafka messages are marked as read.

The following arguments are supported:

| Name                   | Type   | Description                                                        | Default | Required |
| ---------------------- | ------ | ------------------------------------------------------------------ | ------- | -------- |
| `after_execution`      | `bool` | Mark messages after forwarding telemetry data to other components. | `false` | no       |
| `include_unsuccessful` | `bool` | Whether failed forwards should be marked as read.                  | `false` | no       |

By default, a Kafka message is marked as read immediately after it's retrieved from the Kafka broker.
If the `after_execution` argument is true, messages are only read after the telemetry data is forwarded to components specified in the [`output`](#output) block.

When `after_execution` is true, messages are only marked as read when they're decoded successfully and components where the data was forwarded didn't return an error.
If the `include_unsuccessful` argument is true, messages are marked as read even if decoding or forwarding failed.
Setting `include_unsuccessful` has no effect if `after_execution` is `false`.

{{< admonition type="warning" >}}
Setting `after_execution` to `true` and `include_unsuccessful` to `false` can block the entire Kafka partition if message processing returns a permanent error, such as failing to decode.
{{< /admonition >}}

### `metadata`

{{< docs/shared lookup="reference/components/otelcol-kafka-metadata.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `retry`

{{< docs/shared lookup="reference/components/otelcol-kafka-metadata-retry.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `partition_processing`

The `partition_processing` block configures optional ordered, independent processing of assigned Kafka partitions.

The following arguments are supported:

| Name                   | Type   | Description                                                                     | Default | Required |
| ---------------------- | ------ | -------------------------------------------------------------------------------- | ------- | -------- |
| `independent`          | `bool` | Enables ordered processing by independent partition workers.                    | `false` | no       |
| `max_buffered_batches` | `int`  | Deprecated. Use `max_prefetch.batches` instead.                                 | `1`     | no       |

Enabling `independent` lets each assigned partition be processed by its own worker, instead of a single event loop handling all partitions in sequence, which can improve throughput when one partition falls behind or the next consumer is slow.

`independent` requires `autocommit.enable` to be `true`.

The `max_buffered_batches` argument is deprecated and will be removed in a future release. Use `max_prefetch` > `batches` instead.
You can't set `max_buffered_batches` and `max_prefetch` > `batches` to non-default values at the same time.

#### `max_prefetch`

The `max_prefetch` block limits the fetched batches waiting for each independent partition worker.

| Name      | Type  | Description                                                                                        | Default | Required |
| --------- | ----- | -------------------------------------------------------------------------------------------------- | ------- | -------- |
| `batches` | `int` | How many fetched batches may wait for each partition worker. Must be greater than `0`.             | `1`     | no       |
| `bytes`   | `int` | Pauses fetching for a partition once the waiting batches reach this many bytes. `0` means no cap. | `0`     | no       |

The `bytes` limit only takes effect when `batches` is greater than `1`.
A batch that crosses the limit is still admitted, so the limit can be exceeded by one fetched batch and isn't a hard memory bound.

#### `max_in_flight`

The `max_in_flight` block limits concurrent decode-and-forward calls for each independent partition worker.

| Name      | Type     | Description                                                                                                  | Default       | Required |
| --------- | -------- | ------------------------------------------------------------------------------------------------------------ | ------------- | -------- |
| `records` | `int`    | How many calls may run at once for a partition. Above `1`, records may be forwarded out of order.            | `1`           | no       |
| `bytes`   | `int`    | Caps the bytes of records in flight. `0` means no cap. Only takes effect when `records` is greater than `1`. | `0`           | no       |
| `window`  | `string` | Either `per_fetch` or `cross_fetch`. `cross_fetch` requires `records` above `1` and `bytes` above `0`.      | `"per_fetch"` | no       |

A single record larger than the `bytes` limit still runs, alone, so the limit isn't a hard per-record bound.

## Exported fields

`otelcol.receiver.kafka` doesn't export any fields.

## Supported encodings

`otelcol.receiver.kafka` supports the following built-in encodings, which you can set with the `encoding` argument.
To decode other formats, use an [encoding extension](#encoding-extensions).

Available for all signals:

- `otlp_proto`: the payload is decoded as OTLP Protobuf
- `otlp_json`: the payload is decoded as OTLP JSON

Available only for traces:

- `jaeger_proto`: the payload is deserialized to a single Jaeger proto `Span`.
- `jaeger_json`: the payload is deserialized to a single Jaeger JSON Span using `jsonpb`.
- `zipkin_proto`: the payload is deserialized into a list of Zipkin proto spans.
- `zipkin_json`: the payload is deserialized into a list of Zipkin V2 JSON spans.
- `zipkin_thrift`: the payload is deserialized into a list of Zipkin Thrift spans.

Available only for logs:

- `raw`: the payload's bytes are inserted as the body of a log record.
- `text`: the payload are decoded as text and inserted as the body of a log record. By default, it uses UTF-8 to decode. You can use `text_<ENCODING>`, like `text_utf-8`, `text_shift_jis`, etc., to customize this behavior.
- `json`: the payload is decoded as JSON and inserted as the body of a log record.
- `azure_resource_logs`: Deprecated in {{< param "PRODUCT_NAME" >}} v1.17.
  Use [`otelcol.encoding.azure`][otelcol.encoding.azure] with `encoding_extension` instead.

### Encoding extensions

The `encoding_extension` argument in the `logs`, `metrics`, and `traces` blocks accepts a handler exported by an encoding extension component.
`otelcol.receiver.kafka` uses the extension to decode the payload of every message on the topics of that signal.

The following components export compatible handlers:

- [`otelcol.encoding.azure`][otelcol.encoding.azure]: Azure resource logs, metrics, and traces.
- [`otelcol.encoding.jsonlog`][otelcol.encoding.jsonlog]: JSON logs.
- [`otelcol.encoding.text`][otelcol.encoding.text]: Text logs.

If the extension doesn't support decoding the signal of the block, `otelcol.receiver.kafka` fails to start.

[otelcol.encoding.azure]: ../otelcol.encoding.azure/
[otelcol.encoding.jsonlog]: ../otelcol.encoding.jsonlog/
[otelcol.encoding.text]: ../otelcol.encoding.text/

## Message header propagation

`otelcol.receiver.kafka` will extract Kafka message headers and include them as request metadata (context).
This metadata can then be used throughout the pipeline, for example to set attributes using `otelcol.processor.attributes`.

## Component health

`otelcol.receiver.kafka` is only reported as unhealthy if given an invalid
configuration.

## Debug information

`otelcol.receiver.kafka` doesn't expose any component-specific debug information.

## Example

This example forwards read telemetry data through a batch processor before finally sending it to an OTLP-capable endpoint:

```alloy
otelcol.receiver.kafka "default" {
  brokers          = ["localhost:9092"]
  protocol_version = "2.0.0"

  output {
    metrics = [otelcol.processor.batch.default.input]
    logs    = [otelcol.processor.batch.default.input]
    traces  = [otelcol.processor.batch.default.input]
  }
}

otelcol.processor.batch "default" {
  output {
    metrics = [otelcol.exporter.otlphttp.default.input]
    logs    = [otelcol.exporter.otlphttp.default.input]
    traces  = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = sys.env("OTLP_ENDPOINT")
  }
}
```

### Decode Azure resource logs from Event Hubs

This example reads Azure resource logs from an Azure Event Hubs namespace through its Kafka-compatible endpoint, and decodes them with `otelcol.encoding.azure`.
Event Hubs doesn't fully support leader epochs, so the example sets `use_leader_epoch` to `false`.

```alloy
otelcol.encoding.azure "default" { }

otelcol.receiver.kafka "eventhubs" {
  brokers          = ["<NAMESPACE>.servicebus.windows.net:9093"]
  protocol_version = "2.0.0"
  use_leader_epoch = false

  authentication {
    sasl {
      username  = "$ConnectionString"
      password  = sys.env("EVENTHUBS_CONNECTION_STRING")
      mechanism = "PLAIN"
    }
  }

  tls { }

  logs {
    topics             = ["<EVENT_HUB>"]
    encoding_extension = otelcol.encoding.azure.default.handler
  }

  output {
    logs = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = sys.env("OTLP_ENDPOINT")
  }
}
```

Replace the following:

- _`<NAMESPACE>`_: The name of your Event Hubs namespace.
- _`<EVENT_HUB>`_: The name of the event hub that receives the resource logs.

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.receiver.kafka` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
