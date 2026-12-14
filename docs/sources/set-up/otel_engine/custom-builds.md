---
canonical: https://grafana.com/docs/alloy/latest/set-up/otel_engine/custom-builds/
description: Learn how to build a customized Grafana Alloy binary with the OpenTelemetry Collector Builder
menuTitle: Custom builds
review_date: 2026-10-06
title: Build a custom Grafana Alloy binary with the OpenTelemetry Collector Builder (OCB)
weight: 500
---

# Build a custom {{% param "FULL_PRODUCT_NAME" %}} binary with the OpenTelemetry Collector Builder (OCB)

Grafana builds the {{< param "OTEL_ENGINE" >}} from a declarative [OpenTelemetry Collector Builder (OCB)][OCB] manifest.
If you need additional components or want to remove bundled components, edit the manifest and build a customized {{< param "PRODUCT_NAME" >}} binary.

{{< admonition type="caution" >}}
Grafana doesn't offer commercial support for custom builds.
{{< /admonition >}}

{{< docs/shared lookup="stability/public_preview_otel.md" source="alloy" version="<ALLOY_VERSION>" >}}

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

1. Clone the {{< param "PRODUCT_NAME" >}} repository and change to the repository root.
   The following steps assume you run commands from this directory.

   ```shell
   git clone https://github.com/grafana/alloy.git
   cd alloy
   ```

   To build from a specific release, fetch tags and check out the tag after you clone:

   ```shell
   git fetch --tags
   git checkout <RELEASE_TAG>
   ```

   Replace _`<RELEASE_TAG>`_ with the [release tag][ReleaseTag] you want.

1. Add or remove components by editing the OCB manifest in [`collector/builder-config.yaml`][BuilderConfig].

   To remove a component, delete its entire entry from the appropriate section.
   To add a component, append an entry that points at the module path and version you want.
   Follow the same `- gomod:` pattern as the other entries.

   If you remove every component, the binary still includes the `alloy otel` command, but it can't run any pipeline.

1. Build the full {{< param "PRODUCT_NAME" >}} binary.

   ```shell
   make alloy
   ```

   This command regenerates the collector distribution from the manifest before it builds, so your manifest edits take effect.
   The binary in `build/` behaves like a standard `alloy` build.
   To skip the UI build when the UI assets already exist, run `SKIP_UI_BUILD=1 make alloy`.
   Use [`alloy otel`][OTelCommand] to run collector YAML against your custom bundle.

1. Confirm that your components are in the build.

   ```shell
   ./build/alloy otel components
   ```

   The command lists each bundled component with its module path, version, and stability level.

1. Optional: Build the {{< param "PRODUCT_NAME" >}} Docker image.

   ```shell
   make alloy-image ALLOY_IMAGE=<REGISTRY>/<IMAGE_NAME>:<TAG>
   ```

   Set `ALLOY_IMAGE` to your own registry and image name.

   Replace the following:

   - _`<REGISTRY>`_: Your container registry.
   - _`<IMAGE_NAME>`_: Your image name.
   - _`<TAG>`_: Your image tag.

## Choose the {{% param "DEFAULT_ENGINE" %}} components

The {{< param "OTEL_ENGINE" >}} runs {{< param "DEFAULT_ENGINE" >}} pipelines through the {{< param "PRODUCT_NAME" >}} Engine extension.
Which {{< param "DEFAULT_ENGINE" >}} components it can run depends on how you build it:

- **With `make alloy` from the {{< param "PRODUCT_NAME" >}} repository:** The build includes the {{< param "DEFAULT_ENGINE" >}} components listed in `collector/alloy-components.yaml`.
  To include only the components you need, refer to [Build a custom {{< param "PRODUCT_NAME" >}} binary with only the components you need][DefaultCustomBuilds].
- **With your own OCB distribution and the [`alloyengine` extension][AlloyEngineExtension]:** The build always includes every {{< param "DEFAULT_ENGINE" >}} component.
  OCB doesn't read `alloy-components.yaml`.

[AlloyEngineExtension]: https://github.com/grafana/alloy/blob/main/extension/alloyengine/README.md
[BuilderConfig]: https://github.com/grafana/alloy/blob/main/collector/builder-config.yaml
[DefaultCustomBuilds]: ../../custom-builds/
[MinGW]: https://www.mingw-w64.org/
[OCB]: https://opentelemetry.io/docs/collector/custom-collector/
[OTelCommand]: ../../../reference/cli/otel/
[ReleaseTag]: https://github.com/grafana/alloy/releases
[WinLibs]: https://winlibs.com/
