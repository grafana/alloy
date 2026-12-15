---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.remote_write/
aliases:
  - ../prometheus.remote_write/ # /docs/alloy/latest/reference/components/prometheus.remote_write/
description: Learn about prometheus.remote_write
labels:
  stage: general-availability
  products:
    - oss
title: prometheus.remote_write
---

# `prometheus.remote_write`

`prometheus.remote_write` collects metrics sent from other components into a Write-Ahead Log (WAL) and forwards them over the network to a series of user-supplied endpoints.
Metrics are sent over the network using the [Prometheus Remote Write protocol][remote_write-spec].

You can specify multiple `prometheus.remote_write` components by giving them different labels.

[remote_write-spec]: https://docs.google.com/document/d/1LPhVRSFkGNSuU1fBd81ulhsCPR4hkSZyyBj1SZ8fWOM/edit

## Usage

```alloy
prometheus.remote_write "<LABEL>" {
  endpoint {
    url = "<REMOTE_WRITE_URL>"

    ...
  }

  ...
}
```

## Arguments

You can use the following argument with `prometheus.remote_write`:

| Name              | Type          | Description                                     | Default | Required |
|-------------------|---------------|-------------------------------------------------|---------|----------|
| `external_labels` | `map(string)` | Labels to add to metrics sent over the network. |         | no       |

## Blocks

You can use the following blocks with `prometheus.remote_write`:

{{< docs/alloy-config >}}

| Block                                                             | Description                                                                | Required |
|-------------------------------------------------------------------|----------------------------------------------------------------------------|----------|
| [`endpoint`][endpoint]                                            | Location to send metrics to.                                               | no       |
| `endpoint` > [`authorization`][authorization]                     | Configure generic authorization to the endpoint.                           | no       |
| `endpoint` > [`azuread`][azuread]                                 | Configure AzureAD for authenticating to the endpoint.                      | no       |
| `endpoint` > `azuread` > [`managed_identity`][managed_identity]   | Configure Azure user-assigned managed identity.                            | yes      |
| `endpoint` > `azuread` > [`oauth`][oauth]                         | Configure Azure OAuth.                                                     | yes      |
| `endpoint` > `azuread` > [`sdk`][sdk]                             | Configure Azure SDK authentication.                                        | yes      |
| `endpoint` > `azuread` > [`workload_identity`][workload_identity] | Configure Microsoft Entra Workload ID.                                     | yes      |
| `endpoint` > [`basic_auth`][basic_auth]                           | Configure `basic_auth` for authenticating to the endpoint.                 | no       |
| `endpoint` > [`google_iam`][google_iam]                           | Configure Google IAM authentication for the endpoint.                      | no       |
| `endpoint` > [`metadata_config`][metadata_config]                 | Configuration for how metric metadata is sent.                             | no       |
| `endpoint` > [`oauth2`][oauth2]                                   | Configure OAuth 2.0 for authenticating to the endpoint.                    | no       |
| `endpoint` > `oauth2` > [`tls_config`][tls_config]                | Configure TLS settings for connecting to the endpoint.                     | no       |
| `endpoint` > [`queue_config`][queue_config]                       | Configuration for how metrics are batched before sending.                  | no       |
| `endpoint` > [`sigv4`][sigv4]                                     | Configure AWS Signature Verification 4 for authenticating to the endpoint. | no       |
| `endpoint` > [`tls_config`][tls_config]                           | Configure TLS settings for connecting to the endpoint.                     | no       |
| `endpoint` > [`write_relabel_config`][write_relabel_config]       | Configuration for `write_relabel_config`.                                  | no       |
| [`wal`][wal]                                                      | Configuration for the component's WAL.                                     | no       |

[endpoint]: #endpoint
[authorization]: #authorization
[azuread]: #azuread
[basic_auth]: #basic_auth
[google_iam]: #google_iam
[managed_identity]: #managed_identity
[metadata_config]: #metadata_config
[oauth]: #oauth
[oauth2]: #oauth2
[queue_config]: #queue_config
[sdk]: #sdk
[sigv4]: #sigv4
[tls_config]: #tls_config
[wal]: #wal
[workload_identity]: #workload_identity
[write_relabel_config]: #write_relabel_config

{{< /docs/alloy-config >}}

### `endpoint`

The `endpoint` block describes a single location to send metrics to.
You can define multiple `endpoint` blocks to send metrics to multiple locations.

The following arguments are supported:

| Name                     | Type                | Description                                                                                                                          | Default                     | Required |
|--------------------------|---------------------|--------------------------------------------------------------------------------------------------------------------------------------|-----------------------------|----------|
| `url`                    | `string`            | Full URL to send metrics to.                                                                                                         |                             | yes      |
| `bearer_token_file`      | `string`            | File containing a bearer token to authenticate with.                                                                                 |                             | no       |
| `bearer_token`           | `secret`            | Bearer token to authenticate with.                                                                                                   |                             | no       |
| `enable_http2`           | `bool`              | Whether HTTP2 is supported for requests.                                                                                             | `false`                     | no       |
| `follow_redirects`       | `bool`              | Whether redirects returned by the server should be followed.                                                                         | `true`                      | no       |
| `http_headers`           | `map(list(secret))` | Custom HTTP headers to be sent along with each request. The map key is the header name.                                              |                             | no       |
| `headers`                | `map(string)`       | Extra headers to deliver with the request.                                                                                           |                             | no       |
| `name`                   | `string`            | Optional name to identify the endpoint in metrics.                                                                                   |                             | no       |
| `no_proxy`               | `string`            | Comma-separated list of IP addresses, CIDR notations, and domain names to exclude from proxying.                                     |                             | no       |
| `protobuf_message`       | `string`            | Protobuf message format to use for remote write. Must be `prometheus.WriteRequest` or experimental `io.prometheus.write.v2.Request`. | `"prometheus.WriteRequest"` | no       |
| `proxy_connect_header`   | `map(list(secret))` | Specifies headers to send to proxies during CONNECT requests.                                                                        |                             | no       |
| `proxy_from_environment` | `bool`              | Use the proxy URL indicated by environment variables.                                                                                | `false`                     | no       |
| `proxy_url`              | `string`            | HTTP proxy to send requests through.                                                                                                 |                             | no       |
| `remote_timeout`         | `duration`          | Timeout for requests made to the URL.                                                                                                | `"30s"`                     | no       |
| `round_robin_dns`        | `bool`              | Whether to round-robin requests across the resolved DNS addresses of the endpoint.                                                   | `false`                     | no       |
| `send_exemplars`         | `bool`              | Whether exemplars should be sent.                                                                                                    | `true`                      | no       |
| `send_native_histograms` | `bool`              | Whether native histograms should be sent.                                                                                            | `false`                     | no       |

 At most, one of the following can be provided:

* [`authorization`](#authorization) block
* [`azuread`](#azuread) block
* [`basic_auth`](#basic_auth) block
* [`bearer_token_file`](#endpoint) argument
* [`bearer_token`](#endpoint) argument
* [`google_iam`](#google_iam) block
* [`oauth2`](#oauth2) block
* [`sigv4`](#sigv4) block

When multiple `endpoint` blocks are provided, metrics are concurrently sent to all configured locations.
Each endpoint has a _queue_ which is used to read metrics from the WAL and queue them for sending.
The `queue_config` block can be used to customize the behavior of the queue.

Endpoints can be named for easier identification in debug metrics using the `name` argument.
If the `name` argument isn't provided, a name is generated based on a hash of the endpoint settings.

When `send_native_histograms` is `true`, native Prometheus histogram samples sent to `prometheus.remote_write` are forwarded to the configured endpoint.

For an end-to-end scrape-and-forward example, refer to [Collect Prometheus native histograms](../../../collect/prometheus-native-histograms/).

If the endpoint doesn't support receiving native histogram samples, pushing metrics fails.

{{< docs/shared lookup="reference/components/http-client-proxy-config-description.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `authorization`

{{< docs/shared lookup="reference/components/authorization-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `azuread`

{{< docs/shared lookup="reference/components/azuread-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

You must configure exactly one of the [`managed_identity`](#managed_identity), [`oauth`](#oauth), [`sdk`](#sdk), or [`workload_identity`](#workload_identity) blocks.

### `managed_identity`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/azure-managed_identity-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `oauth`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/azure-oauth-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `sdk`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/azuread-sdk.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `workload_identity`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/azure-workload_identity-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `basic_auth`

{{< docs/shared lookup="reference/components/basic-auth-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `metadata_config`

| Name                   | Type       | Description                                                                                                                     | Default | Required |
|------------------------|------------|---------------------------------------------------------------------------------------------------------------------------------|---------|----------|
| `max_samples_per_send` | `number`   | Maximum number of metadata samples to send to the endpoint at once.                                                             | `2000`  | no       |
| `omit_unchanged_help`  | `bool`     | (Experimental) Only send the help text of a series when it changes or after `send_interval`. Requires Remote Write v2.          | `false` | no       |
| `send_interval`        | `duration` | How frequently metric metadata is sent to the endpoint. With `omit_unchanged_help`, how frequently help text is sent again.     | `"1m"`  | no       |
| `send`                 | `bool`     | Controls whether metric metadata is sent to the endpoint.                                                                       | `true`  | no       |

`omit_unchanged_help` requires `protobuf_message` to be `io.prometheus.write.v2.Request`.
When you set it to `true`, the endpoint sends the help text of a series when the help text changes, and again every `send_interval`.
All other requests leave the help reference empty, which receivers that retain help text read as unchanged.
The endpoint sends `""` (two double quote characters) as the help text to clear it.
Enable `omit_unchanged_help` only if your receiver retains help text between requests.
A receiver that doesn't retain it shows an empty help text for the series until the next resend.

### `oauth2`

{{< docs/shared lookup="reference/components/oauth2-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tls_config`

{{< docs/shared lookup="reference/components/tls-config-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `queue_config`

| Name                   | Type       | Description                                                          | Default  | Required |
|------------------------|------------|----------------------------------------------------------------------|----------|----------|
| `batch_send_deadline`  | `duration` | Maximum time samples wait in the buffer before sending.              | `"5s"`   | no       |
| `capacity`             | `number`   | Number of samples to buffer per shard.                               | `10000`  | no       |
| `max_backoff`          | `duration` | Maximum retry delay.                                                 | `"5s"`   | no       |
| `max_samples_per_send` | `number`   | Maximum number of samples per send.                                  | `2000`   | no       |
| `max_shards`           | `number`   | Maximum number of concurrent shards sending samples to the endpoint. | `50`     | no       |
| `min_backoff`          | `duration` | Initial retry delay. The backoff time gets doubled for each retry.   | `"30ms"` | no       |
| `min_shards`           | `number`   | Minimum amount of concurrent shards sending samples to the endpoint. | `1`      | no       |
| `retry_on_http_429`    | `bool`     | Retry when an HTTP 429 status code is received.                      | `true`   | no       |
| `sample_age_limit`     | `duration` | Maximum age of samples to send.                                      | `"0s"`   | no       |

Each queue then manages a number of concurrent _shards_ which is responsible for sending a fraction of data to their respective endpoints.
The number of shards is automatically raised if samples aren't being sent to the endpoint quickly enough.
The range of permitted shards can be configured with the `min_shards` and `max_shards` arguments.
Refer to [Tune `max_shards`](#tune-max_shards) for more information about how to configure `max_shards`.

Each shard has a buffer of samples it keeps in memory, controlled with the `capacity` argument.
New metrics aren't read from the WAL unless there is at least one shard that's not at maximum capacity.

The buffer of a shard is flushed and sent to the endpoint either after the shard reaches the number of samples specified by `max_samples_per_send` or the duration specified by `batch_send_deadline` has elapsed since the last flush
for that shard.

Shards retry requests which fail due to a recoverable error.
An error is recoverable if the server responds with an `HTTP 5xx` status code.
The delay between retries can be customized with the `min_backoff` and `max_backoff` arguments.

The `retry_on_http_429` argument specifies whether `HTTP 429` status code responses should be treated as recoverable errors.
Other `HTTP 4xx` status code responses are never considered recoverable errors.
When `retry_on_http_429` is enabled, `Retry-After` response headers from the servers are honored.

The `sample_age_limit` argument specifies the maximum age of samples to send.
Any samples older than the limit are dropped and won't be sent to the remote storage.
The default value is `0s`, which means that all samples are sent (feature is disabled).

### `sigv4`

{{< docs/shared lookup="reference/components/sigv4-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `google_iam`

The `google_iam` block configures Google IAM authentication for the endpoint.

| Name               | Type     | Description                                                        | Default | Required |
|--------------------|----------|--------------------------------------------------------------------|---------|----------|
| `credentials_file` | `string` | Path to a Google Cloud credentials JSON file used to authenticate. |         | no       |

### `write_relabel_config`

{{< docs/shared lookup="reference/components/write_relabel_config.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `wal`

The `wal` block customizes the Write-Ahead Log (WAL) used to temporarily store metrics before they're sent to the configured set of endpoints.

| Name                 | Type       | Description                                                    | Default | Required |
|----------------------|------------|----------------------------------------------------------------|---------|----------|
| `truncate_frequency` | `duration` | How frequently to clean up the WAL.                            | `"2h"`  | no       |
| `min_keepalive_time` | `duration` | Minimum time to keep data in the WAL before it can be removed. | `"5m"`  | no       |
| `max_keepalive_time` | `duration` | Maximum time to keep data in the WAL before removing it.       | `"8h"`  | no       |

The WAL serves two primary purposes:

* Buffer unsent metrics in case of intermittent network issues.
* Populate in-memory cache after a process restart.

The WAL is located inside a component-specific directory relative to the storage path {{< param "PRODUCT_NAME" >}} is configured to use.
Refer to the [`run` documentation][run] for information about how to change the storage path.

The `truncate_frequency` argument configures how often to clean up the WAL.
Every time the `truncate_frequency` period elapses, the lower two-thirds of data is removed from the WAL and is no longer available for sending.

When a WAL clean-up starts, the lowest successfully sent timestamp is used to determine how much data is safe to remove from the WAL.
The `min_keepalive_time` and `max_keepalive_time` control the permitted age range of data in the WAL.
Samples aren't removed until they're at least as old as `min_keepalive_time`, and samples are forcibly removed if they're older than `max_keepalive_time`.

## Exported fields

The following fields are exported and can be referenced by other components:

| Name       | Type              | Description                                                |
|------------|-------------------|------------------------------------------------------------|
| `receiver` | `MetricsReceiver` | A value which other components can use to send metrics to. |

## Component health

`prometheus.remote_write` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields are kept at their last healthy values.

## Debug information

`prometheus.remote_write` doesn't expose any component-specific debug information.

## Debug metrics

* `prometheus_remote_storage_bytes_total` (counter): Total number of bytes of data sent by queues after compression.
* `prometheus_remote_storage_enqueue_retries_total` (counter): Total number of times enqueue has failed because a shard's queue was full.
* `prometheus_remote_storage_exemplars_dropped_total` (counter): Total number of exemplars which were dropped after being read from the WAL before being sent to `remote_write` because of an unknown reference ID.
* `prometheus_remote_storage_exemplars_failed_total` (counter): Total number of exemplars that failed to send to remote storage due to non-recoverable errors.
* `prometheus_remote_storage_exemplars_in_total` (counter): Exemplars read into remote storage.
* `prometheus_remote_storage_exemplars_pending` (gauge): The number of exemplars pending in shards to be sent to remote storage.
* `prometheus_remote_storage_exemplars_retried_total` (counter): Total number of exemplars that failed to send to remote storage but were retried due to recoverable errors.
* `prometheus_remote_storage_exemplars_total` (counter): Total number of exemplars sent to remote storage.
* `prometheus_remote_storage_max_samples_per_send` (gauge): The maximum number of samples each shard is allowed to send in a single request.
* `prometheus_remote_storage_metadata_bytes_total` (counter): Total number of bytes of metadata sent by queues after compression.
  Only reported for Remote Write 1.0 queues.
  Remote Write 2.0 sends metadata with the samples.
* `prometheus_remote_storage_metadata_failed_total` (counter): Total number of metadata entries that failed to send to remote storage due to non-recoverable errors.
  Only reported for Remote Write 1.0 queues.
  Remote Write 2.0 sends metadata with the samples.
* `prometheus_remote_storage_metadata_retried_total` (counter): Total number of metadata entries that failed to send to remote storage but were retried due to recoverable errors.
  Only reported for Remote Write 1.0 queues.
  Remote Write 2.0 sends metadata with the samples.
* `prometheus_remote_storage_metadata_total` (counter): Total number of metadata entries sent to remote storage.
  Only reported for Remote Write 1.0 queues.
  Remote Write 2.0 sends metadata with the samples.
* `prometheus_remote_storage_queue_highest_sent_timestamp_seconds` (gauge): Unix timestamp of the latest WAL sample successfully sent by a queue.
* `prometheus_remote_storage_samples_dropped_total` (counter): Total number of samples which were dropped after being read from the WAL before being sent to `remote_write` because of an unknown reference ID.
* `prometheus_remote_storage_samples_failed_total` (counter): Total number of samples that failed to send to remote storage due to non-recoverable errors.
* `prometheus_remote_storage_samples_in_total` (counter): Samples read into remote storage.
* `prometheus_remote_storage_samples_pending` (gauge): The number of samples pending in shards to be sent to remote storage.
* `prometheus_remote_storage_samples_retries_total` (counter): Total number of samples that failed to send to remote storage but were retried due to recoverable errors.
* `prometheus_remote_storage_samples_total` (counter): Total number of samples sent to remote storage.
* `prometheus_remote_storage_sent_batch_duration_seconds` (histogram): Duration of send calls to remote storage.
* `prometheus_remote_storage_shard_capacity` (gauge): The capacity of shards within a given queue.
* `prometheus_remote_storage_shards_desired` (gauge): The number of shards a queue wants to run to be able to keep up with the amount of incoming metrics.
* `prometheus_remote_storage_shards_max` (gauge): The maximum number of a shards a queue is allowed to run.
* `prometheus_remote_storage_shards_min` (gauge): The minimum number of shards a queue is allowed to run.
* `prometheus_remote_storage_shards` (gauge): The number of shards used for concurrent delivery of metrics to an endpoint.
* `prometheus_remote_write_wal_exemplars_appended_total` (counter): Total number of exemplars appended to the WAL.
* `prometheus_remote_write_wal_out_of_order_samples_total` (counter): Total number of out of order samples ingestion failed attempts.
* `prometheus_remote_write_wal_metadata_updates_total` (counter): Total number of metadata updates sent through the WAL.
* `prometheus_remote_write_wal_samples_appended_total` (counter): Total number of samples appended to the WAL.
* `prometheus_remote_write_wal_storage_active_series` (gauge): Current number of active series being tracked by the WAL.
* `prometheus_remote_write_wal_storage_created_series_total` (counter): Total number of created series appended to the WAL.
* `prometheus_remote_write_wal_storage_deleted_series` (gauge): Current number of series marked for deletion from memory.
* `prometheus_remote_write_wal_storage_removed_series_total` (counter): Total number of series removed from the WAL.

## Examples

The following examples show you how to create `prometheus.remote_write` components that send metrics to different destinations.

### Send metrics to a local Mimir instance

You can create a `prometheus.remote_write` component that sends your metrics to a local Mimir instance:

```alloy
prometheus.remote_write "staging" {
  // Send metrics to a locally running Mimir.
  endpoint {
    url = "http://mimir:9009/api/v1/push"

    basic_auth {
      username = "example-user"
      password = "example-password"
    }
  }
}

// Configure a prometheus.scrape component to send metrics to
// prometheus.remote_write component.
prometheus.scrape "demo" {
  targets = [
    // Collect metrics from the default HTTP listen address.
    {"__address__" = "127.0.0.1:12345"},
  ]
  forward_to = [prometheus.remote_write.staging.receiver]
}
```

### Send metrics to a Mimir instance with a tenant specified

You can create a `prometheus.remote_write` component that sends your metrics to a specific tenant within the Mimir instance.
This is useful when your Mimir instance is using more than one tenant:

```alloy
prometheus.remote_write "staging" {
  // Send metrics to a Mimir instance
  endpoint {
    url = "http://mimir:9009/api/v1/push"

    headers = {
      "X-Scope-OrgID" = "staging",
    }
  }
}
```

### Experimental: Send metrics using Remote Write v2 protocol

{{< docs/shared lookup="stability/experimental_feature.md" source="alloy" version="<ALLOY_VERSION>" >}}

You can configure `prometheus.remote_write` to use the Remote Write v2 protocol if your endpoint supports it:

```alloy
prometheus.remote_write "v2_example" {
  endpoint {
    url = "http://mimir:9009/api/v1/push"
    protobuf_message = "io.prometheus.write.v2.Request"
  }
}
```
### Send metrics to a managed service

You can create a `prometheus.remote_write` component that sends your metrics to a managed service, for example, Grafana Cloud.
The Prometheus username and the Grafana Cloud API Key are injected in this example through environment variables.

```alloy
prometheus.remote_write "default" {
  endpoint {
    url = "https://prometheus-xxx.grafana.net/api/prom/push"
      basic_auth {
        username = sys.env("PROMETHEUS_USERNAME")
        password = sys.env("GRAFANA_CLOUD_API_KEY")
      }
  }
}
```

## Troubleshooting

### Out of order errors

You may sometimes see an "out of order" error in the {{< param "PRODUCT_NAME" >}} log files.
This means that {{< param "PRODUCT_NAME" >}} sent a metric sample that has an older timestamp than a sample that the database already ingested.
If your database is Mimir, the exact name of the [Mimir error][mimir-ooo-err] is `err-mimir-sample-out-of-order`.

The most common cause for this error is that there is more than one {{< param "PRODUCT_NAME" >}} instance scraping the same target.
To troubleshoot, take the following steps in order:

1. If you use [clustering][], check if the number of {{< param "PRODUCT_NAME" >}} instances changed at the time the error was logged.
   This is the only situation in which it's normal to experience an out of order error.
   The error would only happen for a short period, until the cluster stabilizes and all {{< param "PRODUCT_NAME" >}} instances have a new list of targets.
   Since the time duration for the cluster to stabilize is expected to be much shorter than the scrape interval, this isn't a real problem.
   If the out of order error you see isn't related to scaling of clustered collectors, it must be investigated.
1. Check if there are active {{< param "PRODUCT_NAME" >}} instances which shouldn't be running.
   There may be an older {{< param "PRODUCT_NAME" >}} instance that wasn't shut down before a new one was started.
1. Inspect the configuration to see if there could be multiple {{< param "PRODUCT_NAME" >}} instances which scrape the same target.
1. Inspect the WAL to see which {{< param "PRODUCT_NAME" >}} instance sent those metric samples.
   The WAL is located in a directory set by the [run command][run-cmd] `--storage.path` argument.
   You can use [Promtool][promtool] to inspect it and find out which metric series were sent by this {{< param "PRODUCT_NAME" >}} instance since the last WAL truncation event.
   For example:

   ```text
   ./promtool tsdb dump --match='{__name__="otelcol_connector_spanmetrics_duration_seconds_bucket", http_method="GET", job="ExampleJobName"}' /path/to/wal/
   ```

[clustering]: ../../../../configure/clustering
[mimir-ooo-err]: https://grafana.com/docs/mimir/latest/manage/mimir-runbooks/#err-mimir-sample-out-of-order
[run-cmd]: ../../../cli/run/
[promtool]: https://prometheus.io/docs/prometheus/latest/command-line/promtool/#promtool-tsdb

## Technical details

`prometheus.remote_write` uses [snappy][] for compression.

Any labels that start with `__` are removed before sending to the endpoint.

### Data retention

The `prometheus.remote_write` component uses a Write Ahead Log (WAL) to prevent data loss during network outages.
The component buffers the received metrics in a WAL for each configured endpoint.
The queue shards can use the WAL after the network outage is resolved and flush the buffered metrics to the endpoints.

The WAL records metrics in 128 MB files called segments.
To avoid having a WAL that grows on-disk indefinitely, the component _truncates_ its segments on a set interval.

On each truncation, the WAL deletes references to series that are no longer present and also _checkpoints_ roughly the oldest two thirds of the segments (rounded down to the nearest integer) written to it since the last truncation period.
A checkpoint means that the WAL only keeps track of the unique identifier for each existing metrics series, and can no longer use the samples for remote writing.
If that data hasn't yet been pushed to the remote endpoint, it's lost.

This behavior dictates the data retention for the `prometheus.remote_write` component.
It also means that it's impossible to directly correlate data retention directly to the data age itself, as the truncation logic works on _segments_, not the samples themselves.
This makes data retention less predictable when the component receives a non-consistent rate of data.

The [WAL block][] contains some configurable parameters that can be used to control the tradeoff between memory usage, disk usage, and data retention.

The `truncate_frequency` or `wal_truncate_frequency` parameter configures the interval at which truncations happen. A lower value leads to reduced memory usage, but also provides less resiliency to long outages.

When a WAL clean-up starts, the most recently successfully sent timestamp is used to determine how much data is safe to remove from the WAL.
The `min_keepalive_time` or `min_wal_time` controls the minimum age of samples considered for removal.
No samples more recent than `min_keepalive_time` are removed.
The `max_keepalive_time` or `max_wal_time` controls the maximum age of samples that can be kept in the WAL.
Samples older than `max_keepalive_time` are forcibly removed.

### Extended `remote_write` outages

When the remote write endpoint is unreachable over a period of time, the most recent successfully sent timestamp isn't updated.
The `min_keepalive_time` and `max_keepalive_time` arguments control the age range of data kept in the WAL.

If the remote write outage is longer than the `max_keepalive_time` parameter, then the WAL is truncated, and the oldest data is lost.

### Intermittent `remote_write` outages

If the remote write endpoint is intermittently reachable, the most recent successfully sent timestamp is updated whenever the connection is successful.
A successful connection updates the series' comparison with `min_keepalive_time` and triggers a truncation on the next `truncate_frequency` interval which checkpoints two thirds of the segments (rounded down to the nearest integer) written since the previous truncation.

### Falling behind

If the queue shards can't flush data quickly enough to keep up-to-date with the most recent data buffered in the WAL, the component is "falling behind".
It's not unusual for the component to temporarily fall behind 2 or 3 scrape intervals.
If the component falls behind more than one third of the data written since the last truncate interval, it's possible for the truncate loop to checkpoint data before being pushed to the `remote_write` endpoint.

### Tune `max_shards`

The [`queue_config`](#queue_config) block allows you to configure `max_shards`.
The `max_shards` is the maximum number of concurrent shards sending samples to the Prometheus-compatible remote write endpoint.
For each shard, a single remote write request can send up to `max_samples_per_send` samples.

{{< param "PRODUCT_NAME" >}} tries not to use too many shards, but if the queue falls behind, the remote write component increases the number of shards up to `max_shards` to increase throughput.
A high number of shards may potentially overwhelm the remote endpoint or increase {{< param "PRODUCT_NAME" >}} memory utilization.
For this reason, it's important to tune `max_shards` to a reasonable value that's good enough to keep up with the backlog of data to send to the remote endpoint without overwhelming it.

The maximum throughput that {{< param "PRODUCT_NAME" >}} can achieve when remote writing is equal to `max_shards * max_samples_per_send * <1 / average write request latency>`.
For example, running {{< param "PRODUCT_NAME" >}} with the default configuration of 50 `max_shards` and 2000 `max_samples_per_send`, and assuming the average latency of a remote write request is 500ms, the maximum throughput achievable is about `50 * 2000 * (1s / 500ms) = 200K samples / s`.

The default `max_shards` configuration is good for most use cases, especially if each {{< param "PRODUCT_NAME" >}} instance scrapes up to 1 million active series.
However, if you run {{< param "PRODUCT_NAME" >}} at a large scale and each instance scrapes more than 1 million series, we recommend increasing the value of `max_shards`.

{{< param "PRODUCT_NAME" >}} exposes a few metrics that you can use to monitor the remote write shards:

* `prometheus_remote_storage_shards_desired` (gauge): The number of shards a queue wants to run to keep up with the number of incoming metrics.
* `prometheus_remote_storage_shards_max` (gauge): The maximum number of shards a queue is allowed to run.
* `prometheus_remote_storage_shards_min` (gauge): The minimum number of shards a queue is allowed to run.
* `prometheus_remote_storage_shards` (gauge): The number of shards used for concurrent delivery of metrics to an endpoint.

If you're already running {{< param "PRODUCT_NAME" >}}, a rule of thumb is to set `max_shards` to 4x shard utilization.
Using the metrics explained above, you can run the following PromQL instant query to compute the suggested `max_shards` value for each remote write endpoint `url`:

```text
clamp_min(
    (
        # Calculate the 90th percentile desired shards over the last seven-day period.
        # If you're running {{< param "PRODUCT_NAME" >}} for less than seven days, then
        # reduce the [7d] period to cover only the time range since when you deployed it.
        ceil(quantile_over_time(0.9, prometheus_remote_storage_shards_desired[7d]))

        # Add room for spikes.
        * 4
    ),
    # We recommend setting max_shards to a value of no less than 50, as in the default configuration.
    50
)
```

If you aren't running {{< param "PRODUCT_NAME" >}} yet, we recommend running it with the default `max_shards` and then using the PromQL instant query mentioned above to compute the recommended `max_shards`.

### WAL corruption

WAL corruption can occur when {{< param "PRODUCT_NAME" >}} unexpectedly stops while the latest WAL segments are still being written to disk.
For example, the host computer has a general disk failure and crashes before you can stop {{< param "PRODUCT_NAME" >}} and other running services.
When you restart {{< param "PRODUCT_NAME" >}}, it verifies the WAL, removing any corrupt segments it finds.
Sometimes, this repair is unsuccessful, and you must manually delete the corrupted WAL to continue.
If the WAL becomes corrupted, {{< param "PRODUCT_NAME" >}} writes error messages such as `err="failed to find segment for index"` to the log file.

{{< admonition type="note" >}}
Deleting a WAL segment or a WAL file permanently deletes the stored WAL data.
{{< /admonition >}}

To delete the corrupted WAL:

1. [Stop][] {{< param "PRODUCT_NAME" >}}.
1. Find and delete the contents of the `wal` directory.

   By default the `wal` directory is a subdirectory of the `data-alloy` directory located in the {{< param "PRODUCT_NAME" >}} working directory.
   The WAL data directory may be different than the default depending on the path specified by the [command line flag][run] `--storage-path`.

   {{< admonition type="note" >}}
   There is one `wal` directory per `prometheus.remote_write` component.
   {{< /admonition >}}

1. [Start][Stop] {{< param "PRODUCT_NAME" >}} and verify that the WAL is working correctly.

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.remote_write` has exports that can be consumed by the following components:

- Components that consume [Prometheus `MetricsReceiver`](../../../compatibility/#prometheus-metricsreceiver-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->

[azuread]: #azuread
[sigv4]: #sigv4
[endpoint]: #endpoint
[snappy]: https://en.wikipedia.org/wiki/Snappy_(compression)
[WAL block]: #wal
[Stop]: ../../../../set-up/run/
[run]: ../../../cli/run/
