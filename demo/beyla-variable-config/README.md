# Beyla configuration with variables test

A [helm-chart-toolbox](https://github.com/grafana/helm-chart-toolbox) test for the
`variable.*` components, using them to compose the configuration of `beyla.ebpf`
from `beyla.config` components in separate modules. It is based on
`beyla-composable-config`, which lists the configs in `beyla.ebpf` by hand.

It creates a kind cluster and deploys Prometheus, Tempo and two small HTTP services
(`payments` and `checkout`) with a load generator. Then it installs the Alloy Helm
chart from this repository with this configuration, in two modules:

- `beyla_agent` runs the one `beyla.ebpf`. It declares a `variable.list` for the
  configs, passes it to `beyla.ebpf`, and exports it. It doesn't know which
  configs exist.
- `service_configs` has the two `beyla.config` components, and one
  `variable.append` for each. It gets the list as an argument, and doesn't know
  where `beyla.ebpf` is.

This is the shape of Fleet Management, where each pipeline is a module that can't
reference the others: a pipeline adds its Beyla config to the list, and removing the
pipeline removes it from Beyla.

The test checks that metrics and traces arrive for both services.

Requirements: Docker, kind, kubectl, Helm, `yq`, and the `helm-test` scripts from
[helm-chart-toolbox](https://github.com/grafana/helm-chart-toolbox/tree/main/tools/helm-test) on your `PATH`.

The test needs an Alloy image built from this branch. `make image` builds it, and the
`image` dependency in the test plan loads it into the cluster:

```sh
cd demo/beyla-variable-config
make test    # builds the image, then runs helm-test
make clean   # deletes the cluster
```

The image doesn't include the Alloy UI by default. Add `UI=1` to build it in
(`make test UI=1`). That needs Node, and the first build takes longer. To see the UI,
port-forward to the Alloy pod with `kubectl -n alloy port-forward ds/alloy 12345`
and open <http://localhost:12345>.

`helm-test` is re-entrant, so you can run it again after changing `values.yaml`.
The Alloy pod is privileged with `hostPID` so that Beyla can see the other pods'
processes.
