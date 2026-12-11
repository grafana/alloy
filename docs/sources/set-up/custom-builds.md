---
canonical: https://grafana.com/docs/alloy/latest/set-up/custom-builds/
description: Learn how to build a customized Grafana Alloy binary with only the Default Engine components you need
menuTitle: Custom builds
review_date: 2026-12-11
title: Build a custom Grafana Alloy binary with only the components you need
weight: 450
---

# Build a custom {{% param "FULL_PRODUCT_NAME" %}} binary with only the components you need

You can build an {{< param "PRODUCT_NAME" >}} binary that includes only the {{< param "DEFAULT_ENGINE" >}} components you need.
For example, you can build a binary that only reads log files and sends them to Loki.
A build with fewer components is smaller and has fewer dependencies.

{{< admonition type="caution" >}}
Custom builds are an [experimental][] feature.
The `alloy-components.yaml` format and the build steps can change in any release, or be removed with no equivalent replacement.

Grafana doesn't offer commercial support for custom builds.
{{< /admonition >}}

To change the OpenTelemetry Collector components of the {{< param "OTEL_ENGINE" >}}, refer to [Build a custom {{< param "PRODUCT_NAME" >}} binary with the OpenTelemetry Collector Builder][OTelCustomBuilds].

## Before you begin

Make sure you have the following tools:

- Git
- Go {{< param "GO_VERSION" >}} or later
- Node.js
- Docker, if you want to build the container image

The build compiles C dependencies, so you also need the following for your platform:

- On Linux, the systemd headers.
  On Debian-based distributions, run `sudo apt-get install libsystemd-dev`.
- On Windows, a 64-bit [mingw-w64][MinGW] gcc toolchain.
  Grafana recommends the [WinLibs][WinLibs] build.

## Build a custom binary

The [`collector/alloy-components.yaml`][AlloyComponents] file in the {{< param "PRODUCT_NAME" >}} repository lists the {{< param "DEFAULT_ENGINE" >}} components that go into the build.
The official release includes every component.

1. Clone the {{< param "PRODUCT_NAME" >}} repository and check out the release you want to build:

   ```shell
   git clone https://github.com/grafana/alloy.git
   cd alloy
   git checkout <RELEASE_TAG>
   ```

   Replace _`<RELEASE_TAG>`_ with the [release tag][ReleaseTag] you want.

1. In `collector/alloy-components.yaml`, keep only the components you need, and set `converters` to `false`.
   For example, to read log files and send them to Loki:

   ```yaml
   components:
     - local.file_match
     - loki.source.file
     - loki.process
     - loki.write
   converters: false
   ```

   Use the component names from the [components reference][Components].
   If a name doesn't exist, the build fails.
   `otelcol.*` components, such as `otelcol.receiver.otlp`, are {{< param "DEFAULT_ENGINE" >}} components, so they also belong in this file.

1. Build {{< param "PRODUCT_NAME" >}}:

   ```shell
   make alloy
   ```

   This command generates the list of components from `alloy-components.yaml` before it builds.
   The binary is in `build/alloy`.
   To build a container image instead, run `make alloy-image ALLOY_IMAGE=<REGISTRY>/<IMAGE_NAME>:<TAG>`.

The `converters` setting controls the configuration converters, which depend on every component.
With `converters: false`, the binary is much smaller, but it doesn't include the [`alloy convert`][Convert] command, and [`--config.format`][Run] values other than `alloy` don't work.
If you keep `converters: true`, the binary includes every component, even if you remove some from the list.

With an empty list, `components: []`, the binary still includes the `alloy run` command, but it can't run any component.

The {{< param "OTEL_ENGINE" >}} in the same binary runs {{< param "DEFAULT_ENGINE" >}} pipelines through the {{< param "PRODUCT_NAME" >}} Engine extension.
It uses the same list, so it can only run the components you kept.

## Check the build

To check that the build includes the components your configuration uses, run the following command:

```shell
./build/alloy validate <CONFIG_FILE>
```

Replace _`<CONFIG_FILE>`_ with the path to your configuration file.
The command fails if the configuration uses a component that isn't in the build.

## Next steps

- [Run {{< param "PRODUCT_NAME" >}}][RunAlloy] with your custom build.
- [Change the {{< param "OTEL_ENGINE" >}} components][OTelCustomBuilds] in the same build.

[AlloyComponents]: https://github.com/grafana/alloy/blob/main/collector/alloy-components.yaml
[Components]: ../../reference/components/
[Convert]: ../../reference/cli/convert/
[experimental]: https://grafana.com/docs/release-life-cycle/
[MinGW]: https://www.mingw-w64.org/
[OTelCustomBuilds]: ../otel_engine/custom-builds/
[ReleaseTag]: https://github.com/grafana/alloy/releases
[Run]: ../../reference/cli/run/
[RunAlloy]: ../run/
[WinLibs]: https://winlibs.com/
