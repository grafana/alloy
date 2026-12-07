---
canonical: https://grafana.com/docs/alloy/latest/scenarios/run-a-scenario/
description: Clone the alloy-scenarios repository and run a Grafana Alloy scenario
menuTitle: Run a scenario
review_date: 2026-11-17
title: Run a scenario
weight: 50
---

# Run a scenario

To run a scenario, clone the [alloy-scenarios][] repository and start the scenario with Docker Compose, or follow the README for a Kubernetes scenario.
Each scenario directory has its own configuration, backends, and README.

## Before you begin

- For Docker-based scenarios, install [Docker][] and [Docker Compose][].
- Install [Git][].
- For Kubernetes scenarios, install [kind][], [kubectl][], and [Helm][].

## Start a Docker-based scenario

1. Clone the repository and change to its root directory:

   ```shell
   git clone https://github.com/grafana/alloy-scenarios.git
   cd alloy-scenarios
   ```

1. Start the scenario with the image versions pinned in `image-versions.env`:

   ```shell
   ./run-example.sh <SCENARIO_DIRECTORY>
   ```

   Replace _`<SCENARIO_DIRECTORY>`_ with the scenario path, for example `logs-file`.

1. Open Grafana at [http://localhost:3000][grafana-local] and the {{< param "PRODUCT_NAME" >}} UI at [http://localhost:12345][alloy-local].
   You don't need to log in to Grafana.
   Refer to the scenario README for additional endpoints.

## Stop a Docker-based scenario

From the repository root, run:

```shell
cd <SCENARIO_DIRECTORY> && docker compose down
```

Replace _`<SCENARIO_DIRECTORY>`_ with the scenario path you started.

## Start a Kubernetes scenario

Kubernetes scenarios are in the `k8s/` directory.
Follow the README in the scenario directory.

## Next steps

- [{{< param "FULL_PRODUCT_NAME" >}} scenarios][scenarios]
- [Debug {{< param "FULL_PRODUCT_NAME" >}}][debug]

[alloy-scenarios]: https://github.com/grafana/alloy-scenarios
[Docker]: https://docs.docker.com/get-docker/
[Docker Compose]: https://docs.docker.com/compose/install/
[Git]: https://git-scm.com/downloads
[kind]: https://kind.sigs.k8s.io/
[kubectl]: https://kubernetes.io/docs/tasks/tools/
[Helm]: https://helm.sh/docs/intro/install/
[grafana-local]: http://localhost:3000
[alloy-local]: http://localhost:12345
[scenarios]: ../
[debug]: ../../troubleshoot/debug/
