---
canonical: https://grafana.com/docs/alloy/latest/reference/components/remote/remote.http/
aliases:
  - ../remote.http/ # /docs/alloy/latest/reference/components/remote.http/
description: Learn about remote.http
labels:
  stage: general-availability
  products:
    - oss
review_date: 2026-11-30
title: remote.http
---

# `remote.http`

`remote.http` exposes the response body of a URL to other components.
`remote.http` polls the URL for changes, so the most recent content is always available.

The most common use of `remote.http` is to load discovery targets from an HTTP server.

You can specify multiple `remote.http` components by giving them different labels.

## Usage

```alloy
remote.http "<LABEL>" {
  url = "<URL_TO_POLL>"
}
```

## Arguments

You can use the following arguments with `remote.http`:

| Name             | Type          | Description                                                       | Default | Required |
| ---------------- | ------------- | ----------------------------------------------------------------- | ------- | -------- |
| `url`            | `string`      | URL to poll.                                                      |         | yes      |
| `body`           | `string`      | The request body.                                                 | `""`    | no       |
| `headers`        | `map(string)` | Custom headers for the request.                                   | `{}`    | no       |
| `is_secret`      | `bool`        | Whether to treat the response body as a [secret][].               | `false` | no       |
| `method`         | `string`      | The HTTP method for the request.                                  | `"GET"` | no       |
| `poll_frequency` | `duration`    | Frequency to poll the URL.                                        | `"1m"`  | no       |
| `poll_timeout`   | `duration`    | Timeout when polling the URL. Must be less than `poll_frequency`. | `"10s"` | no       |

When `remote.http` performs a poll operation, it makes an HTTP request using the method specified by the `method` argument against the URL specified by the `url` argument.
If the `headers` argument doesn't set a `User-Agent` header, `remote.http` sends a default `User-Agent` header.
The following triggers a poll:

- When the component first loads.
- Every time the component's arguments get re-evaluated.
- At the frequency specified by the `poll_frequency` argument.

The poll is successful if the URL returns a `200 OK` response code.
`remote.http` treats all other response codes as errors and marks the component as unhealthy.
After a successful poll, `remote.http` exports the response body from the URL.

[secret]: ../../../../get-started/expressions/types_and_values/#secrets

## Blocks

You can use the following blocks with `remote.http`:

{{< docs/alloy-config >}}

| Block                                            | Description                                                | Required |
| ------------------------------------------------ | ---------------------------------------------------------- | -------- |
| [`client`][client]                               | HTTP client settings when connecting to the endpoint.      | no       |
| `client` > [`authorization`][authorization]      | Configure generic authorization to the endpoint.           | no       |
| `client` > [`basic_auth`][basic_auth]            | Configure `basic_auth` for authenticating to the endpoint. | no       |
| `client` > [`oauth2`][oauth2]                    | Configure OAuth 2.0 for authenticating to the endpoint.    | no       |
| `client` > `oauth2` > [`tls_config`][tls_config] | Configure TLS settings for connecting to the endpoint.     | no       |
| `client` > [`tls_config`][tls_config]            | Configure TLS settings for connecting to the endpoint.     | no       |

[client]: #client
[authorization]: #authorization
[basic_auth]: #basic_auth
[oauth2]: #oauth2
[tls_config]: #tls_config

{{< /docs/alloy-config >}}

### `client`

The `client` block configures settings used to connect to the HTTP server.

{{< docs/shared lookup="reference/components/http-client-config-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `authorization`

The `authorization` block configures custom authorization to use when polling the configured URL.

{{< docs/shared lookup="reference/components/authorization-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `basic_auth`

The `basic_auth` block configures basic authentication to use when polling the configured URL.

{{< docs/shared lookup="reference/components/basic-auth-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `oauth2`

The `oauth2` block configures OAuth2 authorization to use when polling the configured URL.

{{< docs/shared lookup="reference/components/oauth2-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

### `tls_config`

The `tls_config` block configures TLS settings for connecting to HTTPS servers.

{{< docs/shared lookup="reference/components/tls-config-block.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Exported fields

The following field is exported and can be referenced by other components:

| Name      | Type                 | Description                                                             |
| --------- | -------------------- | ----------------------------------------------------------------------- |
| `content` | `string` or `secret` | The contents of the response body from the most recent successful poll. |

If the `is_secret` argument was `true`, `content` is a secret type.

## Component health

Instances of `remote.http` report as healthy if the most recent HTTP request of the specified URL succeeds.

## Debug information

`remote.http` doesn't expose any component-specific debug information.

## Debug metrics

`remote.http` doesn't expose any component-specific debug metrics.

## Examples

The following examples show you how to use `remote.http` with other components.

### Load scrape targets from an endpoint

This example reads a JSON array of objects from an endpoint and uses them as a set of scrape targets:

```alloy
remote.http "targets" {
  url = sys.env("MY_TARGETS_URL")
}

prometheus.scrape "default" {
  targets    = encoding.from_json(remote.http.targets.content)
  forward_to = [prometheus.remote_write.default.receiver]
}

prometheus.remote_write "default" {
  endpoint {
    url = sys.env("PROMETHEUS_URL")
  }
}
```

### Add Amazon EC2 instance metadata as labels

This example reads the private IPv4 address of an Amazon EC2 instance from Instance Metadata Service Version 2 (IMDSv2) and adds it as an external label to every metric that `prometheus.remote_write` sends.

IMDSv2 requires a session token, so the example uses two `remote.http` components:

- `remote.http.imds_token` requests a session token with a `PUT` request.
  Set `poll_frequency` shorter than the token lifetime in the `X-aws-ec2-metadata-token-ttl-seconds` header so `remote.http.imds_token` replaces the token before it expires.
- `remote.http.private_ip` sends the token in the `X-aws-ec2-metadata-token` header.
  When the token changes, the arguments of `remote.http.private_ip` get re-evaluated, which triggers a poll.

If {{< param "FULL_PRODUCT_NAME" >}} runs in a container, the token request can fail because the IMDSv2 response hop limit defaults to `1`.
To raise the hop limit, refer to [Modify instance metadata options for existing instances][imds-existing-instances].

```alloy
remote.http "imds_token" {
  url            = "http://169.254.169.254/latest/api/token"
  method         = "PUT"
  poll_frequency = "1h"

  headers = {
    "X-aws-ec2-metadata-token-ttl-seconds" = "21600",
  }
}

remote.http "private_ip" {
  url            = "http://169.254.169.254/latest/meta-data/local-ipv4"
  poll_frequency = "24h"

  headers = {
    "X-aws-ec2-metadata-token" = remote.http.imds_token.content,
  }
}

prometheus.exporter.unix "default" { }

prometheus.scrape "default" {
  targets    = prometheus.exporter.unix.default.targets
  forward_to = [prometheus.remote_write.default.receiver]
}

prometheus.remote_write "default" {
  endpoint {
    url = sys.env("PROMETHEUS_URL")
  }

  external_labels = {
    private_ip = remote.http.private_ip.content,
  }
}
```

You can read other instance metadata the same way, for example `instance-id` or `placement/availability-zone`.
For the list of available paths, refer to [Instance metadata categories][instance-metadata-categories].

[imds-existing-instances]: https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/configuring-IMDS-existing-instances.html
[instance-metadata-categories]: https://docs.aws.amazon.com/AWSEC2/latest/UserGuide/ec2-instance-metadata.html#instancedata-data-categories
