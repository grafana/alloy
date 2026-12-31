# Grafana Alloy build images

The Grafana Alloy build images are used for CI workflows to manage builds of
Grafana Alloy.

There are the following images:

* `grafana/alloy-build-image:vX.Y.Z` (for building Linux containers)

(Where `X.Y.Z` is replaced with some semantic version, like 0.1.0).

## C cross-compilation

Cgo dependencies are compiled with [Zig](https://ziglang.org/) (`zig cc`). The
image sets `CC=zigcc` and `CXX=zigc++`. These wrappers (see [`zigcc`](./zigcc))
pick the Zig target from `GOOS`/`GOARCH` and add the flags each target needs:

| `GOOS/GOARCH` | Zig target | Notes |
|---|---|---|
| `linux/amd64`, `linux/arm64`, `linux/s390x` | `<arch>-linux-gnu.2.17` | glibc 2.17 baseline |
| `linux/ppc64le` | `powerpc64le-linux-gnu.2.19` | Zig's lowest glibc for ppc64le, `-mabi=ibmlongdouble` |
| `windows/amd64` | `x86_64-windows-gnu` | Statically linked, uses the Universal C Runtime (UCRT) |
| `freebsd/amd64` | `x86_64-freebsd` | FreeBSD 14+, links against the FreeBSD base sysroot in `/opt/freebsd-sysroot` |

On Linux, `zigcc` adds `/usr/include` with `-idirafter`, so it is searched after
Zig's own glibc headers. That's how the libsystemd headers (used by
`loki.source.journal`) are found. To use a different Zig target, set
`ZIGCC_TARGET`. To use a different glibc baseline, set `ZIGCC_GLIBC`.

`zigcc` also accepts the `-Wl,--export-dynamic-symbol=<name>` flags that Go's
linker passes and drops them. Without this, Go falls back to `-rdynamic`, which
exports every global symbol of the binary, including the C libraries bundled by
cgo dependencies. System libraries loaded at runtime could then bind to those
bundled copies.

The Zig version, the FreeBSD release and their checksums are pinned in the
[`Dockerfile`](./Dockerfile). Bump them together.

The build images cannot build macOS binaries because `zigcc` cannot target `darwin`.
Build Alloy natively on a Mac with `make alloy-darwin`.

## Pushing new images

Once a commit is merged to main which updates the build-image Dockerfiles, a
maintainer must push a tag matching the pattern `build-image/vX.Y.Z` to the
grafana/alloy repo. For example, to create version v0.1.0 of the build images,
a maintainer would push the tag `build-image/v0.1.0`.

Automation will trigger off of this tag being pushed, building and pushing the
new build images to Docker Hub.

A follow-up commit to use the newly pushed build images must be made.
