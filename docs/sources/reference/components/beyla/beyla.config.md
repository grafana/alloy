---
canonical: https://grafana.com/docs/alloy/latest/reference/components/beyla/beyla.config/
aliases:
  - ../beyla.config/ # /docs/alloy/latest/reference/components/beyla.config/
description: Learn about beyla.config
labels:
  stage: experimental
  products:
    - oss
title: beyla.config
---

# `beyla.config`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`beyla.config` defines a piece of Beyla configuration and exports it for use by [`beyla.ebpf`][beyla.ebpf].
It doesn't run Beyla.

Only one Beyla process can run on a host, so you can only have one `beyla.ebpf` component.
Use `beyla.config` to split the configuration of that component into several parts, for example one for each team or each service, and pass them to its [`configs`][configs] argument.
`beyla.ebpf` merges the configurations into a single configuration for the one Beyla process.

You can specify multiple `beyla.config` components by giving them different labels.

## Usage

```alloy
beyla.config "<LABEL>" {

}
```

## Arguments

You can use the following arguments with `beyla.config`:

| Name               | Type     | Description                                                    | Default | Required |
|--------------------|----------|----------------------------------------------------------------|---------|----------|
| `enforce_sys_caps` | `bool`   | Enforce system capabilities required for eBPF instrumentation. | `false` | no       |
| `log_level`        | `string` | Log level for Beyla.                                           |         | no       |
| `trace_printer`    | `string` | Format for printing trace information.                         |         | no       |

`log_level` sets the log level of Beyla, and the other arguments work as they do in [`beyla.ebpf`][beyla.ebpf].
Unlike `beyla.ebpf`, `beyla.config` doesn't set a default value for `trace_printer`, so it doesn't override a value that another configuration sets.
`beyla.config` doesn't support the `output` block, the `configs` argument, or the deprecated `debug`, `executable_name`, and `open_port` arguments.

## Blocks

`beyla.config` supports the same blocks as [`beyla.ebpf`][beyla.ebpf], except for the following:

* `output`: Configure `output` on `beyla.ebpf`.
* The deprecated `discovery` > `services`, `discovery` > `exclude_services`, and `discovery` > `default_exclude_services` blocks.
* The deprecated `metrics` > `network` > `enable` argument, the `jvm_runtime_metrics` > `enabled` argument, and the `name_resolver` > `ecs` > `refresh_interval` argument.

Refer to the [blocks][beyla.ebpf blocks] of `beyla.ebpf` for the description of each block.

## Exported fields

The following fields are exported and can be referenced by other components.

| Name     | Type                   | Description                                         |
|----------|------------------------|-----------------------------------------------------|
| `config` | `beyla.config` capsule | The configuration to pass to `beyla.ebpf`. |

## Component health

`beyla.config` is only reported as unhealthy if given an invalid configuration.

A configuration is validated on its own, but rules that depend on other parts of the configuration, such as requiring a `discovery` block when you enable application metrics, are only checked after `beyla.ebpf` merges all configurations.

## Debug information

`beyla.config` doesn't expose any component-specific debug information.

## Debug metrics

`beyla.config` doesn't expose any component-specific debug metrics.

## Example

The following example instruments two services from separate `beyla.config` components, and sets the log level for all of them:

```alloy
beyla.config "payments" {
  log_level = "debug"

  discovery {
    instrument {
      name       = "payments"
      open_ports = "8080"
    }
  }
}

beyla.config "checkout" {
  discovery {
    instrument {
      name       = "checkout"
      open_ports = "9090"
    }
  }
}

beyla.ebpf "default" {
  configs = [
    beyla.config.payments.config,
    beyla.config.checkout.config,
  ]

  // The settings in beyla.ebpf are merged last and take precedence.
  log_level = "info"

  output {
    traces = [otelcol.exporter.otlp.default.input]
  }
}
```

In this example, both services are instrumented and the log level is `info`.

[beyla.ebpf]: ../beyla.ebpf/
[configs]: ../beyla.ebpf/#merging-configurations
[beyla.ebpf blocks]: ../beyla.ebpf/#blocks
