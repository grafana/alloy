---
canonical: https://grafana.com/docs/alloy/latest/reference/components/variable/variable.append/
aliases:
  - ../variable.append/ # /docs/alloy/latest/reference/components/variable.append/
description: Learn about variable.append
labels:
  stage: experimental
  products:
    - oss
title: variable.append
---

# `variable.append`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`variable.append` adds a value to a [`variable.list`][variable.list].

{{< admonition type="note" >}}
Components that contribute to a variable must be able to reference it.
To contribute from inside a `declare` block or a module, export the variable from where you declare it, and pass it to the other block as an argument.
Refer to the [list example](../variable.list/#example) for how to do this.
{{< /admonition >}}

## Usage

```alloy
variable.append "<LABEL>" {
  variable = variable.list.<VARIABLE_LABEL>
  value    = <VALUE>
}
```

## Arguments

You can use the following arguments with `variable.append`:

| Name       | Type      | Description                                     | Default | Required |
|------------|-----------|-------------------------------------------------|---------|----------|
| `value`    | `any`     | The value to add to the list.                                         |         | yes      |
| `variable` | `capsule` | The `variable.list` to change.                |         | yes      |
| `order`    | `int`     | Values with a lower order come first. Values with the same order are sorted by component ID. | `0`     | no       |

`variable` takes the whole component, for example `variable.list.<VARIABLE_LABEL>`.
`variable.append` fails if `variable` is a `variable.alias`, if the variable is `const`, or if `value` doesn't match the `type` of the variable.

When a `variable.append` is removed from the configuration, for example because its pipeline is disabled, what it contributed is taken back.

## Exported fields

`variable.append` doesn't export any fields.

## Component health

`variable.append` is reported as unhealthy if the variable rejects the value.
It keeps the last value that the variable accepted.

## Debug information

`variable.append` doesn't expose any component-specific debug information.

## Debug metrics

`variable.append` doesn't expose any component-specific debug metrics.

## Example

```alloy
variable.list "names" {
  type = "string"
}

variable.append "first" {
  variable = variable.list.names
  value    = "first"
}

variable.append "last" {
  variable = variable.list.names
  value    = "last"
  order    = 10
}
```

`variable.list.names.value` is `["first", "last"]`.
[variable.list]: ../variable.list/
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`variable.append` can accept arguments from the following components:

- Components that export [Targets](../../../compatibility/#targets-exporters)
- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)
- Components that export [Prometheus `MetricsReceiver`](../../../compatibility/#prometheus-metricsreceiver-exporters)
- Components that export [Pyroscope `ProfilesReceiver`](../../../compatibility/#pyroscope-profilesreceiver-exporters)
- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->