---
canonical: https://grafana.com/docs/alloy/latest/reference/components/database_observability.postgres/
description: Learn about database_observability.postgres
title: database_observability.postgres
labels:
  stage: general-availability
  products:
    - oss
---

# `database_observability.postgres`

`database_observability.postgres` connects to a PostgreSQL database and collects observability data from system catalogs and the `pg_stat_statements` extension.
The component collects query details, schema information, explain plans, query samples, and processes PostgreSQL logs.
It forwards this data as log entries to Loki receivers and exports targets for Prometheus scraping.

## Usage

```alloy
database_observability.postgres "<LABEL>" {
  data_source_name = <DATA_SOURCE_NAME>
  forward_to       = [<LOKI_RECEIVERS>]
}
```

## Arguments

You can use the following arguments with `database_observability.postgres`:

| Name                 | Type                 | Description                                                 | Default | Required |
|----------------------|----------------------|-------------------------------------------------------------|---------|----------|
| `data_source_name`   | `secret`             | [Data Source Name][] for the Postgres server to connect to. Required when no `database_instance` blocks are defined. |         | no       |
| `forward_to`         | `list(LogsReceiver)` | Where to forward log entries after processing.              |         | yes      |
| `targets`            | `list(map(string))`  | List of external targets to scrape for Prometheus metrics.  |         | no       |
| `disable_collectors` | `list(string)`       | A list of collectors to disable from the default set.       |         | no       |
| `enable_collectors`  | `list(string)`       | A list of collectors to enable on top of the default set.   |         | no       |
| `exclude_databases`  | `list(string)`       | A list of databases to exclude from monitoring on top of the default exclusions. | `["alloydbadmin", "alloydbmetadata", "azure_maintenance", "azure_sys", "cloudsqladmin", "rdsadmin", "template0", "template1"]` | no       |
| `include_databases`  | `list(string)`       | A list of databases to monitor. When empty, all non-excluded databases are monitored. Items in `include_databases` override the default exclusions, but cannot overlap with `exclude_databases` or `azure_maintenance`. | `[]` | no       |
| `exclude_users`      | `list(string)`       | A list of users to exclude from monitoring on top of the default exclusions.     | `["azuresu", "cloudsqladmin", "db-o11y", "rdsadmin"]` | no       |
| `include_users`      | `list(string)`       | A list of users to monitor. When empty, all non-excluded users are monitored. Items in `include_users` override the default exclusions, but cannot overlap with `exclude_users`. `exclude_current_user` still takes precedence. | `[]` | no       |
| `exclude_current_user` | `bool`             | Exclude from activity monitoring the user that Alloy uses to connect to the database. The resolved username is automatically added to `exclude_users`, if not already present. | `true` | no       |

[Data Source Name]: https://pkg.go.dev/github.com/lib/pq#hdr-URL_connection_strings-NewConfig

Refer to the [PostgreSQL documentation](https://www.postgresql.org/docs/current/libpq-connect.html#LIBPQ-CONNSTRING) for more information about the format of the connection strings in `data_source_name`.

## Exports

The following fields are exported and can be referenced by other components:

| Name             | Type                        | Description                                                            |
| ---------------- | --------------------------- | ---------------------------------------------------------------------- |
| `logs_receiver`  | `LogsReceiver`              | Receiver for PostgreSQL logs that processes and exports error metrics. Exported in the single-DSN form only. |
| `logs_receivers` | `map(LogsReceiver)`         | One logs receiver per [`database_instance`][database_instance] block, keyed by block label. Empty in the single-DSN form. |
| `targets`        | `list(map(string))`         | Targets that can be used to collect metrics from the component.        |

The following collectors are configurable:

| Name             | Description                                                           | Enabled by default |
|------------------|-----------------------------------------------------------------------|--------------------|
| `explain_plans`  | Collect query explain plans.                                          | yes                |
| `table_stats`    | Collect table-level scan statistics.                                  | no                 |
| `index_stats`    | Collect per-index usage statistics.                                   | no                 |
| `query_details`  | Collect queries information.                                          | yes                |
| `query_samples`  | Collect query samples and wait events information.                    | yes                |
| `schema_details` | Collect schemas, tables, and columns from PostgreSQL system catalogs. | yes                |

## Blocks

You can use the following blocks with `database_observability.postgres`:

{{< docs/alloy-config >}}

| Block                              | Description                                       | Required |
|------------------------------------|---------------------------------------------------|----------|
| [`cloud_provider`][cloud_provider]   | Provide Cloud Provider information.               | no       |
| `cloud_provider` > [`aws`][aws]      | Provide AWS database host information.            | no       |
| `cloud_provider` > [`azure`][azure]  | Provide Azure database host information.          | no       |
| `cloud_provider` > [`gcp`][gcp]      | Provide GCP database host information.            | no       |
| [`database_instance`][database_instance]                  | Define one database to monitor. Repeat the block to monitor several databases. | no       |
| `database_instance` > [`cloud_provider`][cloud_provider]  | Provide Cloud Provider information for one database. | no       |
| `database_instance` > [`rule`][rule]                      | Relabel the metrics and logs of one database.        | no       |
| [`clustering`][clustering]         | Configure the component for when {{< param "PRODUCT_NAME" >}} is running in clustered mode. | no       |
| [`query_details`][query_details]   | Configure the queries collector.                  | no       |
| [`query_samples`][query_samples]   | Configure the query samples collector.            | no       |
| [`schema_details`][schema_details] | Configure the schema and table details collector. | no       |
| [`explain_plans`][explain_plans]   | Configure the explain plans collector.            | no       |
| [`logs`][logs]                     | Configure the logs collector.                     | no       |
| [`health_check`][health_check]               | Configure the health check collector.   | no       |
| [`prometheus_exporter`][prometheus_exporter] | Configure the embedded `postgres_exporter`. | no       |

[cloud_provider]: #cloud_provider
[aws]: #aws
[azure]: #azure
[gcp]: #gcp
[database_instance]: #database_instance
[rule]: #rule
[clustering]: #clustering
[query_details]: #query_details
[query_samples]: #query_samples
[schema_details]: #schema_details
[explain_plans]: #explain_plans
[logs]: #logs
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
| `server_name`     | `string` | The database server name, for example `orders-db` for the host `orders-db.postgres.database.azure.com`. |         | no       |

### `gcp`

The `gcp` block supplies the identifying information for the GCP Cloud SQL database being monitored.

| Name              | Type     | Description                                                                                                                 | Default | Required |
|-------------------|----------|-----------------------------------------------------------------------------------------------------------------------------|---------|----------|
| `connection_name` | `string` | The Cloud SQL instance connection name in the format `project:region:instance`, for example `my-project:us-central1:my-db`. |         | yes      |

### `database_instance`

The `database_instance` block defines one database server to monitor.
Repeat the block to monitor several databases with a single component.
The block label must be unique across `database_instance` blocks and identifies the database in the component's metrics endpoint path and in the `logs_receivers` export.
Each `database_instance` block must also point to a distinct server: two blocks that resolve to the same host, port, and database name are rejected.

| Name               | Type                | Description                                                  | Default | Required |
|--------------------|---------------------|--------------------------------------------------------------|---------|----------|
| `data_source_name` | `secret`            | [Data Source Name][] for the Postgres server to connect to. |         | yes      |

Each `database_instance` block can also contain a [`cloud_provider`][cloud_provider] block that applies to that database only, and [`rule`][rule] blocks that relabel the metrics and logs of that database only.

The component always embeds a `postgres_exporter` for each `database_instance` block and serves its metrics on the block's metrics path.
Use the [`prometheus_exporter`][prometheus_exporter] block to configure it.
External exporter targets are only supported in the top-level single-DSN form.

When you define `database_instance` blocks, don't set the top-level `data_source_name`, `targets`, and `cloud_provider` arguments.
They're mutually exclusive with `database_instance` blocks.
All other arguments and blocks, such as collector settings and `prometheus_exporter`, apply to every configured database.

The metrics for each database are served on a separate `/db/<LABEL>/metrics` path under the component's HTTP endpoint, and the exported targets point to the corresponding path.
When you don't define `database_instance` blocks, the component serves metrics on its historical `/metrics` path.
The metrics endpoints are served exactly at those paths: requests to any other path under the component's HTTP endpoint return HTTP 404.

Each database also gets its own logs receiver in the `logs_receivers` export, keyed by the block label.
Forward each database's PostgreSQL logs to its own receiver so log-derived error metrics are attributed to the right database.

For example:

```alloy
database_observability.postgres "pool" {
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

loki.source.file "orders_db_logs" {
  targets    = local.file_match.orders_db_logs.targets
  forward_to = [database_observability.postgres.pool.logs_receivers["orders"]]
}
```

In this example, the metrics and logs of the `orders` database carry `environment="production"`, and those of the `billing` database carry `environment="staging"`.

The component doesn't forward the raw PostgreSQL log lines it receives on `logs_receivers`.
It reads them to derive error-message entries, and those derived entries are what the `rule` blocks relabel.
Deriving them requires [`logs.enable_error_logs_processing`][logs], which is disabled by default.

### `rule`

The `rule` block relabels the metrics and the logs of the `database_instance` block that contains it.
Use it to tell the data of each monitored database apart, for example by environment, team, or tier.

{{< docs/shared lookup="reference/components/rule-block-database-observability.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `clustering`

| Name      | Type   | Description                                               | Default | Required |
|-----------|--------|-----------------------------------------------------------|---------|----------|
| `enabled` | `bool` | Enables distributing databases with other cluster nodes. | `false` | yes      |

When {{< param "PRODUCT_NAME" >}} is [using clustering][], and `enabled` is set to true, then this `database_observability.postgres` component instance opts-in to distributing its configured databases between all cluster nodes.

Clustering assumes that all cluster nodes are running with the same configuration file.
All component instances opting in to clustering use the instance key of each configured database, `postgresql://<host>:<port>/<dbname>`, and a consistent hashing algorithm to determine ownership of each database between the cluster peers.
Each peer then only collects from the subset of databases it's responsible for, and only exports the targets of those databases, so `prometheus.scrape` components on the same node scrape exactly the databases the node owns.
When a node joins or leaves the cluster, every peer recalculates ownership: expect a short gap or a brief duplicate collection for a database while its ownership moves.
While the cluster isn't yet ready to admit traffic, for example while it's still forming and waiting for the minimum cluster size, the component doesn't collect from any database.

Every node exports the logs receivers of all configured databases, whether it owns them or not: a node that doesn't own a database accepts and discards entries sent to that database's receiver.
Log pipelines that forward PostgreSQL logs to the exported receivers therefore work unchanged on every node, but only the owning node processes the logs into error metrics.

Clustering is also useful with a single database: when several cluster nodes run an identical configuration, exactly one node collects from the database at a time, which gives you a highly available setup without duplicate collection.

If {{< param "PRODUCT_NAME" >}} is _not_ running in clustered mode, then the block is a no-op and `database_observability.postgres` collects from every configured database.

[using clustering]: ../../../../get-started/clustering/

### `query_details`

| Name               | Type       | Description                                          | Default | Required |
|--------------------|------------|------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect information from database. | `"1m"`  | no       |
| `statements_limit` | `integer`  | Max number of recent queries to collect details for. | `100`   | no       |

The `query_details` collector throttles repeated emissions for the same database and query ID.

### `query_samples`

| Name                      | Type       | Description                                                   | Default | Required |
|---------------------------|------------|---------------------------------------------------------------|---------|----------|
| `collect_interval`        | `duration` | How frequently to collect information from database.          | `"10s"` | no       |
| `disable_query_redaction` | `bool`     | Collect unredacted SQL query text (might include parameters). | `false` | no       |
| `exclude_current_user`    | `bool`     | Deprecated. Use the top-level `exclude_current_user` argument instead. This setting takes precedence over the top-level setting. | (unset) | no       |
| `enable_pre_classified_wait_events`   | `boolean`  | When `true`, emits telemetry data with pre-classified wait event information. | `true` | no       |

### `schema_details`

| Name               | Type       | Description                                                 | Default | Required |
|--------------------|------------|-------------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect information from database.        | `"1m"`  | no       |
| `cache_enabled`    | `boolean`  | Deprecated. Whether to enable caching of table definitions. | `true`  | no       |
| `cache_size`       | `integer`  | Deprecated. Cache size.                                     | `256`   | no       |
| `cache_ttl`        | `duration` | Deprecated. Cache TTL.                                      | `"10m"` | no       |

The `cache_enabled`, `cache_size`, and `cache_ttl` settings are deprecated: they are accepted for backward compatibility, but ignored.

### `explain_plans`

| Name                | Type       | Description                                              | Default | Required |
|---------------------|------------|----------------------------------------------------------|---------|----------|
| `collect_interval`  | `duration` | How frequently to collect information from database.     | `"1m"`  | no       |
| `per_collect_ratio` | `float64`  | The ratio of queries to collect explain plans for.       | `1.0`   | no       |
| `log_verbose_plans` | `bool`     | Log a second, verbose plan of each query at debug level. | `false` | no       |

When `log_verbose_plans` is `true` and the log level is `debug`, the collector runs a second `EXPLAIN` for each query on the monitored database and logs its plan next to the regular one.
The verbose plan adds the schema of each table, the columns each step returns, and the planner settings that differ from the defaults, and lists every partition of a partitioned table.
The plan sent to Loki doesn't change.
The setting has no effect at other log levels.

### `logs`

| Name                           | Type   | Description                                                              | Default | Required |
|--------------------------------|--------|--------------------------------------------------------------------------|---------|----------|
| `enable_error_logs_processing` | `bool` | Emit per-query error telemetry by pairing error and statement log lines. | `false` | no       |

The `logs` collector is always enabled and counts server errors from the PostgreSQL logs forwarded to `logs_receiver`. When `enable_error_logs_processing` is `true`, the collector additionally emits per-query error telemetry that associates each error with the query that caused it.

### `health_check`

| Name               | Type       | Description                                          | Default | Required |
|--------------------|------------|------------------------------------------------------|---------|----------|
| `collect_interval` | `duration` | How frequently to collect information from database. | `"1h"`  | no       |

### `prometheus_exporter`

The `prometheus_exporter` block configures the embedded `postgres_exporter` scrapers.
The `data_source_name` is inherited from the parent block.
By default the embedded exporter enables the `database`, `database_wraparound`, `postmaster`, `replication`, `stat_bgwriter`, `stat_checkpointer`, `stat_statements`, and `wal` collectors.
Setting `enabled_collectors` replaces this default set instead of adding to it.
To keep one of these default collectors, include it in the list.
If you set `enabled_collectors`, always include `stat_statements` to retain query performance metrics.

The embedded exporter also collects `settings`, `stat_activity`, `stat_archiver`, `stat_replication`, and `replication_slots` independently of `enabled_collectors` to preserve the metrics previously collected by the legacy exporter.
Set `disable_default_metrics` to suppress the default groups and standalone collectors.
Settings remain independently controlled by `disable_settings_metrics`, including when `disable_default_metrics` is `true`.
Custom query namespaces replace their corresponding migrated default groups.

The migrated metric groups include a credential-free `server` label containing the PostgreSQL host and port.
Collectors outside these migrated groups, including `stat_statements`, retain their original labels.
The exporter uses upstream's `replication_slots` collector and plural metric names.
The `replication_slot` name remains accepted in `enabled_collectors` as a deprecated alias for `replication_slots` and logs a warning asking you to use `replication_slots`.
If you list both names, the collector runs once.
The alias only preserves the configuration name; metrics and scrape diagnostic labels use the new names.
This collector combines the existing slot metrics with the active and lag metrics, so it also exposes the slot metrics when only the migrated default groups are selected.
Both components preserve the migrated default groups and their server identity for each configured database instance.

The embedded exporter inherits the top-level `exclude_databases` list in both `autodiscovery > database_denylist` and `stat_statements > exclude_databases`, inherits `include_databases` in `autodiscovery > database_allowlist`, and inherits the effective top-level `exclude_users` list in `stat_statements > exclude_users`.
Setting these nested filter lists in `prometheus_exporter` is discouraged because it can cause the embedded exporter and the component's collectors to monitor different databases or users.
Configure the top-level `exclude_databases`, `include_databases`, and `exclude_users` arguments instead.

The embedded `stat_statements` collector also applies the top-level `include_databases` and `include_users` lists.
A database or user in both an include list and the matching nested `stat_statements` exclude list is excluded, and `exclude_current_user` takes precedence over `include_users`.

If you add `stat_database` or `locks` to `enabled_collectors`, those collectors apply the top-level `exclude_databases` and `include_databases` lists, the same lists the component's own collectors use.
They don't apply the nested `autodiscovery` lists.

The embedded `database` collector skips every database in `autodiscovery > database_denylist`, which includes the default exclusions, so it doesn't report `pg_database_size_bytes` or `pg_database_connection_limit` for them.
This includes the `template0` and `template1` template databases.

Refer to [`prometheus.exporter.postgres`](../../prometheus/prometheus.exporter.postgres/) docs for the full list of supported arguments and sub-blocks.

## `logs` collector

The `logs` collector processes PostgreSQL logs received through the `logs_receiver` entry point. It counts server errors and exposes them as a Prometheus metric on the component's metrics endpoint. When [`enable_error_logs_processing`](#logs) is `true`, it also emits per-query error telemetry as Loki log entries, so each error can be associated with the query that caused it.
When you define [`database_instance`][database_instance] blocks, each database has its own entry point in the `logs_receivers` export instead, keyed by block label.

The `logs_receiver` entry point must be fed by `loki` log source components, for example:

- `loki.source.file`: to read and process PostgreSQL log files from a self-managed database instance
- `otelcol.receiver.awscloudwatch` and `otelcol.exporter.loki`: to read and process CloudWatch Logs for an AWS RDS instance

PostgreSQL must be configured with a specific `log_line_prefix` so the collector can parse the logs.

{{< admonition type="note" >}}
Refer to the [PostgreSQL setup documentation](https://grafana.com/docs/grafana-cloud/monitor-infrastructure/database-observability/set-up/postgres/) for the required `log_line_prefix` and detailed log configuration options.
{{< /admonition >}}

## Example

```alloy
database_observability.postgres "orders_db" {
  data_source_name = "postgres://user:pass@localhost:5432/dbname"
  forward_to       = [loki.relabel.orders_db.receiver]

  // Enable per-query error telemetry from the processed PostgreSQL logs.
  logs {
    enable_error_logs_processing = true
  }
}

// OPTIONAL: read PostgreSQL log files and forward to logs collector
loki.source.file "postgres_logs" {
  targets = [{
    __path__ = "/var/log/postgresql/postgresql-*.log",
    job      = "postgres-logs",
  }]

  forward_to = [database_observability.postgres.orders_db.logs_receiver]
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
  targets = database_observability.postgres.orders_db.targets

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

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`database_observability.postgres` can accept arguments from the following components:

- Components that export [Targets](../../../compatibility/#targets-exporters)
- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)

`database_observability.postgres` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)
- Components that consume [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
