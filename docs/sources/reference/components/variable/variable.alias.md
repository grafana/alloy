---
canonical: https://grafana.com/docs/alloy/latest/reference/components/variable/variable.alias/
aliases:
  - ../variable.alias/ # /docs/alloy/latest/reference/components/variable.alias/
description: Learn about variable.alias
labels:
  stage: experimental
  products:
    - oss
title: variable.alias
---

# `variable.alias`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`variable.alias` declares a name for a single value, which other components set with [`variable.set`][variable.set].
It exports the value, so other components can use it as an argument.

Use `variable.alias` to refer to something by a name that is defined elsewhere.
For example, a pipeline that scrapes metrics can forward them to a `variable.alias`, and another pipeline decides where they go by setting it to a receiver.

{{< admonition type="note" >}}
Components that contribute to a variable must be able to reference it.
To contribute from inside a `declare` block or a module, export the variable from where you declare it, and pass it to the other block as an argument.
Refer to the [list example](../variable.list/#example) for how to do this.
{{< /admonition >}}

## Usage

```alloy
variable.alias "<LABEL>" {
}
```

## Arguments

You can use the following arguments with `variable.alias`:

| Name    | Type     | Description                                          | Default | Required |
|---------|----------|------------------------------------------------------|---------|----------|
| `const` | `bool`   | Prevent `variable.set` from setting the value.       | `false` | no       |
| `type`  | `string` | The type that the value must have.                   | `"any"` | no       |
| `value` | `any`    | The value to use until `variable.set` sets another.  | `null`  | no       |

If more than one `variable.set` sets the alias, the one with the highest `order` wins, and then the one with the highest component ID.
`variable.alias` logs a warning when this happens.
If none sets it, the alias has the value of `value`, or `null`.

The `type` argument accepts the following values:

| Value     | Accepts                                       |
|-----------|-----------------------------------------------|
| `any`     | Any value. This is the default.               |
| `string`  | Strings.                                      |
| `number`  | Numbers.                                      |
| `bool`    | Booleans.                                     |
| `array`   | Arrays.                                       |
| `object`  | Objects.                                      |
| `capsule` | Capsule values, such as the export of a component, for example `beyla.config.default.config`. |

If `const` is `true`, a `variable.set` that targets the alias fails.
Use it to give a fixed value a name.

## Exported fields

The following fields are exported and can be referenced by other components.

| Name    | Type      | Description                                              |
|---------|-----------|----------------------------------------------------------|
| `value` | ``any`` | The current value. |
| `ref`   | `capsule` | A reference that [`variable.set`][variable.set] uses to contribute to the variable. Pass the whole component, for example `variable.alias.<LABEL>`, to `variable`. |

## Component health

`variable.alias` is only reported as unhealthy if given an invalid configuration, or if the value already set doesn't match a new `type`.

## Debug information

`variable.alias` exposes the following debug information, which the UI shows on the page of the component:

* `kind`, `type`, and `const`: The settings of the variable.
* `initial_value`: The `value` argument, or `null` if it isn't set.
* `contribution`: One block for each value that a component contributed, in the order they apply. Each block has the `component` that contributed the value, its `order`, and the `value`.

The UI links each `component` to the page of that component, including components in other modules.
Secrets show as `(secret)`.
A `beyla.config` value shows as the Alloy settings it holds.

## Debug metrics

`variable.alias` doesn't expose any component-specific debug metrics.

## Example

The following example defines where metrics go in one place, and uses it in another:

```alloy
variable.alias "metrics_destination" {
  type = "capsule"
}

prometheus.remote_write "grafana_cloud" {
  endpoint {
    url = "https://prometheus.example.com/api/prom/push"
  }
}

variable.set "metrics_destination" {
  variable = variable.alias.metrics_destination
  value    = prometheus.remote_write.grafana_cloud.receiver
}

prometheus.scrape "app" {
  targets    = [{"__address__" = "localhost:8080"}]
  forward_to = [variable.alias.metrics_destination.value]
}
```
[variable.set]: ../variable.set/
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`variable.alias` can accept arguments from the following components:

- Components that export [Targets](../../../compatibility/#targets-exporters)
- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)
- Components that export [Prometheus `MetricsReceiver`](../../../compatibility/#prometheus-metricsreceiver-exporters)
- Components that export [Pyroscope `ProfilesReceiver`](../../../compatibility/#pyroscope-profilesreceiver-exporters)
- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)

`variable.alias` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)
- Components that consume [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-consumers)
- Components that consume [Prometheus `MetricsReceiver`](../../../compatibility/#prometheus-metricsreceiver-consumers)
- Components that consume [Pyroscope `ProfilesReceiver`](../../../compatibility/#pyroscope-profilesreceiver-consumers)
- Components that consume [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->