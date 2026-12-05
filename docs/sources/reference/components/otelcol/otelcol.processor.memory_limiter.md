---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.processor.memory_limiter/
aliases:
  - ../otelcol.processor.memory_limiter/ # /docs/alloy/latest/reference/otelcol.processor.memory_limiter/
description: Learn about otelcol.processor.memory_limiter
labels:
  stage: general-availability
  products:
    - oss
title: otelcol.processor.memory_limiter
---

# `otelcol.processor.memory_limiter`

`otelcol.processor.memory_limiter` is used to prevent out of memory situations on a telemetry pipeline by performing periodic checks of memory usage.
If usage exceeds the defined limits, data is dropped and garbage collections are triggered to reduce it.

The `memory_limiter` component uses both soft and hard limits, where the hard limit is always equal or larger than the soft limit.
When memory usage goes above the soft limit, the processor component drops data and returns errors to the preceding components in the pipeline.
When usage exceeds the hard limit, the processor forces a garbage collection to try and free memory.
When usage is below the soft limit, no data is dropped and no forced garbage collection is performed.

Grafana recommends that you connect `otelcol.processor.memory_limiter` directly to your receivers, before any other processor.
Each receiver can then retry the refused data and apply backpressure to its data sources, which minimizes the data dropped when memory usage exceeds the soft limit.

{{< admonition type="note" >}}
`otelcol.processor.memory_limiter` is a wrapper over the upstream OpenTelemetry Collector [`memorylimiter`][] processor.
Bug reports or feature requests will be redirected to the upstream repository, if necessary.

[`memorylimiter`]: https://github.com/open-telemetry/opentelemetry-collector/tree/{{< param "OTEL_VERSION" >}}/processor/memorylimiterprocessor
{{< /admonition >}}

You can specify multiple `otelcol.processor.memory_limiter` components by giving them different labels.

## Usage

```alloy
otelcol.processor.memory_limiter "<LABEL>" {
  check_interval = "1s"

  limit = "50MiB" // alternatively, set `limit_percentage` and `spike_limit_percentage`

  output {
    metrics = [...]
    logs    = [...]
    traces  = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.processor.memory_limiter`:

| Name                                | Type       | Description                                                                            | Default        | Required |
|-------------------------------------|------------|----------------------------------------------------------------------------------------|----------------|----------|
| `check_interval`                    | `duration` | How often to check memory usage.                                                       |                | yes      |
| `limit_percentage`                  | `int`      | Maximum amount of total available memory targeted to be allocated by the process heap. | `0`            | no       |
| `limit`                             | `string`   | Maximum amount of memory targeted to be allocated by the process heap.                 | `"0MiB"`       | no       |
| `max_gc_interval_when_hard_limited` | `duration` | Ceiling for the interval between forced garbage collections while over the hard limit.  | `"30s"`        | no       |
| `max_gc_interval_when_soft_limited` | `duration` | Ceiling for the interval between forced garbage collections while over the soft limit.  | `"30s"`        | no       |
| `min_gc_interval_when_hard_limited` | `duration` | Floor for the interval between forced garbage collections while over the hard limit.    | `"0s"`         | no       |
| `min_gc_interval_when_soft_limited` | `duration` | Floor for the interval between forced garbage collections while over the soft limit.    | `"10s"`        | no       |
| `spike_limit_percentage`            | `int`      | Maximum spike expected between the measurements of memory usage.                       | `0`            | no       |
| `spike_limit`                       | `string`   | Maximum spike expected between the measurements of memory usage.                       | 20% of `limit` | no       |

The arguments must define either `limit` or the `limit_percentage, spike_limit_percentage` pair, but not both.

The configuration options `limit` and `limit_percentage` define the hard limits.
The soft limits are then calculated as the hard limit minus the `spike_limit` or `spike_limit_percentage` values respectively.
The recommended value for spike limits is about 20% of the corresponding hard limit.

The recommended `check_interval` value is 1 second.
If the traffic through the component is spiky in nature, it's recommended to either decrease the interval or increase the spike limit to avoid going over the hard limit.

The `limit` and `spike_limit` values are rounded down to a whole number of MiB, which is the granularity the processor works at.
A value of `"1536KiB"` is therefore treated as `"1MiB"`, and any value below 1 MiB rounds down to zero and is rejected.

Forcing a garbage collection is CPU-heavy, so the processor spaces them out.
While over a limit, it forces one no more often than the matching `min_gc_interval_when_*_limited`.
When a forced collection fails to reclaim anything, which happens when the memory is held by live references such as a backed-up exporter queue, the interval doubles up to the matching `max_gc_interval_when_*_limited` and resets as soon as a collection is effective again.
Set a `max_gc_interval_when_*_limited` to `"0s"` to turn off that doubling and hold the interval at the floor.

`min_gc_interval_when_soft_limited` must be greater than or equal to `min_gc_interval_when_hard_limited`, and the same ordering applies to the two ceilings.
A ceiling, when set, must also be greater than or equal to the floor on the same path.

## Blocks

You can use the following blocks with `otelcol.processor.memory_limiter`:

{{< docs/alloy-config >}}

| Block                            | Description                                                                | Required |
|----------------------------------|----------------------------------------------------------------------------|----------|
| [`output`][output]               | Configures where to send received telemetry data.                          | yes      |
| [`debug_metrics`][debug_metrics] | Configures the metrics that this component generates to monitor its state. | no       |

[output]: #output
[debug_metrics]: #debug_metrics

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block-with-profiles.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `debug_metrics`

{{< docs/shared lookup="reference/components/otelcol-debug-metrics-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

The following fields are exported and can be referenced by other components:

| Name    | Type               | Description                                                      |
|---------|--------------------|------------------------------------------------------------------|
| `input` | `otelcol.Consumer` | A value that other components can use to send telemetry data to. |

`input` accepts metrics, logs, and traces.
To receive profiles, set the `stability.level` flag to `experimental` and configure `output.profiles` with at least one downstream consumer.

## Component health

`otelcol.processor.memory_limiter` is only reported as unhealthy if given an invalid configuration.

## Debug information

`otelcol.processor.memory_limiter` doesn't expose any component-specific debug information.

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.processor.memory_limiter` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)

`otelcol.processor.memory_limiter` has exports that can be consumed by the following components:

- Components that consume [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->