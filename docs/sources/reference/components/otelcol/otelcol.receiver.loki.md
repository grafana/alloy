---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.loki/
aliases:
  - ../otelcol.receiver.loki/ # /docs/alloy/latest/reference/otelcol.receiver.loki/
description: Learn about otelcol.receiver.loki
labels:
  stage: general-availability
  products:
    - oss
title: otelcol.receiver.loki
---

# `otelcol.receiver.loki`

`otelcol.receiver.loki` receives Loki log entries, converts them to the OpenTelemetry logs format, and forwards them to other `otelcol.*` components.

You can specify multiple `otelcol.receiver.loki` components by giving them different labels.

{{< admonition type="note" >}}
`otelcol.receiver.loki` is a custom component unrelated to any receivers from the upstream OpenTelemetry Collector.
{{< /admonition >}}

## Usage

```alloy
otelcol.receiver.loki "<LABEL>" {
  output {
    logs = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.receiver.loki`:

| Name                            | Type   | Description                                                                      | Default | Required |
| ------------------------------- | ------ | -------------------------------------------------------------------------------- | ------- | -------- |
| `labels_as_resource_attributes` | `bool` | Store each stream's labels as resource attributes instead of log attributes.     | `false` | no       |
| `log_file_attributes`           | `bool` | Add `log.file.path` and `log.file.name` attributes to entries with a `filename` label. | `true`  | no       |

Each entry's line becomes the log body, and its structured metadata becomes log attributes.

By default, labels become log attributes, listed in the `loki.attribute.labels` hint attribute.
When `labels_as_resource_attributes` is `true`, each stream becomes its own resource, and its labels become resource attributes, listed in the `loki.resource.labels` hint attribute.
Either way, `otelcol.exporter.loki` turns the hinted attributes back into labels.

To send Loki logs through OpenTelemetry processors and back to Loki unchanged, refer to [Process Loki logs with OpenTelemetry components][round-trip].

[round-trip]: #process-loki-logs-with-opentelemetry-components

## Blocks

You can use the following blocks with `otelcol.receiver.loki`:

{{< docs/alloy-config >}}

| Block              | Description                                        | Required |
|--------------------|----------------------------------------------------|----------|
| [`output`][output] | Configures where to send converted telemetry data. | yes      |

[output]: #output

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

The following fields are exported and can be referenced by other components:

| Name       | Type           | Description                                                 |
|------------|----------------|-------------------------------------------------------------|
| `receiver` | `LogsReceiver` | A value that other components can use to send Loki logs to. |

## Component health

`otelcol.receiver.loki` is only reported as unhealthy if given an invalid configuration.

## Debug information

`otelcol.receiver.loki` doesn't expose any component-specific debug information.

## Example

This example uses the `otelcol.receiver.loki` component as a bridge between the Loki and OpenTelemetry ecosystems.
The component exposes a receiver which the `loki.source.file` component uses to send Loki log entries to.
The logs are converted to the OTLP format before they're forwarded to the `otelcol.exporter.otlphttp` component to be sent to an OTLP-capable endpoint:

```alloy
loki.source.file "default" {
  targets = [
    {__path__ = "/tmp/foo.txt", "loki.format" = "logfmt"},
    {__path__ = "/tmp/bar.txt", "loki.format" = "json"},
  ]
  forward_to = [otelcol.receiver.loki.default.receiver]
}

otelcol.receiver.loki "default" {
  output {
    logs = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = sys.env("<OTLP_ENDPOINT>")
  }
}
```

### Process Loki logs with OpenTelemetry components

This example sends logs from `loki.source.file` through `otelcol.processor.transform` and back to `loki.write`.
The labels, lines, timestamps, and structured metadata that reach Loki are the same as without the processor, apart from the processor's change: the `team` attribute it adds becomes structured metadata.

```alloy
loki.source.file "default" {
  targets    = [{__path__ = "/var/log/app.log", job = "app"}]
  forward_to = [otelcol.receiver.loki.default.receiver]
}

otelcol.receiver.loki "default" {
  labels_as_resource_attributes = true
  log_file_attributes           = false

  output {
    logs = [otelcol.processor.transform.default.input]
  }
}

otelcol.processor.transform "default" {
  log_statements {
    context    = "log"
    statements = [`set(log.attributes["team"], "payments")`]
  }

  output {
    logs = [otelcol.exporter.loki.default.input]
  }
}

otelcol.exporter.loki "default" {
  structured_metadata = true

  default_labels_enabled {
    exporter = false
    job      = false
    instance = false
    level    = false
  }

  forward_to = [loki.write.default.receiver]
}

loki.write "default" {
  endpoint {
    url = "http://loki:3100/loki/api/v1/push"
  }
}
```

Label names with consecutive underscores, such as `a__b`, are shortened to `a_b` on the way back.

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.receiver.loki` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)

`otelcol.receiver.loki` has exports that can be consumed by the following components:

- Components that consume [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
