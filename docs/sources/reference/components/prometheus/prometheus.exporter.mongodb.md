---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.exporter.mongodb/
aliases:
  - ../prometheus.exporter.mongodb/ # /docs/alloy/latest/reference/components/prometheus.exporter.mongodb/
description: Learn about prometheus.exporter.mongodb
labels:
  stage: general-availability
  products:
    - oss
review_date: 2026-10-06
title: prometheus.exporter.mongodb
---

# `prometheus.exporter.mongodb`

The `prometheus.exporter.mongodb` component embeds the Percona [`mongodb_exporter`][mongodb-exporter] to collect metrics from a MongoDB node.

{{< admonition type="note" >}}
This exporter doesn't collect metrics from multiple nodes.
For this component to work properly, you must connect each node of your MongoDB cluster to an {{< param "PRODUCT_NAME" >}} instance.
{{< /admonition >}}

Grafana recommends that you configure a separate user for {{< param "PRODUCT_NAME" >}} with only the security privileges needed to monitor your node.
Refer to the [Percona documentation][percona-permissions] for more information.

You can specify multiple `prometheus.exporter.mongodb` components by giving them different labels.

[mongodb-exporter]: https://github.com/percona/mongodb_exporter
[percona-permissions]: https://github.com/percona/mongodb_exporter#permissions

## Usage

```alloy
prometheus.exporter.mongodb "<LABEL>" {
  mongodb_uri = "<MONGODB_URI>"
}
```

## Arguments

You can use the following arguments with `prometheus.exporter.mongodb`:

| Name                           | Type           | Description                                                                                                                                               | Default | Required |
| ------------------------------ | -------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------- | ------- | -------- |
| `mongodb_uri`                  | `secret`       | MongoDB connection URI.                                                                                                                                   |         | yes      |
| `collect_all`                  | `bool`         | Enables all collectors.                                                                                                                                   | `true`  | no       |
| `collstats_colls`              | `list(string)` | List of `database.collection` values to collect `$collStats` for.                                                                                         | `[]`    | no       |
| `collstats_limit`              | `int`          | Disables the `collstats`, `dbstats`, `topmetrics` and `indexstats` collectors when the instance has more collections than this limit. `0` means no limit. | `0`     | no       |
| `compatible_mode`              | `bool`         | Exposes metrics under both current and `mongodb_exporter` 0.1x names.                                                                                     | `true`  | no       |
| `currentop_slow_time`          | `duration`     | Minimum running time of an operation before the exporter reports it.                                                                                      | `"1m"`  | no       |
| `direct_connect`               | `bool`         | Whether to connect directly to one host instead of the whole cluster.                                                                                     | `false` | no       |
| `discovering_mode`             | `bool`         | Whether to automatically discover collections.                                                                                                            | `false` | no       |
| `enable_coll_stats`            | `bool`         | Enables collecting collection statistics.                                                                                                                 | `false` | no       |
| `enable_currentop_metrics`     | `bool`         | Enables collecting current operation metrics.                                                                                                             | `false` | no       |
| `enable_db_stats`              | `bool`         | Enables collecting database statistics.                                                                                                                   | `false` | no       |
| `enable_db_stats_free_storage` | `bool`         | Enables collecting free storage statistics from `dbStats`.                                                                                                | `false` | no       |
| `enable_diagnostic_data`       | `bool`         | Enables collecting diagnostic data.                                                                                                                       | `false` | no       |
| `enable_fcv`                   | `bool`         | Enables collecting Feature Compatibility Version (FCV) metrics.                                                                                           | `false` | no       |
| `enable_index_stats`           | `bool`         | Enables collecting index statistics.                                                                                                                      | `false` | no       |
| `enable_pbm_metrics`           | `bool`         | Enables collecting Percona Backup for MongoDB (PBM) metrics.                                                                                              | `false` | no       |
| `enable_profile`               | `bool`         | Enables collecting profile metrics.                                                                                                                       | `false` | no       |
| `enable_replicaset_config`     | `bool`         | Enables collecting replica set configuration.                                                                                                             | `false` | no       |
| `enable_replicaset_status`     | `bool`         | Enables collecting replica set status.                                                                                                                    | `false` | no       |
| `enable_shards`                | `bool`         | Enables collecting sharding information.                                                                                                                  | `false` | no       |
| `enable_top_metrics`           | `bool`         | Enables collecting top metrics.                                                                                                                           | `false` | no       |
| `global_conn_pool`             | `bool`         | Uses a global connection pool instead of creating a new connection for each scrape.                                                                       | `false` | no       |
| `indexstats_colls`             | `list(string)` | List of `database.collection` values to collect `$indexStats` for.                                                                                        | `[]`    | no       |
| `profile_time_ts`              | `int`          | Time window used to collect slow queries from the profiler.                                                                                               | `30`    | no       |

Set `mongodb_uri` to a [MongoDB connection string][connection-string] that uses either the `mongodb` or `mongodb+srv` scheme.

`collect_all` defaults to `true` and turns on every collector.
While it's `true`, it overrides `discovering_mode` and each `enable_*` argument, so setting any of them to `false` has no effect.
Set `collect_all` to `false` to choose collectors individually.

When `compatible_mode` is `true`, the exporter exposes each metric under its current name.
It also exposes a second copy under the matching `mongodb_exporter` 0.1x name, where one exists.
Refer to [Info on Percona MongoDB exporter versions][exporter-versions] for details.

The `currentop_slow_time` argument applies whenever the exporter collects current operation metrics.
The exporter collects them when you set `enable_currentop_metrics` to `true`, or when `collect_all` is `true`.
The exporter doesn't collect current operation metrics from a `mongos` instance.

By default, the exporter collects collection and index statistics only when `discovering_mode` is `true`, which includes every collection.
Set `collstats_colls` and `indexstats_colls` to collect `$collStats` and `$indexStats` for specific `database.collection` values instead.
They apply whenever the exporter collects collection or index statistics.
The exporter collects them when you set `enable_coll_stats` or `enable_index_stats` to `true`, or when `collect_all` is `true`.

The `profile_time_ts` argument applies whenever the exporter collects profile metrics.
The exporter collects them when you set `enable_profile` to `true`, or when `collect_all` is `true`.
The exporter skips profile metrics on a `mongos` instance, and when `profile_time_ts` is `0`.

You can't use `direct_connect` with multiple hosts or an SRV URI.
The MongoDB driver returns an error if your `mongodb_uri` contains either.

The component sets the `instance` label on its exported targets to the host portion of `mongodb_uri`.

[connection-string]: https://docs.mongodb.com/manual/reference/connection-string/
[exporter-versions]: https://github.com/percona/mongodb_exporter#info-on-percona-mongodb-exporter-versions

## Blocks

The `prometheus.exporter.mongodb` component doesn't support any blocks. You can configure this component with arguments.

## Exported fields

{{< docs/shared lookup="reference/components/exporter-component-exports.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Component health

`prometheus.exporter.mongodb` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`prometheus.exporter.mongodb` doesn't expose any component-specific debug information.

## Debug metrics

`prometheus.exporter.mongodb` doesn't expose any component-specific debug metrics.

## Example

The following example uses a [`prometheus.scrape` component][scrape] to collect metrics from `prometheus.exporter.mongodb`:

```alloy
prometheus.exporter.mongodb "example" {
  mongodb_uri = "mongodb://127.0.0.1:27017"
}

// Configure a prometheus.scrape component to collect MongoDB metrics.
prometheus.scrape "demo" {
  targets    = prometheus.exporter.mongodb.example.targets
  forward_to = [ prometheus.remote_write.default.receiver ]
}

prometheus.remote_write "default" {
  endpoint {
    url = "<PROMETHEUS_REMOTE_WRITE_URL>"
  }
}
```

Replace the following:

- _`<PROMETHEUS_REMOTE_WRITE_URL>`_: The URL of the Prometheus `remote_write` compatible server to send metrics to.

[scrape]: ../prometheus.scrape/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.exporter.mongodb` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
