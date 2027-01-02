---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.exporter.sql/
description: Learn about prometheus.exporter.sql
labels:
  stage: general-availability
  products:
    - oss
title: prometheus.exporter.sql
---

# `prometheus.exporter.sql`

The `prometheus.exporter.sql` component embeds the [`sql_exporter`][sql-exporter] to collect metrics from any SQL database using custom SQL queries and expose them as Prometheus metrics.

You can specify multiple `prometheus.exporter.sql` components by giving them different labels.

[sql-exporter]: https://github.com/burningalchemist/sql_exporter

## Usage

```alloy
prometheus.exporter.sql "<LABEL>" {
  data_source_name = "<DATA_SOURCE_NAME>"

  collectors = "<COLLECTORS>"
}
```

## Arguments

You can use the following arguments with `prometheus.exporter.sql`:

| Name                      | Type                 | Description                                                                     | Default   | Required |
| ------------------------- | -------------------- | ------------------------------------------------------------------------------- | --------- | -------- |
| `data_source_name`        | `secret`             | Data source name (DSN) of the database to collect metrics from.                 |           | yes      |
| `collectors`              | `string` or `secret` | Inline YAML that defines collectors mapping SQL queries to Prometheus metrics.  |           | no       |
| `collector_files`         | `list(string)`       | Glob patterns of files that define collectors mapping SQL queries to metrics.   | `[]`      | no       |
| `connection_name`         | `string`             | Name for the connection. Enables the `up` and `scrape_duration_seconds` metrics. | `""`     | no       |
| `enable_ping`             | `bool`               | Whether to ping the database before executing collectors.                       | `false`   | no       |
| `enable_query_metrics`    | `bool`               | Whether to expose per-query duration and row count metrics.                     | `false`   | no       |
| `max_connection_lifetime` | `duration`           | Maximum lifetime of a connection. `0` keeps connections forever.                | `"0s"`    | no       |
| `max_connections`         | `int`                | Maximum number of open connections to the database.                             | `3`       | no       |
| `max_idle_connections`    | `int`                | Maximum number of idle connections in the connection pool.                      | `3`       | no       |
| `min_interval`            | `duration`           | Minimum interval between query executions within a scrape.                      | `"0s"`    | no       |
| `scrape_timeout`          | `duration`           | Timeout for each scrape.                                                        | `"10s"`   | no       |
| `scrape_timeout_offset`   | `duration`           | Offset subtracted from `scrape_timeout` for each individual query.              | `"500ms"` | no       |

At least one of `collectors` or `collector_files` must be set.
`max_connections` and `max_idle_connections` must each be at least `1`.
`scrape_timeout`, `scrape_timeout_offset`, and `min_interval` can't be negative, and `scrape_timeout` and `scrape_timeout_offset` must be positive.
`max_connection_lifetime` can't be negative.
{{< param "PRODUCT_NAME" >}} parses collectors strictly and rejects unknown fields.

The [`sql_exporter` documentation][sql-exporter-dsn] describes the `data_source_name` formats for the supported databases.
{{< param "PRODUCT_NAME" >}} supports all database drivers that [`sql_exporter`][sql-exporter] supports, such as PostgreSQL, MySQL, and Microsoft SQL Server.

{{< admonition type="note" >}}
If your username or password contains special characters, you must URL encode the characters in the `data_source_name` argument.
For more information, refer to the [Data Source Names][sql-exporter-dsn] section in the `sql_exporter` documentation.
{{< /admonition >}}

{{< param "PRODUCT_NAME" >}} includes `connection_name` in this component's log messages.
It maps to the [`sql_exporter`][sql-exporter-config] `target.name` setting.

When you set `connection_name`, the exporter also emits the `up` and `scrape_duration_seconds` metrics for the connection.
The exporter doesn't apply the name as a label on those metrics.

### Collectors

Collectors define which SQL queries run on the database and how the query results map to Prometheus metrics.

The `collectors` argument must be a YAML string containing a sequence of collector objects.
The `collector_files` argument must be a list of glob patterns pointing to files that each define a single collector object.
You typically load `collector_files` from the exports of another component.
For example,

- `local.file.<LABEL>.content` when combined with `local.file_match`
- `remote.http.<LABEL>.content`
- `remote.s3.<LABEL>.content`

Each collector uses the [`sql_exporter` collector format][sql-exporter-collectors].
For example:

```yaml
- collector_name: app_metrics
  metrics:
    - metric_name: app_rows_total
      type: gauge
      help: 'Number of rows in the application table.'
      values: [count]
      query: |
        SELECT COUNT(*) AS count FROM app_rows
```

The [sql_exporter examples][sql-exporter-examples] show more complete collector definitions.

Relative paths in `collector_files` are resolved against the working directory of the {{< param "PRODUCT_NAME" >}} process.

The component sets the `instance` label on its exported targets to the full component ID, since data source names can't reliably be reduced to a host.

[sql-exporter-collectors]: https://github.com/burningalchemist/sql_exporter#collectors
[sql-exporter-config]: https://github.com/burningalchemist/sql_exporter#configuration
[sql-exporter-dsn]: https://github.com/burningalchemist/sql_exporter#data-source-names-dsn
[sql-exporter-examples]: https://github.com/burningalchemist/sql_exporter/tree/master/examples

## Blocks

The `prometheus.exporter.sql` component doesn't support any blocks. You can configure this component with arguments.

## Exported fields

{{< docs/shared lookup="reference/components/exporter-component-exports.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Component health

`prometheus.exporter.sql` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`prometheus.exporter.sql` doesn't expose any component-specific debug information.

## Debug metrics

`prometheus.exporter.sql` doesn't expose any component-specific debug metrics.

## Example

This example collects custom application metrics from a PostgreSQL database:

```alloy
prometheus.exporter.sql "app_metrics" {
  data_source_name = "postgresql://<USERNAME>:<PASSWORD>@<DATABASE_HOST>:5432/<DATABASE_NAME>"

  collectors = `
- collector_name: app_metrics
  metrics:
    - metric_name: app_rows_total
      type: gauge
      help: 'Number of rows in the application table.'
      values: [count]
      query: |
        SELECT COUNT(*) AS count FROM app_rows
`
}

// Configure a prometheus.scrape component to collect metrics from prometheus.exporter.sql.
prometheus.scrape "demo" {
  targets    = prometheus.exporter.sql.app_metrics.targets
  forward_to = [prometheus.remote_write.demo.receiver]
}

prometheus.remote_write "demo" {
  endpoint {
    url = "<PROMETHEUS_REMOTE_WRITE_URL>"

    basic_auth {
      username = "<USERNAME>"
      password = "<PASSWORD>"
    }
  }
}
```

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.exporter.sql` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
