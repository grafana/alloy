---
canonical: https://grafana.com/docs/alloy/latest/reference/components/database_observability.mysql/
description: Learn about database_observability.mysql
title: database_observability.mysql
labels:
  stage: general-availability
  products:
    - oss
---

# `database_observability.mysql`

`database_observability.mysql` connects to a MySQL database and collects observability data from the `performance_schema` and `information_schema`.
The component collects query details, schema information, explain plans, query samples, and lock information.
It forwards this data as log entries to Loki receivers and exports targets for Prometheus scraping.

## Usage

```alloy
database_observability.mysql "<LABEL>" {
  data_source_name = <DATA_SOURCE_NAME>
  forward_to       = [<LOKI_RECEIVERS>]
}
```

## Arguments

You can use the following arguments with `database_observability.mysql`:

| Name                                       | Type                 | Description                                                                 | Default | Required |
|--------------------------------------------|----------------------|-----------------------------------------------------------------------------|---------|----------|
| `data_source_name`                         | `secret`             | [Data Source Name][] for the MySQL server to connect to. Required when no `database_instance` blocks are defined. |         | no       |
| `forward_to`                               | `list(LogsReceiver)` | Where to forward log entries after processing.                              |         | yes      |
| `targets`                                  | `list(map(string))`  | List of external targets to scrape.                                         |         | no       |
| `disable_collectors`                       | `list(string)`       | A list of collectors to disable from the default set.                       |         | no       |
| `enable_collectors`                        | `list(string)`       | A list of collectors to enable on top of the default set.                   |         | no       |
| `exclude_schemas`                          | `list(string)`       | A list of schemas to exclude from monitoring on top of the default exclusions. | `["alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin"]` | no       |
| `include_schemas`                          | `list(string)`       | A list of schemas to monitor. When empty, all non-excluded schemas are monitored. Items in `include_schemas` override the default exclusions, but cannot overlap with `exclude_schemas` or system schemas (`mysql`, `performance_schema`, `sys`, `information_schema`). | `[]` | no       |
| `allow_update_performance_schema_settings` | `boolean`            | Whether to allow updates to `performance_schema` settings in any collector. Enable this in conjunction with other collector-specific settings where required. | `false` | no       |

The following collectors are configurable:

| Name              | Description                                                  | Enabled by default |
|-------------------|--------------------------------------------------------------|--------------------|
| `query_details`   | Collect queries information.                                 | yes                |
| `schema_details`  | Collect schemas and tables from `information_schema`.        | yes                |
| `query_samples`   | Collect query samples.                                       | yes                |
| `setup_consumers` | Collect enabled `performance_schema.setup_consumers`.        | yes                |
| `setup_actors`    | Check and update `performance_schema.setup_actors` settings. | yes                |
| `locks`           | Collect queries that are waiting/blocking other queries.     | no                 |
| `explain_plans`   | Collect explain plans information.                           | yes                |

## Blocks

You can use the following blocks with `database_observability.mysql`:

{{< docs/alloy-config >}}

| Block                                            | Description                                       | Required |
|--------------------------------------------------|---------------------------------------------------|----------|
| [`cloud_provider`][cloud_provider]               | Provide Cloud Provider information.               | no       |
| `cloud_provider` > [`aws`][aws]                  | Provide AWS database host information.            | no       |
| `cloud_provider` > [`azure`][azure]              | Provide Azure database host information.          | no       |
| `cloud_provider` > [`gcp`][gcp]                  | Provide GCP database host information.            | no       |
| [`database_instance`][database_instance]                           | Define one database to monitor. Repeat the block to monitor several databases. | no       |
| `database_instance` > [`cloud_provider`][cloud_provider]  | Provide Cloud Provider information for one database. | no       |
| `database_instance` > [`rule`][rule]                      | Relabel the metrics and logs of one database.        | no       |
| [`clustering`][clustering]                       | Configure the component for when {{< param "PRODUCT_NAME" >}} is running in clustered mode. | no       |
| [`setup_consumers`][setup_consumers]             | Configure the `setup_consumers` collector.        | no       |
| [`setup_actors`][setup_actors]                   | Configure the `setup_actors` collector.           | no       |
| [`query_details`][query_details]                 | Configure the queries collector.                  | no       |
| [`schema_details`][schema_details]               | Configure the schema and table details collector. | no       |
| [`explain_plans`][explain_plans]                 | Configure the explain plans collector.            | no       |
| [`locks`][locks]                                 | Configure the locks collector.                    | no       |
| [`query_samples`][query_samples]                 | Configure the query samples collector.            | no       |
| [`health_check`][health_check]                   | Configure the health check collector.             | no       |
| [`prometheus_exporter`][prometheus_exporter]     | Configure the embedded mysqld_exporter.           | no       |

[cloud_provider]: #cloud_provider
[aws]: #aws
[azure]: #azure
[gcp]: #gcp
[database_instance]: #database_instance
[rule]: #rule
[clustering]: #clustering
[setup_consumers]: #setup_consumers
[query_details]: #query_details
[schema_details]: #schema_details
[explain_plans]: #explain_plans
[locks]: #locks
[query_samples]: #query_samples
[setup_actors]: #setup_actors
[health_check]: #health_check
[prometheus_exporter]: #prometheus_exporter

{{< /docs/alloy-config >}}

### `cloud_provider`

The `cloud_provider` block has no attributes.
It contains zero or one of the [`aws`][aws], [`azure`][azure], or [`gcp`][gcp] blocks.
You use the `cloud_provider` block to provide information related to the cloud provider that hosts the database under observation.
This information is appended as labels to the collected metrics.
The labels make it easier for you to filter and group your metrics.

[aws]: #aws
[azure]: #azure
[gcp]: #gcp

### `aws`

The `aws` block supplies the [ARN](https://docs.aws.amazon.com/IAM/latest/UserGuide/reference-arns.html) identifier for the database being monitored.

| Name  | Type     | Description                                             | Default | Required |
|-------|----------|---------------------------------------------------------|---------|----------|
| `arn` | `string` | The ARN associated with the database under observation. |         | yes      |

### `azure`

The `azure` block supplies the identifying information for the database being monitored.

| Name              | Type     | Description                                          | Default | Required |
|-------------------|----------|------------------------------------------------------|---------|----------|
| `subscription_id` | `string` | The Subscription ID for your Azure account.          |         | yes      |
| `resource_group`  | `string` | The Resource Group that holds the database resource. |         | yes      |
| `server_name`     | `string` | The database server name, for example `orders-db` for the host `orders-db.mysql.database.azure.com`. |         | no       |

### `gcp`

The `gcp` block supplies the identifying information for the GCP Cloud SQL database being monitored.

| Name              | Type     | Description                                                                                                                 | Default | Required |
|-------------------|----------|-----------------------------------------------------------------------------------------------------------------------------|---------|----------|
| `connection_name` | `string` | The Cloud SQL instance connection name in the format `project:region:instance`, for example `my-project:us-central1:my-db`. |         | yes      |

### `database_instance`

The `database_instance` block defines one database server to monitor.
Repeat the block to monitor several databases with a single component.
The block label must be unique across `database_instance` blocks and identifies the database in the component's metrics endpoint path.
Each `database_instance` block must also point to a distinct server: two blocks that resolve to the same host, port, and database name are rejected.

| Name               | Type                | Description                                               | Default | Required |
|--------------------|---------------------|-----------------------------------------------------------|---------|----------|
| `data_source_name` | `secret`            | [Data Source Name][] for the MySQL server to connect to. |         | yes      |

Each `database_instance` block can also contain a [`cloud_provider`][cloud_provider] block that applies to that database only, and [`rule`][rule] blocks that relabel the metrics and logs of that database only.

The component always embeds a `mysqld_exporter` for each `database_instance` block and serves its metrics on the block's metrics path.
Use the [`prometheus_exporter`][prometheus_exporter] block to configure it.
External exporter targets are only supported in the top-level single-DSN form.

When you define `database_instance` blocks, don't set the top-level `data_source_name`, `targets`, and `cloud_provider` arguments.
They're mutually exclusive with `database_instance` blocks.
All other arguments and blocks, such as collector settings and `prometheus_exporter`, apply to every configured database.

The metrics for each database are served on a separate `/db/<LABEL>/metrics` path under the component's HTTP endpoint, and the exported targets point to the corresponding path.
When you don't define `database_instance` blocks, the component serves metrics on its historical `/metrics` path.
The metrics endpoints are served exactly at those paths: requests to any other path under the component's HTTP endpoint return HTTP 404.

For example:

```alloy
database_observability.mysql "pool" {
  forward_to = [loki.write.logs_service.receiver]

  database_instance "orders" {
    data_source_name = sys.env("ORDERS_DSN")

    cloud_provider {
      aws {
        arn = "orders-rds-db-arn"
      }
    }

    rule {
      target_label = "environment"
      replacement  = "production"
    }
  }

  database_instance "billing" {
    data_source_name = sys.env("BILLING_DSN")

    rule {
      target_label = "environment"
      replacement  = "staging"
    }
  }
}
```

In this example, the metrics and logs of the `orders` database carry `environment="production"`, and those of the `billing` database carry `environment="staging"`.

### `rule`

The `rule` block relabels the metrics and the logs of the `database_instance` block that contains it.
Use it to tell the data of each monitored database apart, for example by environment, team, or tier.

{{< docs/shared lookup="reference/components/rule-block-database-observability.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `clustering`

| Name      | Type   | Description                                               | Default | Required |
|-----------|--------|-----------------------------------------------------------|---------|----------|
| `enabled` | `bool` | Enables distributing databases with other cluster nodes. | `false` | yes      |

When {{< param "PRODUCT_NAME" >}} is [using clustering][], and `enabled` is set to true, then this `database_observability.mysql` component instance opts-in to distributing its configured databases between all cluster nodes.

Clustering assumes that all cluster nodes are running with the same configuration file.
All component instances opting in to clustering use the instance key of each configured database, `<network>(<host>:<port>)/<dbname>`, and a consistent hashing algorithm to determine ownership of each database between the cluster peers.
Each peer then only collects from the subset of databases it's responsible for, and only exports the targets of those databases, so `prometheus.scrape` components on the same node scrape exactly the databases the node owns.
When a node joins or leaves the cluster, every peer recalculates ownership: expect a short gap or a brief duplicate collection for a database while its ownership moves.
This includes the collectors that update `performance_schema` settings, such as `setup_actors` and `setup_consumers`, which can briefly run from two nodes during the move: their updates are idempotent.
While the cluster isn't yet ready to admit traffic, for example while it's still forming and waiting for the minimum cluster size, the component doesn't collect from any database.

Clustering is also useful with a single database: when several cluster nodes run an identical configuration, exactly one node collects from the database at a time, which gives you a highly available setup without duplicate collection.

If {{< param "PRODUCT_NAME" >}} is _not_ running in clustered mode, then the block is a no-op and `database_observability.mysql` collects from every configured database.

[using clustering]: ../../../../get-started/clustering/

### `setup_consumers`

| Name               | Type       | Description                                                                                   | Default | Required |
|--------------------|------------|-----------------------------------------------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect `performance_schema.setup_consumers` information from the database. | `"1h"`  | no       |

### `query_details`

| Name               | Type       | Description                                          | Default | Required |
|--------------------|------------|------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect information from database. | `"1m"`  | no       |
| `statements_limit` | `integer`  | Max number of recent queries to collect details for. | `100`   | no       |

The collector throttles repeated emissions for the same schema and query digest.

### `schema_details`

| Name               | Type       | Description                                                 | Default | Required |
|--------------------|------------|-------------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect information from database.        | `"1m"`  | no       |
| `cache_enabled`    | `boolean`  | Deprecated. Whether to enable caching of table definitions. | `true`  | no       |
| `cache_size`       | `integer`  | Deprecated. Cache size.                                     | `256`   | no       |
| `cache_ttl`        | `duration` | Deprecated. Cache TTL.                                      | `"10m"` | no       |

The `cache_enabled`, `cache_size`, and `cache_ttl` settings are deprecated: they are accepted for backward compatibility, but ignored.

### `explain_plans`

| Name                   | Type       | Description                                                                     | Default | Required |
| ---------------------- | ---------- | ------------------------------------------------------------------------------- | ------- | -------- |
| `collect_interval`     | `duration` | How frequently to collect information from database.                            | `"1m"`  | no       |
| `initial_lookback`     | `duration` | How far back to look for explain plan queries on the first collection interval. | `"24h"` | no       |
| `per_collect_ratio`    | `float`    | Ratio of explain plan queries to collect per collect interval.                  | `1.0`   | no       |
| `log_explain_warnings` | `bool`     | Log the warnings of each explain plan at debug level.                           | `false` | no       |

When `log_explain_warnings` is `true` and the log level is `debug`, the collector runs `SHOW WARNINGS` on the monitored database after each `EXPLAIN` and logs the warnings next to the plan. The warnings explain plans that the plan alone doesn't, such as an index that can't be used because of a type or collation conversion. The collector logs the message of a warning only for the codes `1276`, `1287`, `1739`, and `3170`, and only the code of any other warning, because some messages quote the query. The plan sent to Loki doesn't change. The setting has no effect at other log levels.

### `locks`

| Name               | Type       | Description                                                                            | Default | Required |
| ------------------ | ---------- | -------------------------------------------------------------------------------------- | ------- | -------- |
| `collect_interval` | `duration` | How frequently to collect information from database.                                   | `"30s"`  | no       |
| `threshold`        | `duration` | Threshold for locks to be considered slow. Locks that exceed this duration are logged. | `"1s"`  | no       |

### `query_samples`

| Name                             | Type       | Description                                                                    | Default | Required |
|----------------------------------|------------|--------------------------------------------------------------------------------|---------|----------|
| `collect_interval`               | `duration` | How frequently to collect information from database.                           | `"10s"` | no       |
| `disable_query_redaction`        | `bool`     | Collect unredacted SQL query text (including query parameters) and query error messages. | `false` | no       |
| `auto_enable_setup_consumers`    | `boolean`  | Enables specific `performance_schema.setup_consumers` options. You must also enable `allow_update_performance_schema_settings`. | `false` | no       |
| `setup_consumers_check_interval` | `duration` | How frequently to check if `setup_consumers` are correctly enabled.            | `"1h"`  | no       |
| `sample_min_duration`            | `duration` | Minimum duration for query samples to be collected. Set to "0s" to disable filtering and collect all samples regardless of their duration.| `"0s"`  | no       |
| `wait_event_min_duration`        | `duration` | Minimum duration for a wait event to be collected. Set to "0s" to disable filtering and collect all wait events regardless of their duration.  | `"1us"` | no       |
| `max_samples_per_query`           | `int`      | Maximum completed samples emitted per `(schema, digest)` in one collection cycle. Set to `0` for no per-query limit. | `5`  | no       |
| `max_samples_per_collect`         | `int`      | Maximum completed samples emitted across all statements in one collection cycle. Set to `0` for no per-collection limit. | `50` | no       |
| `enable_pre_classified_wait_events` | `boolean` | When `true`, emits telemetry data with pre-classified wait event information.                              | `true` | no       |

The `query_samples` collector reads completed statements from Performance Schema each collect interval.

The collector ranks completed statements by elapsed duration and then CPU time, and caps them by `max_samples_per_query`
and `max_samples_per_collect`. When it drops a statement because of `sample_min_duration` or either sample cap, it emits
neither a query-sample log entry nor that statement's wait-event log entries. When `enable_pre_classified_wait_events` is
`true`, the `database_observability_wait_event_seconds_total` metric is updated before the sample caps are applied, so it
can include qualifying wait time from statements whose log entries the caps drop. Statements shorter than
`sample_min_duration` are filtered before collection, so the metric never includes their wait time.
For emitted samples, only wait event occurrences with a final duration of at least `wait_event_min_duration` are logged.

### `setup_actors`

| Name                       | Type       | Description                                                            | Default | Required |
| -------------------------- | ---------- | ---------------------------------------------------------------------- | ------- | -------- |
| `auto_update_setup_actors` | `boolean`  | Enables updates to `performance_schema.setup_actors` settings. You must also enable `allow_update_performance_schema_settings`.| `false` | no       |
| `collect_interval`         | `duration` | How frequently to check if `setup_actors` are configured correctly.    | `"1h"`  | no       |


### `health_check`

| Name                       | Type       | Description                                                            | Default | Required |
| -------------------------- | ---------- | ---------------------------------------------------------------------- | ------- | -------- |
| `collect_interval`         | `duration` | How frequently to run health checks.                                   | `"1h"`  | no       |

### `prometheus_exporter`

The `prometheus_exporter` block configures the embedded `mysqld_exporter` scrapers.
The `data_source_name` is inherited from the parent block.
By default, the embedded exporter enables only the collectors that Database Observability reads: `perf_schema.eventsstatements`, `global_status`, `global_variables`, and `slave_status`.
The `limit` of the `perf_schema.eventsstatements` collector defaults to `100`.
Use `enable_collectors` and `disable_collectors` to adjust this set, or `set_collectors` to replace it.
The embedded `perf_schema.eventsstatements` collector inherits the top-level `exclude_schemas` list. Setting `prometheus_exporter > perf_schema.eventsstatements > exclude_schemas` is discouraged because it can cause the embedded exporter and the component's collectors to monitor different schemas.
Configure the top-level `exclude_schemas` argument instead.
The `include_schemas` argument applies only to `database_observability.mysql` collectors and isn't forwarded to the embedded `mysqld_exporter`.

Refer to [`prometheus.exporter.mysql`](../../prometheus/prometheus.exporter.mysql/) docs for the full list of supported arguments and sub-blocks.

Unlike in `prometheus.exporter.mysql`, the `text_limit` argument of the `perf_schema.eventsstatements` block defaults to `0`.
The statement metrics then don't have a `digest_text` label, because the `query_details` collector sends the statement text as logs.

## Example

```alloy
database_observability.mysql "orders_db" {
  data_source_name = "user:pass@tcp(mysql:3306)/"
  forward_to       = [loki.relabel.orders_db.receiver]

  enable_collectors = ["query_samples", "explain_plans"]

  cloud_provider {
    aws {
      arn = "your-rds-db-arn"
    }
  }
}

loki.relabel "orders_db" {
  forward_to = [loki.write.logs_service.receiver]
  rule {
    target_label = "job"
    replacement  = "integrations/db-o11y"
  }
  rule {
    target_label = "instance"
    replacement  = "orders_db"
  }
}

discovery.relabel "orders_db" {
  targets = database_observability.mysql.orders_db.targets

  rule {
    target_label = "job"
    replacement  = "integrations/db-o11y"
  }
  rule {
    target_label = "instance"
    replacement  = "orders_db"
  }
}

prometheus.scrape "orders_db" {
  targets    = discovery.relabel.orders_db.targets
  job_name   = "integrations/db-o11y"
  forward_to = [prometheus.remote_write.metrics_service.receiver]
}

prometheus.remote_write "metrics_service" {
  endpoint {
    url = sys.env("<GRAFANA_CLOUD_HOSTED_METRICS_URL>")
    basic_auth {
      username = sys.env("<GRAFANA_CLOUD_HOSTED_METRICS_ID>")
      password = sys.env("<GRAFANA_CLOUD_RW_API_KEY>")
    }
  }
}

loki.write "logs_service" {
  endpoint {
    url = sys.env("<GRAFANA_CLOUD_HOSTED_LOGS_URL>")
    basic_auth {
      username = sys.env("<GRAFANA_CLOUD_HOSTED_LOGS_ID>")
      password = sys.env("<GRAFANA_CLOUD_RW_API_KEY>")
    }
  }
}
```

Replace the following:

* _`<GRAFANA_CLOUD_HOSTED_METRICS_URL>`_: The URL for your Grafana Cloud hosted metrics.
* _`<GRAFANA_CLOUD_HOSTED_METRICS_ID>`_: The user ID for your Grafana Cloud hosted metrics.
* _`<GRAFANA_CLOUD_RW_API_KEY>`_: Your Grafana Cloud API key.
* _`<GRAFANA_CLOUD_HOSTED_LOGS_URL>`_: The URL for your Grafana Cloud hosted logs.
* _`<GRAFANA_CLOUD_HOSTED_LOGS_ID>`_: The user ID for your Grafana Cloud hosted logs.

[Data Source Name]: https://github.com/go-sql-driver/mysql#dsn-data-source-name

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`database_observability.mysql` can accept arguments from the following components:

- Components that export [Targets](../../../compatibility/#targets-exporters)
- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)

`database_observability.mysql` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
