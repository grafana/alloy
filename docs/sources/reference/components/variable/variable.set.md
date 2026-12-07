---
canonical: https://grafana.com/docs/alloy/latest/reference/components/variable/variable.set/
aliases:
  - ../variable.set/ # /docs/alloy/latest/reference/components/variable.set/
description: Learn about variable.set
labels:
  stage: experimental
  products:
    - oss
title: variable.set
---

# `variable.set`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`variable.set` sets the value of a [`variable.alias`][variable.alias].

{{< admonition type="note" >}}
Components that contribute to a variable must be able to reference it.
To contribute from inside a `declare` block or a module, export the variable from where you declare it, and pass it to the other block as an argument.
Refer to the [list example](../variable.list/#example) for how to do this.
{{< /admonition >}}

## Usage

```alloy
variable.set "<LABEL>" {
  variable = variable.alias.<VARIABLE_LABEL>
  value    = <VALUE>
}
```

## Arguments

You can use the following arguments with `variable.set`:

| Name       | Type      | Description                                     | Default | Required |
|------------|-----------|-------------------------------------------------|---------|----------|
| `value`    | `any`     | The value to set.                                         |         | yes      |
| `variable` | `capsule` | The `variable.alias` to change.                |         | yes      |
| `order`    | `int`     | If more than one sets the alias, the highest order wins, then the highest component ID. | `0`     | no       |

`variable` takes the whole component, for example `variable.alias.<VARIABLE_LABEL>`.
`variable.set` fails if `variable` is a `variable.list`, if the variable is `const`, or if `value` doesn't match the `type` of the variable.

When a `variable.set` is removed from the configuration, for example because its pipeline is disabled, what it contributed is taken back.

## Exported fields

`variable.set` doesn't export any fields.

## Component health

`variable.set` is reported as unhealthy if the variable rejects the value.
It keeps the last value that the variable accepted.

## Debug information

`variable.set` doesn't expose any component-specific debug information.

## Debug metrics

`variable.set` doesn't expose any component-specific debug metrics.

## Example

```alloy
variable.alias "region" {
  type = "string"
}

variable.set "region" {
  variable = variable.alias.region
  value    = "eu-west-1"
}
```

`variable.alias.region.value` is `"eu-west-1"`.
[variable.alias]: ../variable.alias/
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`variable.set` can accept arguments from the following components:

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