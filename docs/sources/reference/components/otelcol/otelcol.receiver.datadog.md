---
canonical: https://grafana.com/docs/alloy/latest/reference/components/otelcol/otelcol.receiver.datadog/
aliases:
  - ../otelcol.receiver.datadog/ # /docs/alloy/latest/reference/otelcol.receiver.datadog/
description: Learn about otelcol.receiver.datadog
labels:
  stage: experimental
  products:
    - oss
title: otelcol.receiver.datadog
---

# `otelcol.receiver.datadog`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

`otelcol.receiver.datadog` accepts Datadog metrics and traces over the network and forwards it to other `otelcol.*` components.

You can specify multiple `otelcol.receiver.datadog` components by giving them different labels.

{{< admonition type="note" >}}
`otelcol.receiver.datadog` is a wrapper over the upstream OpenTelemetry Collector [`datadog`][] receiver.
Bug reports or feature requests will be redirected to the upstream repository, if necessary.

[`datadog`]: https://github.com/open-telemetry/opentelemetry-collector-contrib/tree/{{< param "OTEL_VERSION" >}}/receiver/datadogreceiver
{{< /admonition >}}

## Usage

```alloy
otelcol.receiver.datadog "<LABEL>" {
  output {
    metrics = [...]
    traces  = [...]
  }
}
```

## Arguments

You can use the following arguments with `otelcol.receiver.datadog`:

| Name                           | Type                       | Description                                                                                                                     | Default                                                    | Required |
|--------------------------------|----------------------------|---------------------------------------------------------------------------------------------------------------------------------|------------------------------------------------------------|----------|
| `auth`                         | `capsule(otelcol.Handler)` | Handler from an `otelcol.auth` component to use for authenticating requests.                                                    |                                                            | no       |
| `compression_algorithms`       | `list(string)`             | A list of compression algorithms the server can accept.                                                                         | `["", "gzip", "zstd", "zlib", "snappy", "deflate", "lz4"]` | no       |
| `decode_json_message`          | `bool`                     | Parse a log record whose message is itself a JSON object and lift its fields into the log record.                               | `true`                                                     | no       |
| `endpoint`                     | `string`                   | `host:port` to listen for traffic on.                                                                                           | `"localhost:8126"`                                         | no       |
| `idle_series_cleanup_interval` | `duration`                 | How frequently to check for stale series.                                                                                       | `"5m"`                                                     | no       |
| `idle_series_timeout`          | `duration`                 | Duration after which a series is considered stale and evicted. `0` disables eviction.                                           | `"0s"`                                                     | no       |
| `idle_timeout`                 | `duration`                 | Maximum idle time before closing a keep-alive connection.                                                                       | `"1m"`                                                     | no       |
| `include_metadata`             | `bool`                     | Propagate incoming connection metadata to downstream consumers.                                                                 | `false`                                                    | no       |
| `keep_alives_enabled`          | `boolean`                  | Deprecated. HTTP keep-alives are always on. If you set this argument to `false`, {{< param "PRODUCT_NAME" >}} returns an error. | `true`                                                     | no       |
| `max_request_body_size`        | `string`                   | Maximum request body size the server allows.                                                                                    | `"20MiB"`                                                  | no       |
| `read_header_timeout`          | `duration`                 | Maximum time allowed to read request headers.                                                                                   | `"1m"`                                                     | no       |
| `read_timeout`                 | `duration`                 | Maximum time allowed to read an HTTP request, including the body.                                                               | `"1m"`                                                     | no       |
| `trace_id_cache_size`          | `int`                      | Cache size for mapping 64-bit to 128-bit trace IDs.                                                                             | `0`                                                        | no       |
| `write_timeout`                | `duration`                 | Maximum time allowed to write an HTTP response.                                                                                 | `"30s"`                                                    | no       |



By default, `otelcol.receiver.datadog` listens for HTTP connections on `localhost`.
To expose the HTTP server to other machines on your network, configure `endpoint` with the IP address to listen on, or `0.0.0.0:8126` to listen on all network interfaces.

## Blocks

You can use the following blocks with `otelcol.receiver.datadog`:

{{< docs/alloy-config >}}

| Block                                       | Description                                                                | Required |
| ------------------------------------------- | -------------------------------------------------------------------------- | -------- |
| [`output`][output]                          | Configures where to send received telemetry data.                          | yes      |
| [`keepalive`][keepalive]                    | Configures keepalive settings for the HTTP server.                        | no       |
| [`cors`][cors]                              | Configures CORS for the HTTP server.                                       | no       |
| [`debug_metrics`][debug_metrics]            | Configures the metrics that this component generates to monitor its state. | no       |
| [`intake`][intake]                          | Configures the `/intake` endpoint behavior.                                | no       |
| `intake` > [`proxy`][proxy]                 | Configures the proxy for the `/intake` endpoint.                           | no       |
| `intake` > `proxy` > [`api`][api]           | Configures the Datadog API connection for the intake proxy.                | conditional |
| [`tls`][tls]                                | Configures TLS for the HTTP server.                                        | no       |
| `tls` > [`tpm`][tpm]                        | Configures TPM settings for the TLS `key_file`.                            | no       |

[tls]: #tls
[tpm]: #tpm
[keepalive]: #keepalive
[cors]: #cors
[debug_metrics]: #debug_metrics
[intake]: #intake
[proxy]: #proxy
[api]: #api
[output]: #output

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

{{< docs/shared lookup="reference/components/output-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `keepalive`

The `keepalive` block configures HTTP keep-alive settings for the HTTP server.

{{< docs/shared lookup="reference/components/otelcol-keepalive-server-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `cors`

The `cors` block configures CORS settings for an HTTP server.

The following arguments are supported:

| Name              | Type           | Description                                                     | Default                | Required |
|-------------------|----------------|-----------------------------------------------------------------|------------------------|----------|
| `allowed_origins` | `list(string)` | Allowed values for the `Origin` header.                         | `[]`                   | no       |
| `allowed_headers` | `list(string)` | Accepted headers from CORS requests.                            | `["X-Requested-With"]` | no       |
| `exposed_headers` | `list(string)` | Configures the `Access-Control-Expose-Headers` response header. | `[]`                   | no       |
| `max_age`         | `number`       | Configures the `Access-Control-Max-Age` response header.        | `0`                    | no       |

The `allowed_headers` argument specifies which headers are acceptable from a CORS request.
The following headers are always implicitly allowed:

* `Accept`
* `Accept-Language`
* `Content-Type`
* `Content-Language`

If `allowed_headers` includes `"*"`, all headers are permitted.

### `intake`

The `intake` block configures how the `/intake` endpoint behaves.
The Datadog Agent uses this endpoint to submit host tags and other metadata.

The following arguments are supported:

| Name       | Type     | Description                                             | Default | Required |
|------------|----------|---------------------------------------------------------|---------|----------|
| `behavior` | `string` | How the `/intake` endpoint behaves: `"disable"` or `"proxy"`. | | yes |

Set `behavior` to `"proxy"` to forward `/intake` requests to Datadog's API.
Proxying requires a nested `proxy { api { ... } }` block with a Datadog API key.
When set to `"disable"`, the endpoint returns an error for any incoming request.

### `proxy`

The `proxy` block configures how the `/intake` proxy operates.
It's only used when `behavior` is set to `"proxy"`.
If `behavior` isn't `"proxy"`, this block is ignored.

This block has no arguments and is configured with the nested [`api`](#api) block.

### `api`

The `api` block configures the Datadog API connection used by the intake proxy.

The following arguments are supported:

| Name                  | Type       | Description                                      | Default            | Required |
|-----------------------|------------|--------------------------------------------------|--------------------|----------|
| `key`                 | `secret`   | Datadog API key.                                 |                    | yes      |
| `site`                | `string`   | Datadog site to send data to.                    | `"datadoghq.com"`  | no       |
| `fail_on_invalid_key` | `bool`     | Exit on startup if the API key is invalid.       | `false`            | no       |

### `debug_metrics`

{{< docs/shared lookup="reference/components/otelcol-debug-metrics-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tls`

The `tls` block configures TLS settings used for a server.
If the `tls` block isn't provided, TLS won't be used for connections to the server.

{{< docs/shared lookup="reference/components/otelcol-tls-server-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tpm`

The `tpm` block configures retrieving the TLS `key_file` from a trusted device.

{{< docs/shared lookup="reference/components/otelcol-tls-tpm-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

`otelcol.receiver.datadog` doesn't export any fields.

## Component health

`otelcol.receiver.datadog` is only reported as unhealthy if given an invalid configuration.

## Debug information

`otelcol.receiver.datadog` doesn't expose any component-specific debug information.

## Example

This example forwards received telemetry through a batch processor before finally sending it to an OTLP-capable endpoint:

```alloy
otelcol.receiver.datadog "default" {
  output {
    metrics = [otelcol.processor.batch.default.input]
    traces  = [otelcol.processor.batch.default.input]
  }
}

otelcol.processor.batch "default" {
  output {
    metrics = [otelcol.exporter.otlphttp.default.input]
    traces  = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = sys.env("OTLP_ENDPOINT")
  }
}
```

## Proxy `/intake` requests to Datadog

You can configure the receiver to forward `/intake` requests (host tags and metadata) to Datadog's API while processing metrics and traces locally:

```alloy
otelcol.receiver.datadog "default" {
  intake {
    behavior = "proxy"
    proxy {
      api {
        key  = sys.env("DD_API_KEY")
        site = "datadoghq.eu"
      }
    }
  }

  output {
    metrics = [otelcol.processor.batch.default.input]
    traces  = [otelcol.processor.batch.default.input]
  }
}
```

## Enable authentication

You can create a `otelcol.receiver.datadog` component that requires authentication for requests.
This is useful for limiting who can push data to the server.

{{< admonition type="note" >}}
Not all OpenTelemetry Collector authentication plugins support receiver authentication.
Refer to the [documentation](https://grafana.com/docs/alloy/<ALLOY_VERSION>/reference/components/otelcol/) for each `otelcol.auth.*` component to determine its compatibility.
{{< /admonition >}}

```alloy
otelcol.receiver.datadog "default" {
  output {
    metrics = [otelcol.processor.batch.default.input]
    traces  = [otelcol.processor.batch.default.input]
  }
  auth = otelcol.auth.basic.creds.handler
}

otelcol.auth.basic "creds" {
    username = sys.env("<USERNAME>")
    password = sys.env("<PASSWORD>")
}
```
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`otelcol.receiver.datadog` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
