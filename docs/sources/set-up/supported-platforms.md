---
canonical: https://grafana.com/docs/alloy/latest/set-up/supported-platforms/
aliases:
  - ../introduction/supported-platforms/ # /docs/alloy/latest/introduction/supported-platforms/
description: Supported platforms for Grafana Alloy
menuTitle: Supported platforms
title: Supported platforms
weight: 50
---

# Supported platforms

The following operating systems, hardware architectures, and platforms are supported.

## Linux

- Architectures: AMD64, ARM64
- Within the Linux distribution lifecycle

## Windows

- Minimum version: Windows Server 2016 or later, or Windows 10 or later.
- Architectures: AMD64

## macOS

- Minimum version: macOS 10.13 or later
- Architectures: AMD64 on Intel, ARM64 on Apple Silicon

## FreeBSD

- Within the FreeBSD lifecycle
- Architectures: AMD64

## Kubernetes

- Supported minor versions: 1.34, 1.35, 1.36, and 1.37
- Architectures: AMD64, ARM64

Grafana Alloy talks to the Kubernetes API through the Kubernetes client library (`k8s.io/client-go`). The supported minor versions track the client library version that this release uses.
