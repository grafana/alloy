---
canonical: https://grafana.com/docs/alloy/latest/reference/stdlib/encoding/
description: Learn about encoding functions
aliases:
  - ./base64_decode/ # /docs/alloy/latest/reference/stdlib/base64_decode/
  - ./json_decode/ # /docs/alloy/latest/reference/stdlib/json_decode/
  - ./yaml_decode/ # /docs/alloy/latest/reference/stdlib/yaml_decode/
menuTitle: encoding
title: encoding
---

# `encoding`

The `encoding` namespace contains encoding and decoding functions.

## `encoding.from_base64`

The `encoding.from_base64` function decodes a RFC4648-compliant Base64-encoded string into the original string.

`encoding.from_base64` fails if the provided string argument contains invalid Base64 data.

### Example `encoding.from_base64`

```alloy
encoding.from_base64("dGFuZ2VyaW5l")
tangerine
```

## `encoding.from_URLbase64`

The `encoding.from_URLbase64` function decodes a RFC4648-compliant Base64 URL safe encoded string into the original string.

`encoding.from_URLbase64` fails if the provided string argument contains invalid Base64 data.

### Example `encoding.from_URLbase64`

```alloy
encoding.from_URLbase64("c3RyaW5nMTIzIT8kKiYoKSctPUB-")
string123!?$*&()'-=@~
```

## `encoding.from_hex`

The `encoding.from_hex` function decodes a hexadecimal string into the string its bytes represent.
`encoding.from_hex` accepts uppercase and lowercase hex digits, and fails if the input has an odd number of
characters or contains anything that isn't a hex digit.

The result is a byte string and isn't necessarily valid UTF-8.
A value that holds those bytes and is emitted as JSON, for example an object passed to `encoding.to_json`,
replaces the bytes that aren't valid UTF-8 with U+FFFD.

### Example `encoding.from_hex`

```alloy
encoding.from_hex("68656c6c6f")
hello
```

## `encoding.from_hexnum`

The `encoding.from_hexnum` function parses a base-16 integer string into a number.
The string is case-insensitive and may carry a `0x` or `0X` prefix and a leading `-`.
`encoding.from_hexnum` fails if the string isn't a valid base-16 integer or doesn't fit in a signed 64-bit
integer.

### Example `encoding.from_hexnum`

```alloy
encoding.from_hexnum("0a2024db")
169878747
```

## `encoding.to_base64`

The `encoding.to_base64` function encodes the original string into RFC4648-compliant Base64 encoded string.

### Example `encoding.to_base64`

```alloy
encoding.to_base64("string123!?$*&()'-=@~")
c3RyaW5nMTIzIT8kKiYoKSctPUB+
```

## `encoding.to_URLbase64`

The `encoding.to_URLbase64` function encodes the original string into RFC4648-compliant URL safe Base64 encoded string.

### Example `encoding.to_URLbase64`

```alloy
encoding.to_URLbase64("string123!?$*&()'-=@~")
c3RyaW5nMTIzIT8kKiYoKSctPUB-
```

## `encoding.to_hex`

The `encoding.to_hex` function encodes a string into a lowercase hexadecimal string of its bytes, without a
`0x` prefix.

### Example `encoding.to_hex`

```alloy
encoding.to_hex("hello")
68656c6c6f
```

## `encoding.to_hexnum`

The `encoding.to_hexnum` function formats a signed 64-bit integer as a lowercase hexadecimal string, without a
`0x` prefix and without leading zeros.
Negative numbers keep their sign.
A number argument is converted to that integer first, so a fractional part is truncated toward zero:
`encoding.to_hexnum(1.9)` returns `"1"`, and a value outside the signed 64-bit range isn't representable.

### Example `encoding.to_hexnum`

```alloy
encoding.to_hexnum(169878747)
a2024db
```

## `encoding.url_encode`

The `encoding.url_encode` function encodes the original string into a RFC3986 "percent encoding" compliant string.

### Example `encoding.url_encode`

```alloy
encoding.url_encode("string123!?$*&()'-=@~")
string123%21%3F%24%2A%26%28%29%27-%3D%40~
```

## `encoding.url_decode`

The `encoding.url_decode` function decodes a RFC3986 "percent encoding" compliant string.
`encoding.url_decode` fails if input string is not RFC3986 "percent encoding" compliant.

### Example `encoding.url_decode`

```alloy
encoding.url_decode("string123%21%3F%24%2A%26%28%29%27-%3D%40~")
string123!?$*&()'-=@~
```

## `encoding.to_json`

The `encoding.to_json` function encodes the map into a JSON string.
`encoding.to_json` fails if the input argument provided can't be parsed as a JSON string.

A common use case for `encoding.to_json` is to encode a configuration of component which is expected to be a JSON string.
For example, `config` argument of [`prometheus.exporter.blackbox`][].

### Example `encoding.to_json`

```alloy
encoding.to_json({"modules"={"http_2xx"={"prober"="http","timeout"="5s","http"={"headers"={"Authorization"=sys.env("TEST_VAR")}}}}})
"{\"modules\":{\"http_2xx\":{\"http\":{\"headers\":{\"Authorization\":\"Hello!\"}},\"prober\":\"http\",\"timeout\":\"5s\"}}}"
```

## `encoding.from_json`

The `encoding.from_json` function decodes a string representing JSON into an {{< param "PRODUCT_NAME" >}} value.
`encoding.from_json` fails if the string argument provided can't be parsed as JSON.

A common use case of `encoding.from_json` is to decode the output of a [`local.file`][] component to an {{< param "PRODUCT_NAME" >}} value.

{{< admonition type="note" >}}
Remember to escape double quotes when passing JSON string literals to `encoding.from_json`.

For example, the JSON value `{"key": "value"}` is properly represented by the string `"{\"key\": \"value\"}"`.
{{< /admonition >}}

### Example `encoding.from_json`

```alloy
encoding.from_json("15")
15

encoding.from_json("[1, 2, 3]")
[1, 2, 3]

encoding.from_json("null")
null

encoding.from_json("{\"key\": \"value\"}")
{
  key = "value",
}

encoding.from_json(local.file.some_file.content)
"Hello, world!"
```

## `encoding.from_yaml`

The `encoding.from_yaml` function decodes a string representing YAML into an {{< param "PRODUCT_NAME" >}} value.
`encoding.from_yaml` fails if the string argument provided can't be parsed as YAML.

A common use case of `encoding.from_yaml` is to decode the output of a [`local.file`][] component to an {{< param "PRODUCT_NAME" >}} value.

{{< admonition type="note" >}}
 Remember to escape double quotes when passing YAML string literals to `encoding.from_yaml`.

For example, the YAML value `key: "value"` is properly represented by the string `"key: \"value\""`.
{{< /admonition >}}

### Example `encoding.from_yaml`

```alloy
encoding.from_yaml("15")
15

encoding.from_yaml("[1, 2, 3]")
[1, 2, 3]

encoding.from_yaml("null")
null

encoding.from_yaml("key: value")
{
  key = "value",
}

encoding.from_yaml(local.file.some_file.content)
"Hello, world!"
```

[`local.file`]: ../../components/local/local.file/
[`prometheus.exporter.blackbox`]: ../../components/prometheus/prometheus.exporter.blackbox
