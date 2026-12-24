# Composable Beyla configuration test

A [helm-chart-toolbox](https://github.com/grafana/helm-chart-toolbox) test for the
`beyla.config` component and the `configs` argument of `beyla.ebpf`.

It creates a kind cluster and deploys Prometheus, Tempo and two small HTTP services
(`payments` and `checkout`) with a load generator. Then it installs the Alloy Helm
chart from this repository, with two `beyla.config` components and one `beyla.ebpf`:

- Each service is selected by its own `beyla.config`. `checkout` also turns on
  application metrics. `payments` sets `log_level = "debug"`.
- `beyla.ebpf` takes both through `configs`, so there is a single Beyla process.
  Its own `log_level = "info"` is merged last and wins.
- The test checks that metrics and traces arrive for both services.

Requirements: Docker, kind, kubectl, Helm, `yq`, and the `helm-test` scripts from
[helm-chart-toolbox](https://github.com/grafana/helm-chart-toolbox/tree/main/tools/helm-test) on your `PATH`.

The test needs an Alloy image built from this branch. `make image` builds it, and the
`image` dependency in the test plan loads it into the cluster:

```sh
cd demo/beyla-composable-config
make test    # builds the image, then runs helm-test
make clean   # deletes the cluster
```

`helm-test` is re-entrant, so you can run it again after changing `values.yaml`.
The Alloy pod is privileged with `hostPID` so that Beyla can see the other pods'
processes.
