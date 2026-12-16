---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.netflow/
description: Learn about otelcol.receiver.netflow
labels:
  stage: experimental
  products:
    - oss
title: otelcol.receiver.netflow
---

# `otelcol.receiver.netflow`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

The NetFlow Receiver can listen for [NetFlow](https://en.wikipedia.org/wiki/NetFlow), [sFlow](https://en.wikipedia.org/wiki/SFlow), and [IPFIX](https://en.wikipedia.org/wiki/IP_Flow_Information_Export) data and convert it to OpenTelemetry logs.

{{< admonition type="note" >}}
`otelcol.receiver.netflow` is a wrapper over the upstream OpenTelemetry Collector [`netflow`][] receiver.
Bug reports or feature requests will be redirected to the upstream repository, if necessary.

[`netflow`]: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/{{< param "OTEL_VERSION" >}}/receiver/netflow
{{< /admonition >}}

You can specify multiple `otelcol.receiver.netflow` components by giving them different labels.

## Usage

```alloy
otelcol.receiver.netflow "<LABEL>" {
  output {
    logs    = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.receiver.netflow`:

| Name         | Type      | Description                                                                            | Default   | Required |
|--------------|-----------|----------------------------------------------------------------------------------------|-----------|----------|
| `scheme`     | `string`  | Scheme used to process incoming data. Can be `netflow` or `sflow`.                     | `netflow` | no       |
| `hostname`   | `string`  | The hostname or IP address to bind to.                                                 | `0.0.0.0` | no       |
| `port`       | `int`     | The port to bind to.                                                                   | `2055`    | no       |
| `sockets`    | `int`     | The number of sockets to use.                                                          | `1`       | no       |
| `workers`    | `int`     | The number of workers used to decode incoming flow messages.                           | `2`       | no       |
| `queue_size` | `int`     | The size of the incoming netflow packets queue. Uses `1000` if a smaller value is set. | `1000`    | no       |
| `send_raw`   | `boolean` | Whether to send raw flow messages instead of parsing them.                             | `false`   | no       |
    
## Blocks

You can use the following blocks with `otelcol.receiver.netflow`:

{{< docs/alloy-config >}}

| Block                            | Description                                                                | Required |
|----------------------------------|----------------------------------------------------------------------------|----------|
| [`output`][output]               | Configures where to send received telemetry data.                          | yes      |
| [`debug_metrics`][debug_metrics] | Configures the metrics that this component generates to monitor its state. | no       |

[debug_metrics]: #debug_metrics
[output]: #output

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block-logs.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `debug_metrics`

{{< docs/shared lookup="reference/components/otelcol-debug-metrics-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

`otelcol.receiver.netflow` doesn't export any fields.

## Component health

`otelcol.receiver.netflow` is only reported as unhealthy if given an invalid configuration.

## Debug information

`otelcol.receiver.netflow` doesn't expose any component-specific debug information.

## Debug metrics

`otelcol.receiver.netflow` doesn't expose any component-specific debug metrics.

## Example

This example receives log messages using the NetFlow protocol on TCP port 2055 and logs them.

```alloy
otelcol.receiver.netflow "default" {
    output {
        logs = [otelcol.exporter.debug.default.input]
    }
}

otelcol.exporter.debug "default" {}
```

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.receiver.netflow` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
