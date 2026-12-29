---
canonical: https://grafana.com/docs/alloy/latest/reference/components/pyroscope/pyroscope.write/
aliases:
  - ../pyroscope.write/ # /docs/alloy/latest/reference/components/pyroscope.write/
description: Learn about pyroscope.write
labels:
  stage: general-availability
  products:
    - oss
review_date: 2026-10-01
title: pyroscope.write
---

# `pyroscope.write`

`pyroscope.write` receives performance profiles from other components and forwards them to a series of user-supplied endpoints.
When `pyroscope.write` forwards profiles, it drops all labels that start with a double underscore, with the following exceptions:

- `__name__`, because it identifies the profile type.
- `__delta__`, because delta profiles require it.

If a profile includes a non-empty `__tenant_id__` label, `pyroscope.write` sets the `X-Scope-OrgID` HTTP header to its value on outgoing requests before dropping `__tenant_id__`, overriding any static `X-Scope-OrgID` value in `endpoint.headers`.
If `__tenant_id__` is absent or empty, `pyroscope.write` drops `__tenant_id__` and applies any static `X-Scope-OrgID` value in `endpoint.headers` as a fallback.

You can specify multiple `pyroscope.write` components by giving them different labels.

{{< admonition type="note" >}}
Experimental debug-info upload is no longer supported.
Remove `debug_info_upload_timeout` from every `endpoint` block in your configuration.
{{< /admonition >}}

## Usage

```alloy
pyroscope.write "<LABEL>" {
  endpoint {
    url = "<PYROSCOPE_URL>"

    ...
  }

  ...
}
```

## Arguments

You can use the following argument with `pyroscope.write`:

| Name              | Type          | Description                                      | Default | Required |
| ----------------- | ------------- | ------------------------------------------------ | ------- | -------- |
| `external_labels` | `map(string)` | Labels to add to profiles sent over the network. |         | no       |

## Blocks

You can use the following blocks with `pyroscope.write`:

{{< docs/alloy-config >}}

| Block                                              | Description                                                | Required |
| -------------------------------------------------- | ---------------------------------------------------------- | -------- |
| [`endpoint`][endpoint]                             | Location to send profiles to.                              | no       |
| `endpoint` > [`authorization`][authorization]      | Configure generic authorization to the endpoint.           | no       |
| `endpoint` > [`basic_auth`][basic_auth]            | Configure `basic_auth` for authenticating to the endpoint. | no       |
| `endpoint` > [`oauth2`][oauth2]                    | Configure OAuth 2.0 for authenticating to the endpoint.    | no       |
| `endpoint` > `oauth2` > [`tls_config`][tls_config] | Configure TLS settings for connecting to the endpoint.     | no       |
| `endpoint` > [`tls_config`][tls_config]            | Configure TLS settings for connecting to the endpoint.     | no       |

[endpoint]: #endpoint
[authorization]: #authorization
[basic_auth]: #basic_auth
[oauth2]: #oauth2
[tls_config]: #tls_config

{{< /docs/alloy-config >}}

### `endpoint`

The `endpoint` block describes a single location to send profiles to.
You can provide multiple `endpoint` blocks to send profiles to multiple locations.

You can use the following arguments with the `endpoint` block:

| Name                     | Type                | Description                                                                                      | Default   | Required |
| ------------------------ | ------------------- | ------------------------------------------------------------------------------------------------ | --------- | -------- |
| `url`                    | `string`            | Full URL to send profiles to.                                                                    |           | yes      |
| `bearer_token`           | `secret`            | Bearer token to authenticate with.                                                               |           | no       |
| `bearer_token_file`      | `string`            | File containing a bearer token to authenticate with.                                             |           | no       |
| `enable_http2`           | `bool`              | Whether to support HTTP2 for requests.                                                           | `true`    | no       |
| `follow_redirects`       | `bool`              | Whether to follow redirects from the server.                                                     | `true`    | no       |
| `headers`                | `map(string)`       | Extra headers to deliver with the request.                                                       |           | no       |
| `http_headers`           | `map(list(secret))` | Custom HTTP headers to send with each request. The map key is the header name.                   |           | no       |
| `max_backoff_period`     | `duration`          | Maximum backoff time between retries.                                                            | `"5m"`    | no       |
| `max_backoff_retries`    | `int`               | Maximum number of retries. 0 to retry infinitely.                                                | `10`      | no       |
| `min_backoff_period`     | `duration`          | Initial backoff time between retries.                                                            | `"500ms"` | no       |
| `name`                   | `string`            | Optional name to identify the endpoint in metrics.                                               |           | no       |
| `no_proxy`               | `string`            | Comma-separated list of IP addresses, CIDR notations, and domain names to exclude from proxying. |           | no       |
| `proxy_connect_header`   | `map(list(secret))` | Specifies headers to send to proxies during CONNECT requests.                                    |           | no       |
| `proxy_from_environment` | `bool`              | Use the proxy URL indicated by environment variables.                                            | `false`   | no       |
| `proxy_url`              | `string`            | HTTP proxy to send requests through.                                                             |           | no       |
| `remote_timeout`         | `duration`          | Timeout for requests made to the URL.                                                            | `"10s"`   | no       |
| `retry_on_http_429`      | `bool`              | Retry when the server returns an HTTP 429 status code.                                           | `true`    | no       |

You can provide at most one of the following:

- [`authorization`](#authorization) block
- [`basic_auth`](#basic_auth) block
- [`bearer_token_file`](#endpoint) argument
- [`bearer_token`](#endpoint) argument
- [`oauth2`](#oauth2) block

{{< docs/shared lookup="reference/components/http-client-proxy-config-description.md" source="alloy" version="<ALLOY_VERSION>" >}}

When you provide multiple `endpoint` blocks, profiles are concurrently forwarded to all configured locations.

The `retry_on_http_429` argument controls whether the component treats `HTTP 429` responses as recoverable errors.
Other `HTTP 4xx` status code responses are never considered recoverable errors, with the exception of `HTTP 408 Request Timeout`, which is always retried.
When you enable `retry_on_http_429`, the `min_backoff_period`, `max_backoff_period`, and `max_backoff_retries` arguments control the retry backoff.

### `authorization`

{{< docs/shared lookup="reference/components/authorization-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `basic_auth`

{{< docs/shared lookup="reference/components/basic-auth-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `oauth2`

{{< docs/shared lookup="reference/components/oauth2-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tls_config`

{{< docs/shared lookup="reference/components/tls-config-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

The following fields are exported and can be referenced by other components:

| Name       | Type       | Description                                                |
| ---------- | ---------- | ---------------------------------------------------------- |
| `receiver` | `receiver` | A value that other components can use to send profiles to. |

## Component health

`pyroscope.write` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`pyroscope.write` doesn't expose any component-specific debug information.

## Debug metrics

The following Prometheus metrics are exposed:

| Name                                     | Type        | Description                                                      |
| ---------------------------------------- | ----------- | ---------------------------------------------------------------- |
| `pyroscope_write_sent_bytes_total`       | `counter`   | Total number of compressed bytes sent to Pyroscope endpoints.    |
| `pyroscope_write_dropped_bytes_total`    | `counter`   | Total number of compressed bytes dropped by Pyroscope endpoints. |
| `pyroscope_write_sent_profiles_total`    | `counter`   | Total number of profiles sent to Pyroscope endpoints.            |
| `pyroscope_write_dropped_profiles_total` | `counter`   | Total number of profiles dropped by Pyroscope endpoints.         |
| `pyroscope_write_retries_total`          | `counter`   | Total number of retries to Pyroscope endpoints.                  |
| `pyroscope_write_latency`                | `histogram` | Write latency for sending profiles to Pyroscope endpoints.       |

All metrics include an `endpoint` label identifying the specific endpoint URL.
The `pyroscope_write_latency` metric includes an additional `type` label with the following values:

- `push_total`: Total latency for push operations
- `push_endpoint`: Per-endpoint latency for push operations
- `push_downstream`: Downstream request latency for push operations
- `ingest_total`: Total latency for ingest operations
- `ingest_endpoint`: Per-endpoint latency for ingest operations
- `ingest_downstream`: Downstream request latency for ingest operations

For the `push_total` and `ingest_total` types, the `endpoint` label is `-` because these series aggregate across all endpoints rather than identifying a single one.

## Troubleshoot

{{< docs/shared lookup="reference/components/pyroscope-troubleshooting.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Example

```alloy
pyroscope.write "staging" {
  // Send profiles to a locally running Pyroscope instance.
  endpoint {
    url = "http://pyroscope:4040"
    headers = {
      "X-Scope-OrgID" = "squad-1",
    }
  }
  external_labels = {
    "env" = "staging",
  }
}

pyroscope.scrape "default" {
  targets = [
    {"__address__" = "pyroscope:4040", "service_name"="pyroscope"},
    {"__address__" = "alloy:12345", "service_name"="alloy"},
  ]
  forward_to = [pyroscope.write.staging.receiver]
}
```
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`pyroscope.write` has exports that can be consumed by the following components:

- Components that consume [Pyroscope `ProfilesReceiver`](../../../compatibility/#pyroscope-profilesreceiver-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
