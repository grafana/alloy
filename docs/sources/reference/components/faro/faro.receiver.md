---
canonical: https://grafana.com/docs/alloy/latest/reference/components/faro/faro.receiver/
aliases:
  - ../faro.receiver/ # /docs/alloy/latest/reference/components/faro.receiver/
description: Learn about the faro.receiver
labels:
  stage: general-availability
  products:
    - oss
title: faro.receiver
---

# `faro.receiver`

`faro.receiver` accepts web application telemetry data from the [Grafana Faro Web SDK][faro-sdk] and forwards it to other components for processing.

[faro-sdk]: https://github.com/grafana/faro-web-sdk

{{< admonition type="note" >}}
This component does not work with [Grafana Cloud Frontend Observability][frontend-observability].
For more information, refer to the [Choose a component][frontend-telemetry] guide.

[frontend-telemetry]: ../../../../collect/choose-component/#frontend-telemetry
[frontend-observability]: https://grafana.com/products/cloud/frontend-observability/
{{< /admonition >}}

## Usage

```alloy
faro.receiver "<LABEL>" {
    output {
        logs   = [<LOKI_RECEIVERS>]
        traces = [<OTELCOL_COMPONENTS>]
    }
}
```

## Arguments

You can use the following arguments with `faro.receiver`:

| Name               | Type          | Description                                  | Default    | Required |
|--------------------|---------------|----------------------------------------------|------------|----------|
| `extra_log_labels` | `map(string)` | Extra labels to attach to emitted log lines. | `{}`       | no       |
| `log_format`       | `string`      | Export format for the logs.                  | `"logfmt"` | no       |

### Log format

The following strings are valid log line formats:

* `"json"`: Export logs as JSON objects.
* `"logfmt"`: Export logs as [`logfmt`](https://brandur.org/logfmt) lines.

## Blocks

You can use the following blocks with `faro.receiver`:

{{< docs/alloy-config >}}

| Block                                        | Description                                          | Required |
|----------------------------------------------|------------------------------------------------------|----------|
| [`output`][output]                           | Configures where to send collected telemetry data.   | yes      |
| [`server`][server]                           | Configures the HTTP server.                          | no       |
| `server` >  [`rate_limiting`][rate_limiting] | Configures rate limiting for the HTTP server.        | no       |
| [`sourcemaps`][sourcemaps]                   | Configures sourcemap retrieval.                      | no       |
| `sourcemaps` > [`cache`][cache]              | Configures sourcemap caching behavior.               | no       |
| `sourcemaps` >  [`location`][location]       | Configures the location for sourcemap retrieval.     | no       |

[cache]: #cache
[location]: #location
[output]: #output
[rate_limiting]: #rate_limiting
[server]: #server
[sourcemaps]: #sourcemaps

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

The `output` block specifies where to forward collected logs and traces.

| Name     | Type                     | Description                                          | Default | Required |
|----------|--------------------------|------------------------------------------------------|---------|----------|
| `logs`   | `list(LogsReceiver)`     | A list of `loki` components to forward logs to.      | `[]`    | no       |
| `traces` | `list(otelcol.Consumer)` | A list of `otelcol` components to forward traces to. | `[]`    | no       |

### `server`

The `server` block configures the HTTP server managed by the `faro.receiver` component.
Clients using the [Grafana Faro Web SDK][faro-sdk] forward telemetry data to this HTTP server for processing.

| Name                         | Type           | Description                                                     | Default       | Required |
|------------------------------|----------------|-----------------------------------------------------------------|---------------|----------|
| `listen_address`             | `string`       | Address to listen for HTTP traffic on.                          | `"127.0.0.1"` | no       |
| `listen_port`                | `number`       | Port to listen for HTTP traffic on.                             | `12347`       | no       |
| `cors_allowed_origins`       | `list(string)` | Origins for which cross-origin requests are permitted.          | `[]`          | no       |
| `cors_allowed_headers`       | `list(string)` | Request headers to allow for cross-origin requests.             | `["content-type", "content-encoding", "idempotency-key", "traceparent", "x-api-key", "x-faro-session-id", "x-scope-orgid"]` | no |
| `api_key`                    | `secret`       | Optional API key to validate client requests with.              | `""`          | no       |
| `max_allowed_payload_size`   | `string`       | Maximum size (in bytes) for client requests.                    | `"5MiB"`      | no       |
| `include_metadata`           | `bool`         | Propagate incoming connection metadata to downstream consumers. | `false`       | no       |

By default, telemetry data is only accepted from applications on the same local network as the browser.
To accept telemetry data from a wider set of clients, modify the `listen_address` attribute to the IP address of the appropriate network interface to use.

The `cors_allowed_origins` argument determines what origins browser requests may come from.
The default value, `[]`, disables CORS support.
To support requests from all origins, set `cors_allowed_origins` to `["*"]`.
The `*` character indicates a wildcard.

By default, `faro.receiver` allows the following headers in cross-origin requests: `Content-Type`, `Content-Encoding`, `Idempotency-Key`, `Traceparent`, `X-API-Key`, `X-Faro-Session-Id`, and `X-Scope-OrgID`.

Use `cors_allowed_headers` to change the request headers allowed in cross-origin requests.
If you omit `cors_allowed_headers`, the component uses the default list.
A list you set replaces the default list, so include every header your Faro clients send.
If you set `cors_allowed_headers` to `[]`, the component allows only `Accept`, `Content-Type`, and `X-Requested-With`.
If you set `cors_allowed_headers` to `["*"]`, the component allows any request header.
Header names are case-insensitive.
`cors_allowed_headers` has no effect if `cors_allowed_origins` is empty.

For example, allow an application-specific header from an allowed origin:

```alloy
faro.receiver "default" {
  server {
    cors_allowed_origins = ["https://example.com"]
    cors_allowed_headers = [
      "content-type",
      "content-encoding",
      "idempotency-key",
      "traceparent",
      "x-api-key",
      "x-faro-session-id",
      "x-scope-orgid",
      "X-Custom-Header",
    ]
  }
  output {}
}
```

Browser clients can read the `Retry-After` response header when it's present.
`faro.receiver` doesn't generate this header or deduplicate requests based on `Idempotency-Key`.

The server supports gzip-compressed request bodies.
When a client sends a request with a `Content-Encoding: gzip` header, the server automatically decompresses the body before processing.

When the `api_key` argument is non-empty, client requests must have an HTTP header called `X-API-Key` matching the value of the `api_key` argument.
Requests that are missing the header or have the wrong value are rejected with an `HTTP 401 Unauthorized` status code.
If the `api_key` argument is empty, no authentication checks are performed, and the `X-API-Key` HTTP header is ignored.

#### `rate_limiting`

The `rate_limiting` block configures rate limiting for client requests.

| Name         | Type     | Description                                   | Default  | Required |
|--------------|----------|-----------------------------------------------|----------|----------|
| `enabled`    | `bool`   | Whether to enable rate limiting.              | `true`   | no       |
| `strategy`   | `string` | The strategy to use for rate limiting.        | `global` | no       |
| `rate`       | `number` | Rate of allowed requests per second.          | `50`     | no       |
| `burst_size` | `number` | Allowed burst size of requests.               | `100`    | no       |

The following `strategy` strings are valid:

* `"global"`: Global rate limiting.
* `"per_app"`: Application/Environment based rate limiting.

Rate limiting functions as a [token bucket algorithm][token-bucket], where a bucket has a maximum capacity for up to `burst_size` requests and refills at a rate of `rate` per second.

Each HTTP request drains the capacity of the bucket by one. 

After the bucket is empty, HTTP requests are rejected with an `HTTP 429 Too Many Requests` status code until the bucket has more available capacity.

When `strategy` is `per_app`, rate limiting is applied per application and environment combination instead of globally.

This prevents one application from affecting the rate limits of other applications sending their data on the same gateway.

The application and environment are extracted from the Faro payload metadata using the `app.name` and `app.environment` fields. If these fields are missing, the request shares a rate limiter with other requests that also lack this metadata.

Configuring the `rate` argument determines how fast the bucket refills, and configuring the `burst_size` argument determines how many requests can be received in a burst before the bucket is empty and starts rejecting requests.

[token-bucket]: https://en.wikipedia.org/wiki/Token_bucket

### `sourcemaps`

The `sourcemaps` block configures how to retrieve sourcemaps.
Sourcemaps are then used to transform file and line information from minified code into the file and line information from the original source code.

| Name                    | Type           | Description                                | Default | Required |
| ----------------------- | -------------- | ------------------------------------------ | ------- | -------- |
| `download`              | `bool`         | Whether to download sourcemaps.            | `true`  | no       |
| `download_from_origins` | `list(string)` | Which origins to download sourcemaps from. | `["*"]` | no       |
| `download_timeout`      | `duration`     | Timeout when downloading sourcemaps.       | `"1s"`  | no       |

When exceptions are sent to the `faro.receiver` component, it can download sourcemaps from the web application.
You can disable this behavior by setting the `download` argument to `false`.

{{< admonition type="warning" >}}
By default, `faro.receiver` downloads sourcemaps by requesting any URL that a client includes in its telemetry.
Those requests come from the host that runs {{< param "PRODUCT_NAME" >}}, so any client that reaches the receiver can make {{< param "PRODUCT_NAME" >}} send HTTP or HTTPS requests to any address the host can reach, including internal services.

If the receiver accepts telemetry from the internet or from other networks that you don't trust, take one or more of the following steps:

* Set `download` to `false`, and provide sourcemaps with [`location` blocks](#location).
* Set `download_from_origins` so {{< param "PRODUCT_NAME" >}} downloads sourcemaps only for scripts served from your own origins.
* Restrict outbound network access from the host that runs {{< param "PRODUCT_NAME" >}}, for example with a network policy or firewall rules, so that it can only reach the destinations it needs.
{{< /admonition >}}

{{< param "PRODUCT_NAME" >}} checks the script URL, the sourcemap URL that the script refers to, and every redirect against `download_from_origins`.

The `download_from_origins` argument restricts sourcemap downloads to scripts served from the listed origins.
The receiver compares the URL of the script file in each stack frame of the telemetry it receives with these origins.
The client that sends the telemetry sets that URL.
The default value, `["*"]`, enables downloading sourcemaps from all origins.
The `*` character indicates a wildcard.

Each origin has the form `[<SCHEME>://]<HOST>[:<PORT>][/<PATH>]`, and the receiver compares it with each part of the URL separately.
If you omit the scheme, both `http` and `https` match.
If you omit the port, only the default port for the scheme matches.
To match other ports, add the port, for example `:8443` or `:*`.
The host must match the whole host name, ignoring case.
The path matches as a prefix of the URL path.
Write the path the way it appears in the URL, with special characters percent-encoded, for example `/my%20app/`.
`*` matches any characters and `?` matches a single character.
In the host, `*` and `?` don't match `.`.
For example, `http://10.0.0.*/` matches `http://10.0.0.1/app.js` but not `http://10.0.0.1.example.net/app.js`, and `https://*example.com/` matches `https://myexample.com/app.js` but not `https://cdn.example.com/app.js`.
To match subdomains, start the host with `*.`.
For example, `https://*.example.com/` matches `https://cdn.example.com/app.js` and `https://eu.cdn.example.com/app.js`, but not `https://example.com/app.js` or `https://example.net/cdn.example.com/app.js`.
To match any host, use `*` as the whole host, for example `https://*:8443/`.

The receiver ignores any origin that it can't parse and logs a warning that names the origin.
An origin can't be parsed if it has no host, for example `""`, `https://`, or `/static/`, or if its IPv6 address is missing the closing `]` or has anything other than a port after the `]`.
If every origin is ignored, the receiver doesn't download any sourcemaps.

The following example downloads sourcemaps only for scripts served from `https://app.example.com/`:

```alloy
faro.receiver "default" {
    sourcemaps {
        download_from_origins = ["https://app.example.com/"]
    }

    output {
        logs   = [loki.write.default.receiver]
        traces = [otelcol.exporter.otlphttp.traces.input]
    }
}
```

By default, sourcemap downloads are subject to a timeout of `"1s"`, specified by the `download_timeout` argument.
Setting `download_timeout` to `"0s"` disables timeouts.

To retrieve sourcemaps from disk or another network location, specify one or more [`location` blocks](#location).
When `location` blocks are provided, they're checked first for sourcemaps before falling back to downloading.

#### `cache`

The `cache` block configures sourcemap caching behavior.

| Name                     | Type       | Description                                                                               | Default | Required |
| ------------------------ | ---------- | ----------------------------------------------------------------------------------------- | ------- | -------- |
| `cleanup_check_interval` | `duration` | How often {{< param "PRODUCT_NAME" >}} checks cached sourcemaps for cleanup.              | `"30s"` | no       |
| `error_cleanup_interval` | `duration` | How long {{< param "PRODUCT_NAME" >}} waits before retrying a failed source map download. | `"1h"`  | no       |
| `ttl`                    | `duration` | How long {{< param "PRODUCT_NAME" >}} keeps an unused source map in the cache.            | `inf`   | no       |

By default, {{< param "PRODUCT_NAME" >}} keeps sourcemaps in memory indefinitely.
Set `ttl` to remove sourcemaps that are not accessed within the specified duration.

{{< param "PRODUCT_NAME" >}} caches errors that occur while downloading or parsing a sourcemap.
Use `error_cleanup_interval` to control how long these errors remain cached.

Cached sourcemaps are checked for cleanup every 30 seconds by default.
Set `cleanup_check_interval` to adjust this frequency.

#### `location`

The `location` block declares a location where sourcemaps are stored on the filesystem.
You can specify the `location` block multiple times to declare multiple locations where sourcemaps are stored.

| Name                   | Type     | Description                                               | Default | Required |
|------------------------|----------|-----------------------------------------------------------|---------|----------|
| `minified_path_prefix` | `string` | The prefix of the minified path sent from browsers.       |         | yes      |
| `path`                 | `string` | The path on disk or base URL where sourcemaps are stored. |         | yes      |

The `minified_path_prefix` argument determines the prefix of paths to JavaScript files, such as `http://example.com/`.
The `path` argument then determines where to find the sourcemap for the file.

For example, given the following location block:

```alloy
location {
    path                 = "/var/my-app/build"
    minified_path_prefix = "http://example.com/"
}
```

To look up the sourcemaps for a file hosted at `http://example.com/example.js`, the `faro.receiver` component:

1. Removes the minified path prefix to extract the path to the file `example.js`.
1. Searches the path for the file with a `.map` extension, for example `example.js.map` in the path `/var/my-app/build/example.js.map`.

Optionally, the value for the `path` argument may contain the following Go template values:

- `{{ .Release }}`: The release of the app, such as `/var/my-app/{{ .Release }}/build`.
  The template value is replaced with the release value provided by the [Grafana Faro Web SDK][faro-sdk].
- `{{ .BundleID }}`: The ID of the build that produced the bundle, such as `/var/my-app/{{ .BundleID }}`.
  The template value is replaced with the `meta.app.bundleId` value provided by the Faro SDK.
  The Faro bundler plugins and the Faro React Native SDK set this value.

The component removes path separators and leading dots from template values before it uses them in the path.
If the Faro SDK doesn't send the value, the template value is empty and the path has no segment for it.

React Native apps report stack frames with the bundle filename, such as `index.android.bundle`, instead of a URL.
To look up the sourcemaps for these frames, set `minified_path_prefix` to an empty string.
For example, the following location block looks up the sourcemap for `index.android.bundle` at `/var/my-app/<BUNDLE_ID>/index.android.bundle.map`:

```alloy
location {
    path                 = "/var/my-app/{{ .BundleID }}"
    minified_path_prefix = ""
}
```

The component checks local `path` locations first, then remote `http://` or `https://` locations.
Within each group, it checks `location` blocks in the order you declare them, and it uses the first sourcemap it finds.
Place `location` blocks with an empty `minified_path_prefix` after the ones for your web apps, because an empty prefix matches every file.

When you specify a remote location, the procedure for retrieving the sourcemaps is the same as for a location block with a local path, except that the component retrieves the sourcemap from a remote HTTP server.

In the following example, the `faro.receiver` sends a GET request to `http://storage.example.com/blob/sourcemaps/example.js.map` and retrieves the sourcemap for a file hosted at
`http://example.com/example.js`.

```alloy
location {
    path                 = "http://storage.example.com/blob/sourcemaps/"
    minified_path_prefix = "http://example.com/"
}
```

You can specify multiple location blocks. For example:

```alloy
location {
    path                 = "/var/my-app/build"
    minified_path_prefix = "http://example.com/"
}
location {
    path                 = "http://storage.example.com/blob/sourcemaps/"
    minified_path_prefix = "http://example.com/"
}
```

The `faro.receiver` component searches through all locations for the sourcemap files.
Local on-disk paths take precedence over remote paths.
For a file hosted at `http://example.com/example.js`, the `faro.receiver` first checks
the path `/var/my-app/build/example.js.map`, and then tries to retrieve `http://storage.example.com/blob/sourcemaps/example.js.map`.

## Exported fields

`faro.receiver` doesn't export any fields.

## Component health

`faro.receiver` is reported as unhealthy when the integrated server fails to start.

## Debug information

`faro.receiver` doesn't expose any component-specific debug information.

## Debug metrics

`faro.receiver` exposes the following metrics for monitoring the component:

* `faro_receiver_logs_total` (counter): Total number of ingested logs.
* `faro_receiver_measurements_total` (counter): Total number of ingested measurements.
* `faro_receiver_exceptions_total` (counter): Total number of ingested exceptions.
* `faro_receiver_events_total` (counter): Total number of ingested events.
* `faro_receiver_exporter_errors_total` (counter): Total number of errors produced by an internal exporter.
* `faro_receiver_request_duration_seconds` (histogram): Time (in seconds) spent serving HTTP requests.
* `faro_receiver_request_message_bytes` (histogram): Size (in bytes) of HTTP requests received from clients.
* `faro_receiver_response_message_bytes` (histogram): Size (in bytes) of HTTP responses sent to clients.
* `faro_receiver_inflight_requests` (gauge): Current number of inflight requests.
* `faro_receiver_sourcemap_cache_size` (gauge): Number of items in sourcemap cache per origin.
* `faro_receiver_sourcemap_downloads_total` (counter): Total number of sourcemap downloads performed per origin and status.
* `faro_receiver_sourcemap_file_reads_total` (counter): Total number of sourcemap retrievals using the filesystem per origin and status.
* `faro_receiver_rate_limiter_active_app` (gauge): Number of active applications with rate limiters. Inactive limiters are cleaned up every 10 minutes.
* `faro_receiver_rate_limiter_requests_total` (counter): Total number of requests processed by the rate limiter per app/environment.

## Example

```alloy
faro.receiver "default" {
    server {
        listen_address = "<NETWORK_ADDRESS>"
    }

    sourcemaps {
        location {
            path                 = "<PATH_TO_SOURCEMAPS>"
            minified_path_prefix = "<WEB_APP_PREFIX>"
        }
    }

    output {
        logs   = [loki.write.default.receiver]
        traces = [otelcol.exporter.otlphttp.traces.input]
    }
}

loki.write "default" {
    endpoint {
        url = "https://LOKI_ADDRESS/loki/api/v1/push"
    }
}

otelcol.exporter.otlphttp "traces" {
    client {
        endpoint = "<OTLP_ADDRESS>"
    }
}
```

Replace the following:

* _`<NETWORK_ADDRESS>`_: The IP address of the network interface to listen to traffic on.
  This IP address must be reachable by browsers using the web application to instrument.
* _`<PATH_TO_SOURCEMAPS>`_: The path on disk where sourcemaps are located.
* _`<WEB_APP_PREFIX>`_: Prefix of the web application being instrumented.
* `LOKI_ADDRESS`: Address of the Loki server to send logs to.
  Refer to [`loki.write`][loki.write] if you want to use authentication to send logs to the Loki server.
* _`<OTLP_ADDRESS>`_: The address of the OTLP-compatible server to send traces to.
  Refer to[`otelcol.exporter.otlphttp`][otelcol.exporter.otlphttp] if you want to use authentication to send logs to an OTLP server.

[loki.write]: ../../loki/loki.write/
[otelcol.exporter.otlphttp]: ../../otelcol/otelcol.exporter.otlphttp/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`faro.receiver` can accept arguments from the following components:

- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)
- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)


{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
