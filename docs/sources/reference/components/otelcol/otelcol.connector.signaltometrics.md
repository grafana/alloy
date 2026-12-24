---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.connector.signaltometrics/
description: Learn about otelcol.connector.signaltometrics
labels:
  stage: experimental
  products:
    - oss
title: otelcol.connector.signaltometrics
---

# `otelcol.connector.signaltometrics`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`otelcol.connector.signaltometrics` accepts metric data points, logs, spans, and profiles from other `otelcol` components and generates metrics from them using [OpenTelemetry Transformation Language][OTTL] expressions.
You can use it to produce sums, gauges, explicit bucket histograms, and exponential histograms from any supported signal.

{{< admonition type="note" >}}
`otelcol.connector.signaltometrics` is a wrapper over the upstream OpenTelemetry Collector Contrib `signaltometrics` connector.
Bug reports or feature requests are redirected to the upstream repository if necessary.
{{< /admonition >}}

You can specify multiple `otelcol.connector.signaltometrics` components by giving them different labels.

## Usage

```alloy
otelcol.connector.signaltometrics "<LABEL>" {
  // One or more spans, datapoints, logs, or profiles blocks.
  spans {
    name = "<METRIC_NAME>"
    // One of histogram, exponential_histogram, sum, or gauge.
    sum {
      value = "<OTTL_VALUE_EXPRESSION>"
    }
  }

  output {
    metrics = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.connector.signaltometrics`:

| Name         | Type     | Description                                                            | Default       | Required |
| ------------ | -------- | ---------------------------------------------------------------------- | ------------- | -------- |
| `error_mode` | `string` | How the connector reacts to errors when it evaluates OTTL expressions. | `"ignore"`    | no       |

The `error_mode` argument determines how the connector reacts to errors that occur while it evaluates an OTTL condition or expression during runtime data consumption.
This setting doesn't affect errors during OTTL parsing at configuration time, which always causes a startup failure.
You can set `error_mode` to one of the following values:

* `propagate`: Return the error up the pipeline. {{< param "PRODUCT_NAME" >}} drops the payload from the pipeline.
* `ignore`: Ignore the error and continue to process data. If an error occurs, {{< param "PRODUCT_NAME" >}} skips the record and logs the error.
* `silent`: Ignore the error and continue to process data. If an error occurs, {{< param "PRODUCT_NAME" >}} skips the record and doesn't log the error.

## Blocks

You can use the following blocks with `otelcol.connector.signaltometrics`:

{{< docs/alloy-config >}}

| Block                                                              | Description                                                                 | Required |
| ------------------------------------------------------------------ | --------------------------------------------------------------------------- | -------- |
| [`output`][output]                                                 | Configures where to send received telemetry data.                           | yes      |
| [`datapoints`][datapoints]                                         | Configures a metric generated from metric data points.                      | no       |
| `datapoints` > [`attributes`][attributes]                          | Configures the attributes to group the generated metric by.                 | no       |
| `datapoints` > [`exponential_histogram`][exponential_histogram]    | Generates an exponential histogram metric.                                  | no       |
| `datapoints` > [`gauge`][gauge]                                    | Generates a gauge metric.                                                   | no       |
| `datapoints` > [`histogram`][histogram]                            | Generates an explicit bucket histogram metric.                              | no       |
| `datapoints` > [`include_resource_attributes`][include]            | Configures the resource attributes to include in the generated metric.      | no       |
| `datapoints` > [`sum`][sum]                                        | Generates a sum metric.                                                     | no       |
| [`debug_metrics`][debug_metrics]                                   | Configures the metrics that this component generates to monitor its state.  | no       |
| [`logs`][logs]                                                     | Configures a metric generated from log records.                             | no       |
| `logs` > [`attributes`][attributes]                                | Configures the attributes to group the generated metric by.                 | no       |
| `logs` > [`exponential_histogram`][exponential_histogram]          | Generates an exponential histogram metric.                                  | no       |
| `logs` > [`gauge`][gauge]                                          | Generates a gauge metric.                                                   | no       |
| `logs` > [`histogram`][histogram]                                  | Generates an explicit bucket histogram metric.                              | no       |
| `logs` > [`include_resource_attributes`][include]                  | Configures the resource attributes to include in the generated metric.      | no       |
| `logs` > [`sum`][sum]                                              | Generates a sum metric.                                                     | no       |
| [`profiles`][profiles]                                             | Configures a metric generated from profiles.                                | no       |
| `profiles` > [`attributes`][attributes]                            | Configures the attributes to group the generated metric by.                 | no       |
| `profiles` > [`exponential_histogram`][exponential_histogram]      | Generates an exponential histogram metric.                                  | no       |
| `profiles` > [`gauge`][gauge]                                      | Generates a gauge metric.                                                   | no       |
| `profiles` > [`histogram`][histogram]                              | Generates an explicit bucket histogram metric.                              | no       |
| `profiles` > [`include_resource_attributes`][include]              | Configures the resource attributes to include in the generated metric.      | no       |
| `profiles` > [`sum`][sum]                                          | Generates a sum metric.                                                     | no       |
| [`spans`][spans]                                                   | Configures a metric generated from spans.                                   | no       |
| `spans` > [`attributes`][attributes]                               | Configures the attributes to group the generated metric by.                 | no       |
| `spans` > [`exponential_histogram`][exponential_histogram]         | Generates an exponential histogram metric.                                  | no       |
| `spans` > [`gauge`][gauge]                                         | Generates a gauge metric.                                                   | no       |
| `spans` > [`histogram`][histogram]                                 | Generates an explicit bucket histogram metric.                              | no       |
| `spans` > [`include_resource_attributes`][include]                 | Configures the resource attributes to include in the generated metric.      | no       |
| `spans` > [`sum`][sum]                                             | Generates a sum metric.                                                     | no       |

You must define at least one `spans`, `datapoints`, `logs`, or `profiles` block.

[output]: #output
[datapoints]: #datapoints
[logs]: #logs
[profiles]: #profiles
[spans]: #spans
[attributes]: #attributes
[include]: #include_resource_attributes
[histogram]: #histogram
[exponential_histogram]: #exponential_histogram
[sum]: #sum
[gauge]: #gauge
[debug_metrics]: #debug_metrics

{{< /docs/alloy-config >}}

### `spans`

The `spans` block configures a metric generated from spans.

You can specify multiple `spans` blocks to define different metrics.

| Name          | Type           | Description                                 | Default | Required |
| ------------- | -------------- | ------------------------------------------- | ------- | -------- |
| `name`        | `string`       | Name of the generated metric.               |         | yes      |
| `conditions`  | `list(string)` | OTTL conditions that filter incoming spans. | `[]`    | no       |
| `description` | `string`       | Description of the generated metric.        | `""`    | no       |
| `unit`        | `string`       | Unit associated with the generated metric.  | `""`    | no       |

Each `spans` block must contain exactly one of the [`histogram`][histogram], [`exponential_histogram`][exponential_histogram], [`sum`][sum], or [`gauge`][gauge] blocks, which defines the type of metric to generate.

The `conditions` argument accepts a list of [OTTL][] conditions that the connector combines with a logical OR.
The connector processes data into the metric only when at least one condition evaluates to `true`.
If you don't specify `conditions`, the connector processes all data.

[spans]: #spans
[attributes]: #attributes
[exponential_histogram]: #exponential_histogram
[sum]: #sum
[gauge]: #gauge
[histogram]: #histogram

### `datapoints`

The `datapoints` block configures a metric generated from metric data points.

You can specify multiple `datapoints` blocks to define different metrics.

This block shares the same configuration structure as [`spans`][spans].
Refer to the [`spans`][spans] block documentation for the complete list of supported arguments and blocks.

### `logs`

The `logs` block configures a metric generated from log records.

You can specify multiple `logs` blocks to define different metrics.

This block shares the same configuration structure as [`spans`][spans].
Refer to the [`spans`][spans] block documentation for the complete list of supported arguments and blocks.

### `profiles`

The `profiles` block configures a metric generated from profiles.

You can specify multiple `profiles` blocks to define different metrics.
This block shares the same configuration structure as [`spans`][spans].
Refer to the [`spans`][spans] block documentation for the complete list of supported arguments and blocks.
Use profile [OTTL][] expressions in `conditions` and in the metric type’s value expression.

### `attributes`

The `attributes` block specifies a data point attribute to group the generated metric by.

Each unique combination of attribute values generates a separate data point on the metric.
You can specify multiple `attributes` blocks within a `spans`, `datapoints`, `logs`, or `profiles` block to group by multiple attributes.

You can use the following arguments:

| Name            | Type      | Description                                                  | Default | Required |
| --------------- | --------- | ------------------------------------------------------------ | ------- | -------- |
| `key`           | `string`  | Attribute key name.                                          |         | yes      |
| `default_value` | `any`     | Value used when the attribute is missing from the data.      |         | no       |
| `optional`      | `boolean` | Generate the metric even when the attribute is missing.      | `false` | no       |

You can set at most one of `default_value` or `optional` for a given attribute.
If you don't set either option, the connector drops data points that don't have the attribute from the generated metric.

### `include_resource_attributes`

The `include_resource_attributes` block specifies a resource attribute to include in the generated metric.

If you don't specify any `include_resource_attributes` blocks, the connector includes all resource attributes.
If you specify one or more blocks, the connector includes only the listed resource attributes.

This block supports the same arguments as the [`attributes`][attributes] block.

### `histogram`

The `histogram` block generates an explicit bucket histogram metric.

| Name      | Type            | Description                                        | Default                  | Required |
| --------- | --------------- | -------------------------------------------------- | ------------------------ | -------- |
| `value`   | `string`        | OTTL expression that produces the recorded value.  |                          | yes      |
| `buckets` | `list(number)`  | Explicit bucket boundaries for the histogram.      | See below                | no       |
| `count`   | `string`        | OTTL expression that produces the recorded count.  | `""`                     | no       |

If you don't specify `buckets`, the connector uses the following default boundaries:
`[2, 4, 6, 8, 10, 50, 100, 200, 400, 800, 1000, 1400, 2000, 5000, 10000, 15000]`.

If you don't specify `count`, each matching record increments the count by one.

### `exponential_histogram`

The `exponential_histogram` block generates a base-2 exponential native histogram metric.

| Name       | Type     | Description                                        | Default | Required |
| ---------- | -------- | -------------------------------------------------- | ------- | -------- |
| `value`    | `string` | OTTL expression that produces the recorded value.  |         | yes      |
| `count`    | `string` | OTTL expression that produces the recorded count.  | `""`    | no       |
| `max_size` | `number` | Maximum number of buckets per positive or negative range. | `160`   | no       |

If you don't specify `count`, each matching record increments the count by one.

### `sum`

The `sum` block generates a sum metric.

| Name    | Type     | Description                                       | Default | Required |
| ------- | -------- | ------------------------------------------------- | ------- | -------- |
| `value` | `string` | OTTL expression that produces the summed value.   |         | yes      |

### `gauge`

The `gauge` block generates a gauge metric.

| Name    | Type     | Description                                       | Default | Required |
| ------- | -------- | ------------------------------------------------- | ------- | -------- |
| `value` | `string` | OTTL expression that produces the gauge value.    |         | yes      |

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block-metrics.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `debug_metrics`

{{< docs/shared lookup="reference/components/otelcol-debug-metrics-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

The following fields are exported and can be referenced by other components:

| Name    | Type               | Description                                                      |
| ------- | ------------------ | ---------------------------------------------------------------- |
| `input` | `otelcol.Consumer` | A value that other components can use to send telemetry data to. |

`input` accepts metrics, logs, traces, and profiles.
To generate metrics from profiles, define a `profiles` block and send profiles from an upstream component's `output.profiles` to this connector's `input`.
The connector generates metrics from the received telemetry according to the configured blocks and sends them to the components specified in `output.metrics`.

## Component health

`otelcol.connector.signaltometrics` is only reported as unhealthy if given an invalid configuration.

## Debug information

`otelcol.connector.signaltometrics` doesn't expose any component-specific debug information.

## Examples

### Generate a native histogram from log lines

The following example generates an exponential native histogram of log body lengths and exports it over OTLP.
The connector emits an OTLP exponential histogram, which an OTLP-compatible backend stores as a Prometheus native histogram, so the telemetry stays OTLP-native end to end.

The connector emits delta metrics on each incoming batch, so this example routes them through [`otelcol.processor.deltatocumulative`][deltatocumulative] and [`otelcol.processor.interval`][interval] to bound the number of data points produced per minute.
Refer to [Control the number of data points per minute](#control-the-number-of-data-points-per-minute) for the rationale.

```alloy
otelcol.connector.signaltometrics "default" {
  logs {
    name        = "log.body.length"
    description = "Distribution of log body lengths"
    exponential_histogram {
      value = "Len(body)"
    }
  }

  output {
    metrics = [otelcol.processor.deltatocumulative.default.input]
  }
}

otelcol.processor.deltatocumulative "default" {
  output {
    metrics = [otelcol.processor.interval.default.input]
  }
}

otelcol.processor.interval "default" {
  interval = "60s"

  output {
    metrics = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = "http://localhost:4318"
  }
}
```

### Generate metrics from spans

The following example generates a span duration histogram and a request counter grouped by HTTP method.
As with the previous example, the connector's delta metrics are routed through [`otelcol.processor.deltatocumulative`][deltatocumulative] and [`otelcol.processor.interval`][interval] to limit the number of data points produced per minute.

```alloy
otelcol.connector.signaltometrics "default" {
  spans {
    name        = "span.duration"
    description = "Span duration in milliseconds"
    unit        = "ms"
    histogram {
      value = "Milliseconds(end_time - start_time)"
    }
  }

  spans {
    name        = "http.server.request.count"
    description = "Number of HTTP server requests"
    attributes {
      key = "http.request.method"
    }
    sum {
      value = "1"
    }
  }

  output {
    metrics = [otelcol.processor.deltatocumulative.default.input]
  }
}

otelcol.processor.deltatocumulative "default" {
  output {
    metrics = [otelcol.processor.interval.default.input]
  }
}

otelcol.processor.interval "default" {
  interval = "60s"

  output {
    metrics = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = "http://localhost:4318"
  }
}
```

### Control the number of data points per minute

`otelcol.connector.signaltometrics` produces metrics whenever it receives a batch of telemetry, using delta temporality.
It has no flush interval of its own, so the rate at which it produces data points is governed by how often upstream components send it data, not by any scrape interval.
If you export these metrics directly, it can produce many data points per minute for each series, which increases cost on backends that price per data point, such as those contracted to one data point per minute, equivalent to a 60-second scrape interval.

To limit the rate, place an [`otelcol.processor.deltatocumulative`][deltatocumulative] and an [`otelcol.processor.interval`][interval] processor between the connector and the exporter, as shown in the previous examples:

* `deltatocumulative` converts the connector's delta metrics into cumulative temporality.
  This step is required because `interval` only aggregates cumulative metrics and passes delta metrics through unchanged.
* `interval` forwards the latest value of each series once per interval.
  Its default interval is `60s`, which emits one data point per series each minute.

Cumulative temporality is also what Prometheus-compatible backends store natively, so this pipeline suits writing native histograms to Grafana Cloud.

[OTTL]: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/main/pkg/ottl
[deltatocumulative]: ../otelcol.processor.deltatocumulative/
[interval]: ../otelcol.processor.interval/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.connector.signaltometrics` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)

`otelcol.connector.signaltometrics` has exports that can be consumed by the following components:

- Components that consume [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
