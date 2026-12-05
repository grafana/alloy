---
canonical: https://grafana.com/docs/alloy/latest/shared/reference/components/output-block-with-profiles/
description: Shared content, output block with profiles
headless: true
---

The `output` block configures a set of components to forward resulting telemetry data to.

The following arguments are supported:

| Name       | Type                     | Description                                           | Default | Required |
| ---------- | ------------------------ | ----------------------------------------------------- | ------- | -------- |
| `logs`     | `list(otelcol.Consumer)` | List of consumers to send logs to.                    | `[]`    | no       |
| `metrics`  | `list(otelcol.Consumer)` | List of consumers to send metrics to.                 | `[]`    | no       |
| `profiles` | `list(otelcol.Consumer)` | (Experimental) List of consumers to send profiles to. | `[]`    | no       |
| `traces`   | `list(otelcol.Consumer)` | List of consumers to send traces to.                  | `[]`    | no       |

You must specify the `output` block, but all its arguments are optional.
By default, telemetry data is dropped.
To send telemetry data to other components, configure the arguments for the signals you want to forward.

The `profiles` argument is an [experimental][] feature.
To use it, set the `stability.level` [flag][] to `experimental` and set `profiles` to consumers that accept profiles.

[experimental]: https://grafana.com/docs/release-life-cycle/
[flag]: https://grafana.com/docs/alloy/<ALLOY_VERSION>/reference/cli/run/
