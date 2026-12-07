---
canonical: https://grafana.com/docs/alloy/latest/reference/components/variable/variable.list/
aliases:
  - ../variable.list/ # /docs/alloy/latest/reference/components/variable.list/
description: Learn about variable.list
labels:
  stage: experimental
  products:
    - oss
title: variable.list
---

# `variable.list`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`variable.list` declares a list that other components add values to with [`variable.append`][variable.append].
It exports the list, so other components can use it as an argument.

Use `variable.list` to collect values from parts of a configuration that can't reference each other.
For example, several pipelines can each define a `beyla.config` and add it to a list, and one pipeline can pass the list to the [`configs`][configs] argument of `beyla.ebpf`.
When a pipeline is removed, its values leave the list.

{{< admonition type="note" >}}
Components that contribute to a variable must be able to reference it.
To contribute from inside a `declare` block or a module, export the variable from where you declare it, and pass it to the other block as an argument.
Refer to the [list example](../variable.list/#example) for how to do this.
{{< /admonition >}}

## Usage

```alloy
variable.list "<LABEL>" {
}
```

## Arguments

You can use the following arguments with `variable.list`:

| Name    | Type        | Description                                              | Default | Required |
|---------|-------------|----------------------------------------------------------|---------|----------|
| `const` | `bool`      | Prevent `variable.append` from adding to the list.       | `false` | no       |
| `type`  | `string`    | The type that every value in the list must have.         | `"any"` | no       |
| `value` | `list(any)` | The values the list starts with.                         | `[]`    | no       |

The values from `value` come first, followed by the values from `variable.append`.
`variable.append` orders its values by its `order` argument, and then by the ID of the component, so the list doesn't depend on the order in which components are evaluated.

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

If `const` is `true`, a `variable.append` that targets the list fails.
Use it to make a list that components can read but not change.

## Exported fields

The following fields are exported and can be referenced by other components.

| Name    | Type      | Description                                              |
|---------|-----------|----------------------------------------------------------|
| `value` | ``list(any)`` | The values in the list. |
| `ref`   | `capsule` | A reference that [`variable.append`][variable.append] uses to contribute to the variable. Pass the whole component, for example `variable.list.<LABEL>`, to `variable`. |

## Component health

`variable.list` is only reported as unhealthy if given an invalid configuration, or if the values already added don't match a new `type`.

## Debug information

`variable.list` exposes the following debug information, which the UI shows on the page of the component:

* `kind`, `type`, and `const`: The settings of the variable.
* `initial_value`: The `value` argument, or `null` if it isn't set.
* `contribution`: One block for each value that a component contributed, in the order they apply. Each block has the `component` that contributed the value, its `order`, and the `value`.

The UI links each `component` to the page of that component, including components in other modules.
Secrets show as `(secret)`.
A `beyla.config` value shows as the Alloy settings it holds.

## Debug metrics

`variable.list` doesn't expose any component-specific debug metrics.

## Example

The following example collects two Beyla configurations and passes them to `beyla.ebpf`:

```alloy
variable.list "beyla_configs" {
  type = "capsule"
}

beyla.config "payments" {
  discovery {
    instrument {
      name       = "payments"
      open_ports = "8080"
    }
  }
}

variable.append "payments" {
  variable = variable.list.beyla_configs
  value    = beyla.config.payments.config
}

beyla.ebpf "default" {
  configs = variable.list.beyla_configs.value

  output {
    traces = [otelcol.exporter.otlp.default.input]
  }
}
```

The following example shares a list between `declare` blocks.
One block declares the list and exports it, and other blocks append to it:

```alloy
declare "registry" {
  variable.list "configs" {}

  export "configs" {
    value = variable.list.configs
  }
}

declare "pipeline" {
  argument "configs" {}

  variable.append "item" {
    variable = argument.configs.value
    value    = "<VALUE>"
  }
}

registry "main" {}

pipeline "one" {
  configs = registry.main.configs
}

pipeline "two" {
  configs = registry.main.configs
}
```

[variable.append]: ../variable.append/
[configs]: ../../beyla/beyla.ebpf/#merging-configurations
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`variable.list` has exports that can be consumed by the following components:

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