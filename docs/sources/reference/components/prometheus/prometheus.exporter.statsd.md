---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.exporter.statsd/
aliases:
  - ../prometheus.exporter.statsd/ # /docs/alloy/latest/reference/components/prometheus.exporter.statsd/
description: Learn about prometheus.exporter.statsd
labels:
  stage: general-availability
  products:
    - oss
review_date: 2026-11-27
title: prometheus.exporter.statsd
---

# `prometheus.exporter.statsd`

The `prometheus.exporter.statsd` component embeds the [`statsd_exporter`][statsd_exporter] to collect StatsD metrics and expose them as Prometheus metrics.

You can specify multiple `prometheus.exporter.statsd` components by giving them different labels.

[statsd_exporter]: https://github.com/prometheus/statsd_exporter

## Usage

```alloy
prometheus.exporter.statsd "<LABEL>" {
}
```

## Arguments

You can use the following arguments with `prometheus.exporter.statsd`:

| Name                    | Type       | Description                                                                                                                                     | Default   | Required |
| ----------------------- | ---------- | ----------------------------------------------------------------------------------------------------------------------------------------------- | --------- | -------- |
| `cache_size`            | `int`      | Maximum number of entries in the metric mapping cache. Set to `0` to disable the cache.                                                         | `1000`    | no       |
| `cache_type`            | `string`   | Replacement policy for the metric mapping cache. Must be `lru` or `random`.                                                                     | `"lru"`   | no       |
| `event_flush_interval`  | `duration` | Maximum time between event queue flushes.                                                                                                       | `"200ms"` | no       |
| `event_flush_threshold` | `int`      | Number of events to hold in queue before flushing.                                                                                              | `1000`    | no       |
| `event_queue_size`      | `int`      | Size of internal queue for processing events.                                                                                                   | `10000`   | no       |
| `listen_tcp`            | `string`   | The TCP address on which to receive StatsD metric lines. Use `""` to disable it.                                                                | `":9125"` | no       |
| `listen_udp`            | `string`   | The UDP address on which to receive StatsD metric lines. Use `""` to disable it.                                                                | `":9125"` | no       |
| `listen_unixgram`       | `string`   | The path of a Unix datagram socket on which to receive StatsD metric lines. Use `""` to disable it.                                             |           | no       |
| `mapping_config_path`   | `string`   | The path to a YAML mapping file used to translate specific dot-separated StatsD metrics into labeled Prometheus metrics.                        |           | no       |
| `parse_dogstatsd_tags`  | `bool`     | Parse DogStatsD-style tags.                                                                                                                     | `true`    | no       |
| `parse_influxdb_tags`   | `bool`     | Parse InfluxDB-style tags.                                                                                                                      | `true`    | no       |
| `parse_librato_tags`    | `bool`     | Parse Librato-style tags.                                                                                                                       | `true`    | no       |
| `parse_signalfx_tags`   | `bool`     | Parse SignalFx-style tags.                                                                                                                      | `true`    | no       |
| `read_buffer`           | `int`      | Size, in bytes, of the operating system receive buffer for the UDP and Unix datagram listeners. Set to `0` to use the operating system default. |           | no       |
| `relay_addr`            | `string`   | The UDP address, in `host:port` format, to forward each received StatsD line to.                                                                |           | no       |
| `relay_packet_length`   | `int`      | Maximum relay output packet length to avoid fragmentation.                                                                                      | `1400`    | no       |
| `unix_socket_mode`      | `string`   | The permission mode of the `listen_unixgram` socket file.                                                                                       | `"755"`   | no       |

Set at least one of `listen_udp`, `listen_tcp`, or `listen_unixgram`.
If all three are `""`, the component fails with an invalid configuration error.

Refer to [Metric Mapping and Configuration][statsd-mapping] in the `statsd_exporter` documentation for the mapping file format.
The component reads the file at `mapping_config_path` when the component starts or its arguments change.
A configuration reload doesn't reread the file if the arguments are unchanged.

Set the kernel parameter `net.core.rmem_max` to a value greater than `read_buffer`.

The component sets the `instance` label on its exported targets to the component ID, for example, `prometheus.exporter.statsd.example`.

[statsd-mapping]: https://github.com/prometheus/statsd_exporter#metric-mapping-and-configuration

## Blocks

The `prometheus.exporter.statsd` component doesn't support any blocks. You can configure this component with arguments.

## Exported fields

{{< docs/shared lookup="reference/components/exporter-component-exports.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Component health

`prometheus.exporter.statsd` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`prometheus.exporter.statsd` doesn't expose any component-specific debug information.

## Debug metrics

`prometheus.exporter.statsd` doesn't expose any component-specific debug metrics.

## Example

The following example uses a [`prometheus.scrape` component][scrape] to collect metrics from `prometheus.exporter.statsd`:

```alloy
prometheus.exporter.statsd "example" {
  listen_udp            = ""
  listen_tcp            = ":9125"
  listen_unixgram       = ""
  unix_socket_mode      = "755"
  mapping_config_path   = "mapTest.yaml"
  read_buffer           = 1
  cache_size            = 1000
  cache_type            = "lru"
  event_queue_size      = 10000
  event_flush_threshold = 1000
  event_flush_interval  = "200ms"
  parse_dogstatsd_tags  = true
  parse_influxdb_tags   = true
  parse_librato_tags    = true
  parse_signalfx_tags   = true
}

// Configure a prometheus.scrape component to collect statsd metrics.
prometheus.scrape "demo" {
  targets    = prometheus.exporter.statsd.example.targets
  forward_to = [prometheus.remote_write.demo.receiver]
}

prometheus.remote_write "demo" {
  endpoint {
    url = "<PROMETHEUS_REMOTE_WRITE_URL>"

    basic_auth {
      username = "<USERNAME>"
      password = "<PASSWORD>"
    }
  }
}
```

Replace the following:

- _`<PROMETHEUS_REMOTE_WRITE_URL>`_: The URL of the Prometheus `remote_write` compatible server to send metrics to.
- _`<USERNAME>`_: The username to use for authentication to the `remote_write` API.
- _`<PASSWORD>`_: The password to use for authentication to the `remote_write` API.

[scrape]: ../prometheus.scrape/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.exporter.statsd` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
