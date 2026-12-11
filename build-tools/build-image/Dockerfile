# syntax=docker/dockerfile:1.29@sha256:572cebbc2b15e6f84c077742952674889cb63cd5e9b80abdffcbe587b6f19183

# NOTE: This Dockerfile can only be built using BuildKit. BuildKit is used by
# default when running `docker buildx build` or when DOCKER_BUILDKIT=1 is set
# in environment variables.

# NOTE: GO_RUNTIME pins the Go toolchain image that provides the bundled Go and
# Go-based tools. It's supplied by the build-image workflow; there's no in-tree default.
ARG GO_RUNTIME=mustoverride
ARG TARGETARCH

#
# Dependencies
#
# We retrieve many of our dependencies by using various smaller containers.
#

# Dependency: docker (for building images)
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc as docker
RUN apk add --no-cache docker-cli docker-cli-buildx

# Dependency: helm
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc as helm
RUN apk add --no-cache helm

# Dependency: nsis (for building Windows installers)
# TODO: Use nsis with conda so that we don't have to pull those packages from the internet.
# https://nsis.sourceforge.io/Conda
# TODO: Why do we use i386? Is it correct?
FROM alpine:3.25@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc as nsis
# Guard against supply chain attacks.
# sha256sum -c fails the build on mismatch, before the archive is unpacked.
# NOTE: This same hash is also pinned in .github/workflows/integration-test-windows-service.yml; update both.
RUN wget -nv https://nsis.sourceforge.io/mediawiki/images/4/4a/AccessControl.zip \
 && echo "9aa60f9c5c023fda2808af216514d8913d2673bc522d944ee771da032a1bdc10  AccessControl.zip" | sha256sum -c - \
 && unzip AccessControl.zip -d /usr/share/nsis/ \
 && mkdir -p /usr/share/nsis/Plugins/x86-unicode \
 && cp /usr/share/nsis/Plugins/i386-unicode/AccessControl.dll /usr/share/nsis/Plugins/x86-unicode/

# Dependency: Zig (C/C++ cross compiler for our Cgo dependencies)
# Checksums are published at https://ziglang.org/download/ (index.json).
# When bumping the version, also verify the tarballs with minisign (public key from ziglang.org), and check that the FreeBSD release below is still supported by the new Zig version.
FROM scratch AS zig-amd64
ARG ZIG_VERSION=0.17.1
ADD --checksum=sha256:3581863e3cbcfd0fce0efc682ce7e9e93da96668a977791d356a26d2a7e9b17a --unpack \
    "https://ziglang.org/download/${ZIG_VERSION}/zig-x86_64-linux-${ZIG_VERSION}.tar.xz" /

FROM scratch AS zig-arm64
ARG ZIG_VERSION=0.17.1
ADD --checksum=sha256:a1546d5646eb184437918d6635ca6b762a0e889eac09cef720ee7a1ed3fe7795 --unpack \
    "https://ziglang.org/download/${ZIG_VERSION}/zig-aarch64-linux-${ZIG_VERSION}.tar.xz" /

FROM zig-${TARGETARCH} AS zig

# Dependency: FreeBSD base system (headers and libs for the freebsd/amd64 cgo build).
# Zig ships only libc for FreeBSD, but node_exporter's devstat collector needs devstat.h, libgeom.h and libdevstat/libkvm/libelf from the base system.
# FreeBSD 14 is the lowest release Zig can target.
# The checksum is taken from the release MANIFEST (https://download.freebsd.org/releases/amd64/<version>/MANIFEST).
# NOTE: FreeBSD removes EOL releases from download.freebsd.org; bump together with Zig.
FROM scratch AS freebsd-base
ARG FREEBSD_VERSION=14.4-RELEASE
ARG FREEBSD_MIRROR=https://download.freebsd.org
ADD --checksum=sha256:769f60a6eea2938ad6b7943cfbcc17dfaf7d1f7ba59a32b869a00349302df853 --unpack \
    "${FREEBSD_MIRROR}/releases/amd64/${FREEBSD_VERSION}/base.txz" /

# Dependency: Go and Go dependencies
FROM ${GO_RUNTIME} as golang

ENV CONTROLLER_GEN_VERSION v0.9.2

RUN go install sigs.k8s.io/controller-tools/cmd/controller-gen@$CONTROLLER_GEN_VERSION \
 && go install github.com/tcnksm/ghr@v0.15.0                                           \
 && go install github.com/jsonnet-bundler/jsonnet-bundler/cmd/jb@v0.5.1                \
 && go install github.com/google/go-jsonnet/cmd/jsonnet@v0.18.0                        \
 && go install github.com/norwoodj/helm-docs/cmd/helm-docs@v1.11.0

#
# Final image
#

# Ubuntu LTS base.
# C/C++ cross compilation for Cgo dependencies is done with Zig (see zigcc), so no distro cross toolchains are needed.
FROM ubuntu:24.04@sha256:168a88cc61bdd95c8f871e3903d4e0a525e340c2b28a70dadd6d1503ecc7c391

ENV DEBIAN_FRONTEND=noninteractive

# Install other dependencies.
#
# NOTE(rfratto): musl is installed so the Docker binaries from alpine work
# properly.
RUN apt-get update                                \
 && apt-get install -qy                           \
      build-essential file zip unzip gettext git  \
      ca-certificates curl wget gnupg xz-utils    \
      jq musl libsystemd-dev nsis                 \
      rpm ruby ruby-dev rubygems yamllint         \
 && gem install --no-document fpm                 \
 && rm -rf /var/lib/apt/lists/*

COPY --from=docker   /usr/bin/docker                     /usr/bin/docker
COPY --from=docker   /usr/libexec/docker/cli-plugins     /usr/libexec/docker/cli-plugins
COPY --from=helm     /usr/bin/helm                       /usr/bin/helm
COPY --from=nsis     /usr/share/nsis/Plugins/x86-unicode /usr/share/nsis/Plugins/x86-unicode
COPY --from=golang   /usr/local/go                       /usr/local/go
COPY --from=golang   /go/bin                             /go/bin
COPY --from=zig      /zig-*                              /opt/zig

# FreeBSD sysroot (only the headers and libs the cgo build needs).
COPY --from=freebsd-base /usr/include /opt/freebsd-sysroot/usr/include
COPY --from=freebsd-base /usr/lib     /opt/freebsd-sysroot/usr/lib
COPY --from=freebsd-base /lib         /opt/freebsd-sysroot/lib

# zigcc/zigc++ map GOOS/GOARCH to a Zig target and add the per-target include and library paths (see zigcc).
COPY zigcc /usr/local/bin/zigcc
RUN chmod +x /usr/local/bin/zigcc \
 && ln -s zigcc /usr/local/bin/zigc++ \
 && ln -s /opt/zig/zig /usr/local/bin/zig

# Install Node.js 20 directly from NodeSource repository
RUN curl -fsSL https://deb.nodesource.com/setup_20.x | bash - \
  && apt-get install -y nodejs \
  && corepack enable \
  && node -v \
  && npm -v

# Install GitHub CLI (https://github.com/cli/cli/blob/trunk/docs/install_linux.md#debian)
RUN (type -p wget >/dev/null || (apt update && apt install wget -y)) \
  && mkdir -p -m 755 /etc/apt/keyrings \
  && out=$(mktemp) && wget -nv -O$out https://cli.github.com/packages/githubcli-archive-keyring.gpg \
  && cat $out | tee /etc/apt/keyrings/githubcli-archive-keyring.gpg > /dev/null \
  && chmod go+r /etc/apt/keyrings/githubcli-archive-keyring.gpg \
  && mkdir -p -m 755 /etc/apt/sources.list.d \
  && echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" | tee /etc/apt/sources.list.d/github-cli.list > /dev/null \
  && apt update \
  && apt install gh -y

# Git tries to prevent misuse of repositories (CVE-2022-24765), but we don't
# care about this for build containers, where it's expected that the repository
# will be accessed by other users (the root user of the build container).
#
# Disable that safety check.
RUN git config --global --add safe.directory \*

# Use Zig for all C/C++ compilation.
# The wrappers pick the Zig target from GOOS/GOARCH.
ENV CC=zigcc
ENV CXX=zigc++

ENV GOPATH /go
ENV PATH /usr/local/go/bin:/go/bin:$PATH
