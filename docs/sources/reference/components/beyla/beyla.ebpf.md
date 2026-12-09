---
canonical: https://grafana.com/docs/alloy/latest/reference/components/beyla/beyla.ebpf/
aliases:
  - ../beyla.ebpf/ # /docs/alloy/latest/reference/components/beyla.ebpf/
description: Learn about beyla.ebpf
labels:
  stage: general-availability
  products:
    - oss
title: beyla.ebpf
---

# `beyla.ebpf`

{{< admonition type="note" >}}
The `beyla.ebpf` component uses Grafana Beyla version {{< param "BEYLA_VERSION" >}}.
{{< /admonition >}}

The `beyla.ebpf` component is a wrapper for [Grafana Beyla][] which uses [eBPF][eBPF website] to automatically inspect application executables and the OS networking layer, and capture trace spans related to web transactions and Rate Errors Duration (RED) metrics for Linux HTTP/S and gRPC services.
You can configure the component to collect telemetry data from a specific port or executable path, and other criteria from Kubernetes metadata.
The component exposes metrics that a Prometheus scrape component can collect, and logs and traces that you can forward to other OpenTelemetry components.

## Permissions

`beyla.ebpf` uses eBPF and needs elevated privileges.
{{< param "PRODUCT_NAME" >}} spawns Beyla as a child process and transfers the required capabilities through the kernel's inheritable and ambient capability sets.
You don't need `SETPCAP`.

The required capabilities are: `BPF`, `NET_ADMIN`, `NET_RAW`, `PERFMON`, `DAC_READ_SEARCH`, `SYS_PTRACE`, and `CHECKPOINT_RESTORE`, plus `SYS_RESOURCE` on kernels earlier than 5.11.
The `tracefs` probe attachment fallback can also require `DAC_OVERRIDE`.
The exact set depends on your use case.
Refer to [Beyla capabilities][] for more information.

On kernels 5.8 and later, Beyla can attach uprobes without `SYS_ADMIN`.
When access to the performance monitoring unit (PMU) is denied, Beyla falls back to attaching probes through `tracefs`.
For this fallback, provide a read-write `tracefs` mount visible to Beyla, such as `/sys/kernel/tracing`.
`DAC_OVERRIDE` lets Beyla bypass file permission checks when writing probe events to `tracefs`.

Go library-level context propagation on kernels 5.10 and later, and log injection, require `SYS_ADMIN` because they use `bpf_probe_write_user`.
If you enable these features, add `SYS_ADMIN` to the capabilities in the following examples.

In Kubernetes, set `hostPID: true` in the Pod spec and configure an [Unconfined AppArmor profile][].

### Standalone: root

Run {{< param "PRODUCT_NAME" >}} as root.
On a standard Linux system, root processes inherit all capabilities from the bounding set, so you don't need extra configuration.
If systemd or another tool restricts the bounding set, grant the required capabilities explicitly:

```bash
setcap 'cap_bpf,cap_net_admin,cap_net_raw,cap_perfmon,cap_dac_override,cap_dac_read_search,cap_sys_ptrace,cap_checkpoint_restore,cap_sys_resource+ep' /path/to/alloy
```

### Standalone: non-root

Set file capabilities on the {{< param "PRODUCT_NAME" >}} binary with the `+ip` flag.
This seeds the permitted set but doesn't grant effective capabilities to {{< param "PRODUCT_NAME" >}}, so {{< param "PRODUCT_NAME" >}} holds them only to pass to Beyla:

```bash
setcap 'cap_bpf,cap_net_admin,cap_net_raw,cap_perfmon,cap_dac_override,cap_dac_read_search,cap_sys_ptrace,cap_checkpoint_restore,cap_sys_resource+ip' /path/to/alloy
```

{{< admonition type="note" >}}
File capabilities aren't scoped to a container boundary and travel with the binary.
Treat this as a deliberate security decision.
{{< /admonition >}}

### Kubernetes: privileged

Set `privileged: true` in the container's `securityContext`.
This grants all capabilities and disables `seccomp` and AppArmor profiles.
This approach is **not recommended** for production environments.

### Kubernetes: unprivileged, root user

This is the recommended approach for Kubernetes. Run the container as root with `privileged: false` and grant only the required capabilities:

```yaml
spec:
  hostPID: true
  containers:
    - name: alloy
      securityContext:
        privileged: false
        allowPrivilegeEscalation: true  # optional: true is the default for root containers
        capabilities:
          add:
            - BPF
            - NET_ADMIN
            - NET_RAW
            - PERFMON
            - DAC_OVERRIDE  # tracefs probe attachment fallback
            - DAC_READ_SEARCH
            - SYS_PTRACE
            - CHECKPOINT_RESTORE
            - SYS_RESOURCE  # kernels < 5.11
```

Unlike `privileged: true`, this keeps `seccomp` and AppArmor profiles active.

### Kubernetes: unprivileged, non-root user

For the most restrictive posture, run as a non-root UID.
Add `setcap +ip` to the binary when you build a custom image:

```dockerfile
RUN setcap 'cap_bpf,cap_net_admin,cap_net_raw,cap_perfmon,cap_dac_override,cap_dac_read_search,cap_sys_ptrace,cap_checkpoint_restore,cap_sys_resource+ip' /bin/alloy
```

Then configure the Pod security context:

```yaml
spec:
  hostPID: true
  containers:
    - name: alloy
      securityContext:
        privileged: false
        runAsUser: 473
        runAsNonRoot: true
        allowPrivilegeEscalation: true  # required: no_new_privs blocks PR_CAP_AMBIENT_RAISE
        capabilities:
          add:
            - BPF
            - NET_ADMIN
            - NET_RAW
            - PERFMON
            - DAC_OVERRIDE  # tracefs probe attachment fallback
            - DAC_READ_SEARCH
            - SYS_PTRACE
            - CHECKPOINT_RESTORE
            - SYS_RESOURCE  # kernels < 5.11
```

## Usage

```alloy
beyla.ebpf "<LABEL>" {

}
```

## Arguments

You can use the following arguments with `beyla.ebpf`:

| Name               | Type     | Description                                                    | Default      | Required |
|--------------------|----------|----------------------------------------------------------------|--------------|----------|
| `debug`            | `bool`   | Enable debug mode for Beyla.                                   | `false`      | no       |
| `enforce_sys_caps` | `bool`   | Enforce system capabilities required for eBPF instrumentation. | `false`      | no       |
| `executable_name`  | `string` | Deprecated. Select the instrumented executable by path.        | `""`         | no       |
| `log_level`        | `string` | Log level for Beyla.                                           | `"info"`     | no       |
| `open_port`        | `string` | Deprecated. Select the instrumented executable by open port.   | `""`         | no       |
| `trace_printer`    | `string` | Format for printing trace information.                         | `"disabled"` | no       |


`debug` enables debug mode for Beyla. This mode logs BPF logs, network logs, trace representation logs, and other debug information.

When `enforce_sys_caps`  is set to true and the required system capabilities aren't present, Beyla aborts its startup and logs a list of the missing capabilities.

`executable_name` and `open_port` are deprecated.
Use `exe_path` and `open_ports` in a [`discovery` > `instrument`][services] block instead.

`log_level` sets the log level of the Beyla process.
The accepted values are `debug`, `info`, `warn`, and `error`.
If you set `debug` to `true` and don't set `log_level`, Beyla uses the `debug` log level.

`trace_printer` is used to print the trace information in a specific format.
The following formats are supported:

* `disabled`: Disables trace printing.
* `counter`: Prints the trace information in a counter format.
* `text`: Prints the trace information in a text format.
* `json`: Prints the trace information in a JSON format.
* `json_indent`: Prints the trace information in a JSON format with indentation.

## Blocks

You can use the following blocks with `beyla.ebpf`:

{{< docs/alloy-config >}}

| Block                                                                  | Description                                                                                        | Required |
|------------------------------------------------------------------------|----------------------------------------------------------------------------------------------------|----------|
| [`output`][output]                                                     | Configures where to send received telemetry data.                                                  | yes      |
| [`attributes`][attributes]                                             | Configures the Beyla attributes for the component.                                                 | no       |
| `attributes` > [`kubernetes`][kubernetes attributes]                   | Configures decorating of the metrics and traces with Kubernetes metadata of the instrumented Pods. | no       |
| `attributes` > `kubernetes` > [`meta_source_labels`][attributes kubernetes meta_source_labels] | Configures labels for service identity. | no |
| `attributes` > [`instance_id`][instance_id]                            | Configures instance ID settings.                                                                   | no       |
| `attributes` > [`select`][select]                                      | Configures which attributes to include or exclude for specific sections.                           | no       |
| `attributes` > [`host_id`][attributes host_id] | Overrides the reported `host.id`. | no |
| `attributes` > [`metadata_retry`][attributes metadata_retry] | Configures retries of metadata lookups. | no |
| `attributes` > [`sensitive_query_params`][attributes sensitive_query_params] | Configures URL query parameter redaction. | no |
| [`cloud_metadata`][cloud_metadata]                                     | Configures overrides for detected cloud metadata.                                                 | no       |
| `cloud_metadata` > [`route53`][route53]                                | Configures Amazon Route 53 record discovery for service name resolution.                          | no       |
| [`discovery`][discovery]                                               | Configures the discovery for processes to instrument matching given criteria.                      | no       |
| `discovery` > [`instrument`][services]                                 | Configures the services to discover and instrument for the component.                              | no       |
| `discovery` > `instrument` > [`kubernetes`][kubernetes services]       | Configures the Kubernetes services to discover and instrument for the component.                   | no       |
| `discovery` > `instrument` > [`sampler`][sampler]                      | Configures trace sampling for the service.                                                         | no       |
| `discovery` > `instrument` > [`metrics`][discovery instrument metrics] | Overrides metric features for a service. | no |
| `discovery` > `instrument` > [`routes`][discovery instrument routes] | Overrides HTTP routes for a service. | no |
| `discovery` > [`exclude_instrument`][services]                         | Configures the services to exclude from instrumentation for the component.                         | no       |
| `discovery` > `exclude_instrument` > [`kubernetes`][kubernetes services] | Configures the Kubernetes services to exclude from instrumentation for the component.            | no       |
| `discovery` > [`default_exclude_instrument`][services]                 | Configures the default services to exclude from instrumentation for the component.                 | no       |
| `discovery` > `default_exclude_instrument` > [`kubernetes`][kubernetes services] | Configures the default Kubernetes services to exclude from instrumentation for the component.     | no       |
| `discovery` > [`route_harvester_advanced`][discovery route_harvester_advanced] | Configures advanced HTTP route harvesting settings. | no |
| `discovery` > [`services`][deprecated services] | Deprecated. Use `instrument`. | no |
| `discovery` > [`exclude_services`][deprecated services] | Deprecated. Use `exclude_instrument`. | no |
| `discovery` > [`default_exclude_services`][deprecated services] | Deprecated. Use `default_exclude_instrument`. | no |
| `discovery` > [`survey`][services]                                     | Configures the surveying mechanism for the component.                                              | no       |
| `discovery` > `survey` > [`kubernetes`][kubernetes services]           | Configures the Kubernetes surveying mechanism for the component.                                   | no       |
| `discovery` > `survey` > [`socket_apps`][socket_apps]                  | Restricts surveying to processes that use sockets.                                                 | no       |
| [`ebpf`][ebpf]                                                         | Configures eBPF-specific settings.                                                                 | no       |
| `ebpf` > [`buffer_sizes`][ebpf buffer_sizes] | Configures protocol payload buffer sizes. | no |
| `ebpf` > [`payload_extraction`][payload extraction]                    | Configures HTTP payload extraction for protocol-aware parsing.                                     | no       |
| `ebpf` > `payload_extraction` > `http` > [`openai`][openai payload extraction] | Configures OpenAI payload extraction.                                                      | no       |
| `ebpf` > `payload_extraction` > `http` > [`anthropic`][anthropic payload extraction] | Configures Anthropic payload extraction.                                             | no       |
| `ebpf` > `payload_extraction` > `http` > [`gemini`][gemini payload extraction] | Configures Gemini payload extraction.                                                      | no       |
| `ebpf` > `payload_extraction` > `http` > [`bedrock`][bedrock payload extraction] | Configures AWS Bedrock payload extraction.                                               | no       |
| `ebpf` > `payload_extraction` > `http` > [`cohere`][cohere payload extraction] | Configures Cohere payload extraction.                                                      | no       |
| `ebpf` > `payload_extraction` > `http` > [`embedding`][embedding payload extraction] | Configures embedding payload extraction.                                             | no       |
| `ebpf` > `payload_extraction` > `http` > [`mcp`][mcp payload extraction] | Configures Model Context Protocol payload extraction.                                                          | no       |
| `ebpf` > `payload_extraction` > `http` > [`qwen`][qwen payload extraction] | Configures `Qwen` payload extraction.                                                              | no       |
| `ebpf` > `payload_extraction` > `http` > [`rerank`][rerank payload extraction] | Configures `rerank` payload extraction.                                                      | no       |
| `ebpf` > `payload_extraction` > `http` > [`retrieval`][retrieval payload extraction] | Configures retrieval payload extraction.                                             | no       |
| `ebpf` > `payload_extraction` > `http` > [`ollama`][ebpf payload_extraction http ollama] | Configures Ollama payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`openai_compatible`][ebpf payload_extraction http openai_compatible] | Configures gateway payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > `openai_compatible` > [`gateways`][ebpf payload_extraction http openai_compatible gateways] | Selects gateway destinations. | no |
| `ebpf` > `payload_extraction` > `http` > `enrichment` > `rules` > `match` > [`response_status_code`][ebpf payload_extraction http enrichment rules match response_status_code] | Matches HTTP response status codes. | no |
| `ebpf` > [`maps_config`][maps config]                                  | Configures eBPF map sizing.                                                                        | no       |
| `ebpf` > [`redis_db_cache`][ebpf redis_db_cache] | Configures the Redis database cache. | no |
| `ebpf` > `payload_extraction` > `http` > [`aws`][ebpf payload_extraction http aws] | Configures AWS payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`elasticsearch`][ebpf payload_extraction http elasticsearch] | Configures Elasticsearch payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`graphql`][ebpf payload_extraction http graphql] | Configures GraphQL payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`jsonrpc`][ebpf payload_extraction http jsonrpc] | Configures JSON-RPC payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`sqlpp`][ebpf payload_extraction http sqlpp] | Configures SQL++ payload extraction. | no |
| `ebpf` > `payload_extraction` > `http` > [`enrichment`][ebpf payload_extraction http enrichment] | Configures HTTP header and body extraction rules. | no |
| `ebpf` > `payload_extraction` > `http` > `enrichment` > [`policy`][ebpf payload_extraction http enrichment policy] | Configures the default enrichment actions. | no |
| `ebpf` > `payload_extraction` > `http` > `enrichment` > `policy` > [`default_action`][ebpf payload_extraction http enrichment policy default_action] | Configures the default action for bodies and headers. | no |
| `ebpf` > `payload_extraction` > `http` > `enrichment` > [`rules`][ebpf payload_extraction http enrichment rules] | Configures an ordered enrichment rule. | no |
| `ebpf` > `payload_extraction` > `http` > `enrichment` > `rules` > [`match`][ebpf payload_extraction http enrichment rules match] | Configures the criteria that select a request or response. | no |
| [`exceptions`][exceptions] | Configures runtime exception capture for instrumented services. | no |
| `exceptions` > [`go`][go exceptions] | Configures Go panic and formatted error capture. | no |
| `exceptions` > [`python`][python exceptions] | Configures Python exception capture. | no |
| [`filters`][filters]                                                   | Configures filtering of attributes.                                                                | no       |
| `filters` > [`application`][application filters]                       | Configures filtering of application attributes.                                                    | no       |
| `filters` > [`network`][network filters]                               | Configures filtering of network attributes.                                                        | no       |
| `filters` > [`stats`][filters stats] | Filters stats metrics. | no |
| [`metrics`][metrics]                                                   | Configures which metrics Beyla exposes.                                                            | no       |
| `metrics` > [`buckets`][buckets]                                      | Configures histogram bucket boundaries.                                                           | no       |
| `metrics` > [`network`][network metrics]                               | Configures network metrics options for Beyla.                                                      | no       |
| `metrics` > [`native_histogram`][metrics native_histogram] | Configures Prometheus native histograms. | no |
| `metrics` > `network` > [`geo_ip`][network geo_ip] | Configures GeoIP decoration of network flows. | no |
| `metrics` > `network` > `geo_ip` > [`ipinfo`][network geo_ip ipinfo] | Configures the IPinfo database. | no |
| `metrics` > `network` > `geo_ip` > [`maxmind`][network geo_ip maxmind] | Configures the MaxMind databases. | no |
| `metrics` > `network` > [`reverse_dns`][network reverse_dns] | Configures reverse DNS decoration of network flows. | no |
| [`name_resolver`][name_resolver]                                     | Configures service name resolution.                                                               | no       |
| `name_resolver` > [`azure`][azure name resolution]                    | Configures the Azure scope for service name resolution.                                           | no       |
| `name_resolver` > [`ecs`][ecs name resolution]                        | Deprecated. Configures Amazon ECS task inventory refreshes for service name resolution.            | no       |
| `name_resolver` > [`gce`][gce name resolution]                        | Configures the Google Compute Engine scope for service name resolution.                           | no       |
| [`peer_metadata`][peer_metadata]                                      | Configures the exchange of service metadata between Beyla instances.                              | no       |
| `peer_metadata` > [`central`][peer_metadata central]                  | Configures the address of the central metadata service.                                           | no       |
| `peer_metadata` > [`tls`][peer_metadata tls]                          | Configures TLS for the peer metadata exchange.                                                    | no       |
| [`traces`][traces]                                                     | Configures trace collection and sampling options for all services instrumented by the component.   | no       |
| `traces` > [`sampler`][sampler]                                        | Configures global trace sampling settings                                                          | no       |
| [`routes`][routes]                                                     | Configures the routes to match HTTP paths into user-provided HTTP routes.                          | no       |
| [`injector`][injector]                                                 | Configures the SDK injection feature for automatic instrumentation without eBPF.                   | no       |
| `injector` > [`instrument`][services]                                  | Configures the services to instrument with SDK injection.                                          | no       |
| `injector` > [`exclude_instrument`][services]                          | Configures the services to exclude from SDK injection.                                             | no       |
| `injector` > [`otel_exported_signals`][injector export]                | Configures which telemetry signals the injected SDK exports.                                       | no       |
| `injector` > [`resources`][injector resources]                         | Configures resource attributes for the injected SDK.                                               | no       |
| `injector` > [`trace_sampler`][sampler]                                | Configures default trace sampling for injected SDKs.                                               | no       |
| `injector` > [`webhook`][injector webhook]                             | Configures delegation of SDK injection to an external webhook controller.                          | no       |
| [`stats`][stats]                                                       | Configures stats observability options for Beyla.                                                  | no       |
| `stats` > [`geo_ip`][stats geo_ip] | Configures GeoIP decoration of stats records. | no |
| `stats` > [`reverse_dns`][stats reverse_dns] | Configures reverse DNS decoration of stats records. | no |
| [`javaagent`][javaagent] | Configures the Java agent. | no |
| [`rust`][rust] | Configures Rust Tokio task tracking. | no |
| [`nodejs`][nodejs] | Configures Node.js agent injection. | no |
| [`internal_metrics`][internal_metrics] | Configures internal metrics. | no |
| `internal_metrics` > [`avoided_services`][internal_metrics avoided_services] | Configures the avoided-services metric. | no |
| [`jvm_runtime_metrics`][jvm_runtime_metrics]                           | Configures collection of JVM runtime metrics from instrumented Java processes.                     | no       |
| [`dotnet_runtime_metrics`][dotnet_runtime_metrics]                     | Configures collection of .NET runtime metrics from instrumented processes.                         | no       |

[attributes sensitive_query_params]: #sensitive_query_params
[attributes host_id]: #host_id
[attributes metadata_retry]: #metadata_retry
[discovery route_harvester_advanced]: #route_harvester_advanced
[deprecated services]: #services-exclude_services-and-default_exclude_services
[ebpf redis_db_cache]: #redis_db_cache
[ebpf payload_extraction http aws]: #aws
[ebpf payload_extraction http elasticsearch]: #elasticsearch
[ebpf payload_extraction http graphql]: #graphql
[ebpf payload_extraction http jsonrpc]: #jsonrpc
[ebpf payload_extraction http sqlpp]: #sqlpp
[ebpf payload_extraction http enrichment]: #enrichment
[ebpf payload_extraction http enrichment policy]: #policy
[ebpf payload_extraction http enrichment policy default_action]: #default_action
[ebpf payload_extraction http enrichment rules]: #rules
[ebpf payload_extraction http enrichment rules match]: #match
[metrics native_histogram]: #native_histogram
[network geo_ip]: #geo_ip
[network geo_ip ipinfo]: #ipinfo
[network geo_ip maxmind]: #maxmind
[network reverse_dns]: #reverse_dns
[stats geo_ip]: #geo_ip-stats
[stats reverse_dns]: #reverse_dns-stats
[javaagent]: #javaagent
[rust]: #rust
[attributes kubernetes meta_source_labels]: #meta_source_labels
[discovery instrument metrics]: #metrics-service-overrides
[discovery instrument routes]: #routes-service-overrides
[ebpf buffer_sizes]: #buffer_sizes
[ebpf payload_extraction http ollama]: #ollama
[ebpf payload_extraction http openai_compatible]: #openai_compatible
[ebpf payload_extraction http openai_compatible gateways]: #gateways
[ebpf payload_extraction http enrichment rules match response_status_code]: #response_status_code
[filters stats]: #stats-filters
[nodejs]: #nodejs
[internal_metrics]: #internal_metrics
[internal_metrics avoided_services]: #avoided_services

[routes]: #routes
[traces]: #traces
[attributes]: #attributes
[kubernetes attributes]: #kubernetes-attributes
[kubernetes services]: #kubernetes-services
[discovery]: #discovery
[services]: #instrument
[sampler]: #sampler
[instance_id]: #instance_id
[select]: #select
[ebpf]: #ebpf
[payload extraction]: #payload_extraction
[openai payload extraction]: #openai
[maps config]: #maps_config
[anthropic payload extraction]: #anthropic
[gemini payload extraction]: #gemini
[bedrock payload extraction]: #bedrock
[cohere payload extraction]: #cohere
[embedding payload extraction]: #embedding
[mcp payload extraction]: #mcp
[qwen payload extraction]: #qwen
[rerank payload extraction]: #rerank
[retrieval payload extraction]: #retrieval
[filters]: #filters
[application filters]: #application
[metrics]: #metrics
[network metrics]: #network-metrics
[network filters]: #network-filters
[exceptions]: #exceptions
[go exceptions]: #go
[python exceptions]: #python
[output]: #output
[injector]: #injector
[injector webhook]: #webhook
[injector export]: #otel_exported_signals
[injector resources]: #resources
[stats]: #stats
[jvm_runtime_metrics]: #jvm_runtime_metrics
[dotnet_runtime_metrics]: #dotnet_runtime_metrics
[cloud_metadata]: #cloud_metadata
[route53]: #route53
[socket_apps]: #socket_apps
[name_resolver]: #name_resolver
[azure name resolution]: #azure
[ecs name resolution]: #ecs
[gce name resolution]: #gce
[peer_metadata]: #peer_metadata
[peer_metadata central]: #central
[peer_metadata tls]: #tls
[buckets]: #buckets

{{< /docs/alloy-config >}}

### `output`

{{< badge text="Required" >}}

The `output` block configures a set of components to forward the resulting telemetry data to.

The following arguments are supported:

| Name     | Type                     | Description                          | Default | Required |
|----------|--------------------------|--------------------------------------|---------|----------|
| `logs` | `list(otelcol.Consumer)` | List of consumers to send exception logs to. | `[]` | no |
| `traces` | `list(otelcol.Consumer)` | List of consumers to send traces to. | `[]`    | no       |

You must specify the `output` block, but all its arguments are optional.
By default, telemetry data is dropped.
Configure `logs` to forward exception logs and `traces` to forward traces to other components.

### `attributes`

The `attributes` block configures how some attributes for metrics and traces are decorated.

| Name                      | Type   | Description                                          | Default | Required |
|---------------------------|--------|------------------------------------------------------|---------|----------|
| `extra_group_attributes` | `map(list(string))` | Additional attributes to enable for each attribute group. | `{}` | no |
| `metric_span_names_limit` | `number` | Maximum number of distinct span names for each service in span metrics. | `100` | no |
| `rename_unresolved_hosts` | `string` | Replacement for empty or unresolved `server.address` and `client.address` values. | `"unresolved"` | no |
| `rename_unresolved_hosts_incoming` | `string` | Replacement for unresolved client addresses of incoming requests. | `"incoming"` | no |
| `rename_unresolved_hosts_outgoing` | `string` | Replacement for unresolved server addresses of outgoing requests. | `"outgoing"` | no |
| `sanitize_sql_query_text` | `bool` | Replace literal values in SQL query text with placeholders. | `false` | no       |

When you set `sanitize_sql_query_text` to `true`, Beyla replaces the literal values, such as strings and numbers, in the `db.query.text` attribute of SQL spans with placeholders.
Use it to keep sensitive values in SQL statements out of your traces.

`metric_span_names_limit` limits the number of span names for each service in span metrics.
When the number of span names passes this limit, Beyla reports the span name as `AGGREGATED`.
A value of `0` or less disables the limit.

`rename_unresolved_hosts` replaces host and peer name attributes that are empty or contain an unresolved IP address.
This reduces metric cardinality.
Use `rename_unresolved_hosts_incoming` and `rename_unresolved_hosts_outgoing` to set a different replacement for each direction.
Set the value to an empty string to disable the replacement.

It contains the following blocks:

#### `sensitive_query_params`

The `sensitive_query_params` block under `attributes` customizes query parameter redaction in `url.full` and `url.query`.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `add` | `list(string)` | Additional query parameter names to redact. | `[]` | no |
| `remove` | `list(string)` | Query parameter names to remove from the default redaction list. | `[]` | no |

#### `host_id`

The `host_id` block overrides the `host.id` attribute that Beyla reports.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `override` | `string` | Value to report as `host.id`. | `""` | no |

#### `metadata_retry`

The `metadata_retry` block configures how Beyla retries metadata lookups that fail.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `max_interval` | `duration` | Longest wait between two retries. | `"5s"` | no |
| `start_interval` | `duration` | Wait before the first retry. | `"500ms"` | no |
| `timeout` | `duration` | Total time after which Beyla stops retries. | `"30s"` | no |

#### `kubernetes` attributes

This `kubernetes` block configures the decorating of the metrics and traces with Kubernetes metadata from the instrumented Pods.

| Name                       | Type           | Description                                            | Default | Required |
|----------------------------|----------------|--------------------------------------------------------|---------|----------|
| `cluster_name`                | `string`       | The name of the Kubernetes cluster.                                              | `""`    | no       |
| `disable_informers`           | `list(string)` | List of Kubernetes informers to disable.                                         | `[]`    | no       |
| `drop_external`               | `bool`         | Drop network flows whose source or destination is outside the cluster.           | `false` | no       |
| `enable`                      | `string`       | Enable the Kubernetes metadata decoration.                                       | `autodetect` | no  |
| `informers_resync_period`     | `duration`     | Period for Kubernetes informers resynchronization.                               | `"30m"` | no       |
| `informers_sync_timeout`      | `duration`     | Timeout for Kubernetes informers synchronization.                                | `"30s"` | no       |
| `meta_cache_address`          | `string`       | Address of the Kubernetes metadata cache service.                                | `""`    | no       |
| `kubeconfig_path`             | `string`       | Path to a `kubeconfig` file for access to the Kubernetes API.                    | `""`    | no       |
| `meta_restrict_local_node`    | `bool`         | Restrict Kubernetes metadata collection to local node.                           | `false` | no       |
| `reconnect_initial_interval`  | `duration`     | Initial interval for reconnecting to the Kubernetes API after a connection loss. | `"5s"`  | no       |
| `resource_labels`             | `map(list(string))` | Kubernetes labels or annotations to use as OpenTelemetry resource attributes. | See the following text. | no       |
| `service_name_template`       | `string`       | Go template that builds the service name from Kubernetes metadata.               | `""`    | no       |

If `cluster_name` isn't set, Beyla tries to detect the cluster name from the Kubernetes API.

By default, `resource_labels` maps `service.name` to the `app.kubernetes.io/instance` and `app.kubernetes.io/name` labels, `service.namespace` to `app.kubernetes.io/part-of`, and `service.version` to `app.kubernetes.io/version`.
Beyla uses the first label that has a value.

If `enable` is set to `true`, Beyla decorates the metrics and traces with Kubernetes metadata.
The following labels are added:

* `k8s.daemonset.name`
* `k8s.deployment.name`
* `k8s.namespace.name`
* `k8s.node.name`
* `k8s.pod.name`
* `k8s.pod.start_time`
* `k8s.pod.uid`
* `k8s.replicaset.name`
* `k8s.statefulset.name`

If `enable` is set to `false`, the Kubernetes metadata decorator is disabled.

If `enable` is set to `autodetect`, Beyla tries to detect if it's running inside Kubernetes, and enables the metadata decoration if that's the case.

In `disable_informers`, you can specify the Kubernetes informers to disable. The accepted value is a list that might contain `node` and `service`.

#### `meta_source_labels`

The `meta_source_labels` block under `attributes` > `kubernetes` specifies Kubernetes labels to use for service identity.
Prefer `resource_labels` for configuring multiple labels per resource attribute.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `service_name` | `string` | Label to use for the service name. | `""` | no |
| `service_namespace` | `string` | Label to use for the service namespace. | `""` | no |

#### `instance_id`

The `instance_id` block configures instance ID settings.

| Name                | Type     | Description                                             | Default | Required |
|---------------------|----------|---------------------------------------------------------|---------|----------|
| `dns`               | `bool`   | Enable DNS resolution for hostname.                     | `true`  | no       |
| `override_hostname` | `string` | Override the hostname used for instance identification. | `""`    | no       |

#### `select`

The `select` block configures which attributes to include or exclude for specific metric/trace sections.

| Name      | Type           | Description                                            | Default | Required |
|-----------|----------------|--------------------------------------------------------|---------|----------|
| `attr`    | `string`       | The attribute name to select.                          | `[]`    | yes      |
| `exclude` | `list(string)` | List of attributes to exclude.                         | `[]`    | no       |
| `include` | `list(string)` | List of attributes to include. Use `*` to include all. | `[]`    | no       |

`include` is a list of attributes that need to be reported.
Each attribute can be an attribute name or a wildcard, for example, `k8s.dst.*` to include all the attributes starting with `k8s.dst`.

`exclude` is a list to of attribute names/wildcards containing the attributes to remove from the `include` list, or from the default attribute set.

By default, the HTTP server request duration, request body size, and response body size histograms omit `server.address` and `server.port`.
If a dashboard or alert groups by host or port, add the corresponding attributes to the `include` list for each histogram it queries.
An explicit `include` list replaces that histogram's defaults, so include any other attributes your queries use.

The following example shows how you can include and exclude specific attributes:

```alloy
beyla.ebpf "default" {
attributes {
    select {
        attr = "sql_client_duration"
        include = ["*"]
        exclude = ["db_statement"]
    }
  }
}
```

Additionally, you can use `*` wildcards as metric names to add and exclude attributes for groups of metrics having the same name.
For example:

```alloy
beyla.ebpf "default" {
  attributes {
    select {
        attr = "http_*"
        include = ["*"]
        exclude = ["http_path", "http_route"]
    }
    select {
        attr = "http_client_*"
        // override http_* exclusion
        include = ["http_path"]
    }
  }
}
```

In the previous example, all the metrics with a name starting with `http_` or `http.` would include all the possible attributes but `http_path` and `http_route` or `http.path` and `http.route`.
The `http_client_*` section would override the base configuration, enabling the `http_path` attribute for the HTTP client metrics and `http_route` for the HTTP server metrics.

To break down HTTP request duration metrics by HTTP version, include `network_protocol_version` in the `select` blocks for `http_server_request_duration_seconds` and `http_client_request_duration_seconds`.
HTTP request and response body size metrics include this label by default when you enable `application_sizes`.

### `discovery`

The `discovery` block configures the discovery for processes to instrument matching given criteria.

| Name                                 | Type   | Description                                                        | Default | Required |
|--------------------------------------|--------|--------------------------------------------------------------------|---------|----------|
| `bpf_pid_filter_off`                 | `bool` | For debugging only. Turn off kernel-side PID filtering and filter in user space. | `false` | no |
| `default_otlp_grpc_port`             | `number` | OTLP gRPC port to assume when a service doesn't set it in its environment. | `4317` | no |
| `disabled_route_harvesters`          | `list(string)` | Languages to exclude from automatic HTTP route harvesting. | `[]` | no |
| `exclude_otel_instrumented_services` | `bool` | Exclude services that are already instrumented with OpenTelemetry. | `true`  | no       |
| `exclude_otel_instrumented_services_span_metrics` | `bool` | Don't generate span metrics for services that OpenTelemetry already instruments. | `false` | no |
| `excluded_linux_system_paths`        | `list(string)` | Executable paths that skip language detection. You can't select them with `exe_path` or `languages`. | `["/lib/systemd/", "/usr/lib/systemd/", "/usr/libexec/", "/sbin/", "/usr/sbin/"]` | no |
| `instrument_all_local`               | `bool` | Instrument every local process that uses sockets.                  | `false` | no       |
| `min_process_age`                    | `duration` | Minimum age of a process before Beyla discovers it. | `"5s"` | no |
| `poll_interval`                      | `duration` | Interval between two process inspections. | `"5s"` | no |
| `process_context_poll_interval` | `duration` | Interval for reading OpenTelemetry SDK context from selected processes. | `"1s"` | no |
| `route_harvester_timeout`            | `duration` | Maximum time to harvest HTTP routes from a process. | `"10s"` | no |
| `skip_go_specific_tracers`           | `bool` | Skip Go-specific tracers during discovery.                         | `false` | no       |

`disabled_route_harvesters` accepts `dotnet`, `go`, `java`, `nodejs`, `php`, `python`, and `ruby`.
Use it to disable automatic HTTP route harvesting for specific languages while retaining their instrumentation.

`min_process_age` delays discovery of new processes.
Use it to skip short-lived processes, such as shell commands, and to give a starting process time to open its ports.
A longer value delays the first telemetry from a new process.

`poll_interval` sets how often Beyla inspects processes to find new ones.
A shorter interval finds new processes sooner but uses more CPU.

`bpf_pid_filter_off` is for debugging only.

`default_otlp_grpc_port` is the port that Beyla uses to detect OTLP gRPC export requests of services that don't set an OTLP endpoint in their environment.

`exclude_otel_instrumented_services_span_metrics` stops Beyla from generating span metrics and service graph metrics for services that OpenTelemetry already instruments.

`excluded_linux_system_paths` lists executable paths for which Beyla doesn't run language detection.

`route_harvester_timeout` limits the time that route harvesting can take for one process.
The value must be greater than `0`.

`process_context_poll_interval` controls periodic reads of the `OTEL_CTX` shared-memory mapping provided by the OpenTelemetry SDK for selected processes.
Set it to `"0s"` to disable periodic reads.
With Kubernetes metadata disabled, service identity selectors also read this mapping once when an eligible process reaches `min_process_age`.

`instrument_all_local` instruments local processes without individual service selectors.
A process qualifies once Beyla observes it using sockets, including sockets that are already open when Beyla starts.
A process that runs as root qualifies only if it listens on a port below 1024.
Beyla excludes the same system processes as in survey mode, and it still applies `exclude_instrument` and `default_exclude_instrument`.
You can't combine `instrument_all_local` with `instrument`, `services`, `open_port`, or `executable_name`.
Survey reporting stays independent, so configure `survey` to emit `survey_info` as well.

It contains the following blocks:

#### `instrument`

The `instrument` block configures the services to discover and instrument using [glob patterns](https://github.com/gobwas/glob).

| Name              | Type           | Description                                                                     | Default | Required |
|-------------------|----------------|---------------------------------------------------------------------------------|---------|----------|
| `container_name` | `string` | Pattern to match the container name. | `""` | no |
| `languages` | `string` | Pattern to match the detected programming language. | `""` | no |
| `service_name` | `string` | Pattern to match the resolved OpenTelemetry service name. | | no |
| `service_namespace` | `string` | Pattern to match the resolved OpenTelemetry service namespace. | | no |
| `target_pids` | `list(number)` | Process IDs eligible for instrumentation. | `[]` | no |
| `name`            | `string`       | Override the name of the matched service.                                               | `""`    | no       |
| `namespace`       | `string`       | Override the namespace of the matched service.                                          | `""`    | no       |
| `open_ports`      | `string`       | The port of the running service for Beyla automatically instrumented with eBPF. | `""`    | no       |
| `exe_path`        | `string`       | The path of the running service for Beyla automatically instrumented with eBPF. | `""`    | no       |
| `cmd_args`        | `string`       | Glob pattern to match the process command-line arguments.                        | `""`    | no       |
| `containers_only` | `bool`         | Restrict the discovery to processes which are running inside a container.       | `false` | no       |
| `exports`         | `list(string)` | Export modes for the service. Valid values: `"metrics"`, `"traces"`.            | `[]`    | no       |

`service_name` and `service_namespace` match the resolved `service.name` and `service.namespace` before applying the `name` and `namespace` overrides.
Either selector can be used alone, and all criteria in a block must match.
Both selectors require a nonempty pattern.
A `service_namespace` pattern of `"*"` requires a nonempty namespace.

With Kubernetes metadata enabled, Beyla resolves service identity from the process's container and Pod metadata.
With Kubernetes metadata disabled, Beyla uses the target process's OpenTelemetry environment, available SDK context, runtime or executable name, and container or cloud metadata.
For example, this rule selects a process started with `OTEL_SERVICE_NAME=payment` and `OTEL_RESOURCE_ATTRIBUTES=service.namespace=shop`:

```alloy
discovery {
  instrument {
    service_name      = "payment"
    service_namespace = "shop"
  }
}
```

These selectors are supported in `instrument`, `exclude_instrument`, and `default_exclude_instrument`.
They also work as regular expressions in the deprecated `services`, `exclude_services`, and `default_exclude_services` blocks.
They aren't supported in `survey` or `injector` selectors.

`exe_path` accepts a glob pattern to be matched against the full executable command line, including the directory where the executable resides on the file system.
Common glob patterns include `*` (matches any sequence of characters) and `?` (matches any single character).

`cmd_args` accepts a glob pattern to be matched against the process command-line arguments, excluding the executable name.

`name` defines a name for the matching instrumented service.
It's used to populate the `service.name` OTel property or the `service_name` Prometheus property in the exported metrics/traces.

`open_ports` accepts a comma-separated list of ports (for example, `80,443`), and port ranges (for example, `8000-8999`).
If the executable matches only one of the ports in the list, it's considered to match the selection criteria.

`exports` specifies what types of telemetry data to export for the matching service.
You can specify `"metrics"`, `"traces"`, or both.
If empty, the service exports both metrics and traces by default.

##### `metrics` service overrides

The `metrics` block in a service selector overrides the metric features for the matching service.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `features` | `list(string)` | Metric features to enable for the service. | Inherited from global settings. | no |

The values are the same as for the top-level [metrics block][metrics].
Set `features = []` to disable metric features for the matched service.

##### `routes` service overrides

The `routes` block in a service selector supplies HTTP route patterns for the matching service.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `incoming` | `list(string)` | Route patterns for incoming HTTP requests. | `[]` | no |
| `outgoing` | `list(string)` | Route patterns for outgoing HTTP requests. | `[]` | no |

#### `route_harvester_advanced`

The `route_harvester_advanced` block configures advanced settings for HTTP route harvesting.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `java_harvest_delay` | `duration` | Minimum age of a Java process before route harvesting starts. | `"5s"` | no |

#### `exclude_instrument`

The `exclude_instrument` block configures services to exclude from instrumentation using glob patterns.
Services matching these criteria won't be instrumented even if they match the `instrument` selection.

The `exclude_instrument` block uses the same configuration options as the `instrument` block.

#### `default_exclude_instrument`

The `default_exclude_instrument` block disables instrumentation of Grafana Alloy and related components by default.
The default value for `exe_path` uses a glob pattern that matches `beyla`, `alloy`, and `otelcol*` executables.
Set to empty to allow Alloy to instrument itself as well as these other components.

#### `services`, `exclude_services`, and `default_exclude_services`

The `services`, `exclude_services`, and `default_exclude_services` blocks are deprecated.
Use `instrument`, `exclude_instrument`, and `default_exclude_instrument` instead.
They accept the same attributes and blocks as `instrument`, and the patterns use regular expression syntax.

#### `survey`

The `survey` block configures services for discovery without instrumentation using glob patterns.
The component emits a `survey_info` metric for each discovered service without instrumenting it.
This can be helpful for informing external applications of the services available for instrumentation.

The `survey` block uses the same configuration options as the `instrument` block, except `service_name` and `service_namespace`.
It also accepts a `socket_apps` block.

##### `socket_apps`

The `socket_apps` block holds back the matching survey candidates until Beyla observes them using sockets.

| Name       | Type   | Description                                                                | Default | Required |
|------------|--------|----------------------------------------------------------------------------|---------|----------|
| `enabled`  | `bool` | Only survey matching processes after they use sockets.                     | `false` | no       |
| `non_root` | `bool` | Exclude processes that run as root, unless they listen on a port below 1024. | `false` | no       |

A process qualifies when it connects or listens on a socket.
After Beyla admits a process, it stays admitted until it exits.

`non_root` requires `enabled = true` in the same block.
Use it to skip system daemons such as SSH or cron, while still surveying system services that serve privileged ports.

Criteria within one `survey` block must all match, and a process qualifies if it matches any `survey` block.
A `survey` block can set `socket_apps` without other criteria to survey every process that uses sockets.

In the following example, processes under `/opt/batch/` qualify without socket activity, and all other processes must use sockets and not run as root:

```alloy
discovery {
  survey {
    exe_path = "*"
    socket_apps {
      enabled  = true
      non_root = true
    }
  }
  survey {
    exe_path = "/opt/batch/*"
  }
}
```

#### `kubernetes` services

This `kubernetes` block filters the services to instrument based on their Kubernetes metadata. If you specify other selectors in the same services entry,
the instrumented processes need to match all the selector properties.

When used with `instrument`, `exclude_instrument`, `default_exclude_instrument`, or `survey` blocks, the patterns use glob syntax.

| Name               | Type          | Description                                                                                                        | Default | Required |
|--------------------|---------------|--------------------------------------------------------------------------------------------------------------------|---------|----------|
| `container_name` | `string` | Pattern to match Kubernetes container names. | `""` | no |
| `cronjob_name` | `string` | Pattern to match Kubernetes CronJobs. | `""` | no |
| `job_name` | `string` | Pattern to match Kubernetes Jobs. | `""` | no |
| `daemonset_name`   | `string`      | Pattern to match Kubernetes DaemonSets.                                                              | `""`    | no       |
| `deployment_name`  | `string`      | Pattern to match Kubernetes Deployments.                                                             | `""`    | no       |
| `namespace`        | `string`      | Pattern to match Kubernetes Namespaces.                                                              | `""`    | no       |
| `owner_name`       | `string`      | Pattern to match Kubernetes owners of running Pods.                                                  | `""`    | no       |
| `pod_labels`       | `map(string)` | Key-value pairs of labels with keys matching Kubernetes Pods with the provided value as pattern.        | `{}`    | no       |
| `pod_annotations`  | `map(string)` | Key-value pairs of labels with keys matching Kubernetes annotations with the provided value as pattern. | `{}`    | no       |
| `pod_name`         | `string`      | Pattern to match Kubernetes Pods.                                                                    | `""`    | no       |
| `replicaset_name`  | `string`      | Pattern to match Kubernetes ReplicaSets.                                                             | `""`    | no       |
| `statefulset_name` | `string`      | Pattern to match Kubernetes StatefulSets.                                                            | `""`    | no       |

Example:

``` alloy
beyla.ebpf "default" {
  discovery {
    // Instrument all services with 8080 open port
    instrument {
      open_ports = "8080"
    }
    // Instrument all services from the default namespace
    instrument {
      kubernetes {
        namespace = "default"
      }
    }
    // Exclude all services from the kube-system namespace
    exclude_instrument {
      kubernetes {
        namespace = "kube-system"
      }
    }
  }
}
```

### `traces`

The `traces` block configures trace collection and sampling options for the beyla.ebpf component.

{{< admonition type="note" >}}
To export traces, you must also configure the [`output`][output] block with a `traces` destination.
Without an output configuration, traces are collected but not exported.

[output]: #output
{{< /admonition >}}

| Name              | Type           | Description                                                      | Default | Required |
|-------------------|----------------|------------------------------------------------------------------|---------|----------|
| `instrumentations` | `list(string)` | List of instrumentations to enable for trace collection.        | `["*"]` | no       |


The supported values for `instrumentations` are:

* `*`: Enables all `instrumentations`. If `*` is present in the list, the other values are ignored.
* `genai`: Enables the collection of GenAI (LLM) traces.
* `grpc`: Enables the collection of gRPC traces.
* `gpu`: Enables the collection of GPU performance traces.
* `http`: Enables the collection of HTTP/HTTPS/HTTP2 traces.
* `kafka`: Enables the collection of Kafka client/server traces.
* `memcached`: Enables the collection of Memcached client/server traces.
* `mongo`: Enables the collection of MongoDB database traces.
* `redis`: Enables the collection of Redis client/server database traces.
* `sql`: Enables the collection of SQL database client call traces.

Example:

```alloy
beyla.ebpf "default" {
  traces {
    instrumentations = ["http", "grpc", "sql"]
    sampler {
      name = "traceidratio"
      arg = "0.1"  // Global 10% sampling rate for all traces
    }
  }
  output {
    traces = [otelcol.processor.batch.default.input]
  }
}
```

For per-service sampling configuration, use the `sampler` block within the `discovery` > `instrument` section instead.

### `sampler`

The `sampler` block configures trace sampling settings. This block can be used in two contexts:

1. **Per-service sampling** - as a sub-block of `discovery` > `instrument` to configure sampling for individual discovered services
1. **Global sampling** - as a sub-block of `traces` to configure sampling for all traces collected by the component

The following arguments are supported: 

| Name   | Type     | Description                               | Default | Required |
|--------|----------|-------------------------------------------|---------|----------|
| `arg`  | `string` | The argument for the sampling strategy.   | `""`    | no       |
| `name` | `string` | The name of the sampling strategy to use. | `""`    | no       |

The supported values for `name` are:

* `traceidratio`: Samples traces based on a ratio of trace IDs. The `arg` must be a decimal value between 0 and 1. For example, `"0.1"` for 10% sampling.
* `always_on`: Always samples traces. No `arg` required.
* `always_off`: Never samples traces. No `arg` required.
* `parentbased_always_on`: Uses parent-based sampling that always samples when there's no parent span. This is the default behavior.
* `parentbased_always_off`: Uses parent-based sampling that never samples when there's no parent span.
* `parentbased_traceidratio`: Uses parent-based sampling with trace ID ratio-based sampling for root spans. The `arg` must be a decimal value between 0 and 1.

#### Examples

Per-service sampling (configured within `discovery` > `instrument`):

```alloy
beyla.ebpf "default" {
  discovery {
    instrument {
      open_ports = "8080"
      sampler {
        name = "traceidratio"
        arg = "0.1"  // 10% sampling rate for this specific service
      }
    }
  }
}
```

Global sampling (configured within `traces`):

```alloy
beyla.ebpf "default" {
  traces {
    instrumentations = ["http", "grpc", "sql"]
    sampler {
      name = "traceidratio"
      arg = "0.1"  // Global 10% sampling rate for all traces
    }
  }
  output {
    traces = [otelcol.processor.batch.default.input]
  }
}
```

### `ebpf`

The `ebpf` block configures eBPF-specific settings.

| Name                    | Type       | Description                                                                   | Default      | Required |
|-------------------------|------------|-------------------------------------------------------------------------------|--------------|----------|
| `wakeup_len`            | `int`      | Number of messages to accumulate before notifying the consumer.                       | `500`        | no       |
| `track_request_headers` | `bool`     | Enable tracking of request headers for **Traceparent** fields.                | `false`      | no       |
| `http_request_timeout`  | `duration` | Timeout for HTTP requests.                                                    | `"30s"`      | no       |
| `context_propagation`   | `string`   | Enables injecting of the **Traceparent** header value for outgoing HTTP requests. | `"disabled"` | no       |
| `high_request_volume`   | `bool`     | Optimize for immediate request information when response is seen.             | `false`      | no       |
| `heuristic_sql_detect`  | `bool`     | Enable heuristic-based detection of SQL requests.                             | `false`      | no       |
| `go_http_client_buffer_timeout` | `duration` | Inactivity period before enriching and emitting a pending Go HTTP client event with its captured buffers. | `"1s"` | no |
| `kafka_consumer_group_cache_size` | `int` | Maximum number of processes whose Kafka consumer-group membership Beyla caches. | `4096` | no |
| `kafka_consumer_group_ttl` | `duration` | Lifetime of cached Kafka consumer-group membership. | `"2m"` | no |
| `populate_trace_context` | `bool` | Populate the pinned trace-context map for external readers, such as the **OpenTelemetry profiler**. | `false` | no |
| `batch_length` | `number` | Number of events that Beyla reads from the kernel in one batch. | `100` | no |
| `batch_timeout` | `duration` | Maximum time that Beyla waits to fill a batch. | `"1s"` | no |
| `bpf_debug` | `bool` | Enable debug output of the eBPF programs. | `false` | no |
| `bpf_fs_path` | `string` | Path where Beyla mounts or finds the BPF file system. | `"/sys/fs/bpf/"` | no |
| `couchbase_db_cache_size` | `number` | Maximum number of cached Couchbase database entries. | `1024` | no |
| `disable_black_box_cp` | `bool` | Turn off black-box context propagation. | `false` | no |
| `dns_request_timeout` | `duration` | Timeout for DNS requests. | `"5s"` | no |
| `force_bpf_map_reader` | `string` | Method that reads eBPF maps. Valid values: `"auto"`, `"batch"`, `"legacy"`. | `"auto"` | no |
| `instrument_cuda` | `string` | Mode of CUDA instrumentation for GPU metrics. Valid values: `"auto"`, `"on"`, `"off"`. | `"auto"` | no |
| `kafka_topic_uuid_cache_size` | `number` | Maximum number of cached Kafka topic UUIDs. | `1024` | no |
| `max_transaction_time` | `duration` | Maximum time that Beyla keeps a transaction open before it drops the transaction. | `"5m"` | no |
| `mongo_requests_cache_size` | `number` | Maximum number of cached MongoDB requests. | `1024` | no |
| `mssql_prepared_statements_cache_size` | `number` | Maximum number of cached Microsoft SQL Server prepared statements. | `1024` | no |
| `mysql_prepared_statements_cache_size` | `number` | Maximum number of cached MySQL prepared statements. | `1024` | no |
| `postgres_prepared_statements_cache_size` | `number` | Maximum number of cached PostgreSQL prepared statements. | `1024` | no |
| `override_bpfloop_enabled` | `bool` | Force the use of the `bpf_loop` helper. | `false` | no |
| `protocol_debug_print` | `bool` | Print protocol parsing details for debugging. | `false` | no |
| `stats_wakeup_data_bytes` | `number` | Minimum number of bytes in the stats ring buffer before Beyla wakes the reader. `0` wakes the reader for every event. | `4096` | no |
| `traffic_control_backend` | `string` | Traffic control backend. Valid values: `"auto"`, `"tc"`, `"tcx"`. | `"auto"` | no |

Omit `go_http_client_buffer_timeout` to use the default of `"1s"` as defined in Beyla.
Set it to `"0s"` to disable Go HTTP client event deferral.

`kafka_consumer_group_cache_size` and `kafka_consumer_group_ttl` control the cache that supplies `messaging.consumer.group.name` on Kafka consumer spans and metrics.
Keep the TTL above the consumer heartbeat interval and the longest expected re-balance.
For classic consumers that share a process with another consumer group, consider a TTL above `max.poll.interval.ms`.
A longer TTL delays attribution for newly observed processes.
Unset or zero values use the defaults defined in Beyla.

The cache size attributes limit memory use.
A value of `0` uses the default that Beyla defines.

`bpf_debug` and `protocol_debug_print` are for debugging.
They can produce a large volume of logs.

Set `populate_trace_context` to `true` when an external reader needs the trace and span IDs of the request each thread serves.
Keeping this map populated adds work on runtime context switches.

#### `buffer_sizes`

The `buffer_sizes` block configures protocol payload capture limits in bytes.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `aerospike` | `number` | Payload buffer size for Aerospike messages. | `0` | no |
| `http` | `number` | Payload buffer size for HTTP messages. | `0` | no |
| `kafka` | `number` | Payload buffer size for Kafka messages. | `0` | no |
| `mssql` | `number` | Payload buffer size for Microsoft SQL Server messages. | `0` | no |
| `mysql` | `number` | Payload buffer size for MySQL messages. | `0` | no |
| `postgres` | `number` | Payload buffer size for PostgreSQL messages. | `0` | no |
| `tcp` | `number` | Payload buffer size for other TCP messages. | `0` | no |

A value of `0` uses the default Beyla buffer sizing.

#### `context_propagation`

`context_propagation` allows Beyla to propagate any incoming context to downstream services. 
This context propagation support works for any programming language.

For TLS encrypted HTTP requests (HTTPS), the **Traceparent** header value is encoded at TCP packet level, 
and requires that Beyla is present on both sides of the communication.

The TCP packet level encoding uses Linux Traffic Control (TC). 
eBPF programs that also use TC need to chain correctly with Beyla. 
For more information about chaining programs, refer to the [Cilium compatibility][cilium] documentation.

You can disable the TCP-level encoding and TC programs by setting `context_propagation` to `"headers"`. 
This context propagation support is fully compatible with any OpenTelemetry distributed tracing library.

`context_propagation` can be set to either one of the following values:

* `all`: Enable both HTTP headers and TCP context propagation.
* `headers`: Enable context propagation via the HTTP headers only.
* `tcp`: Enable context propagation via TCP only.
* `disabled`: Disable trace context propagation.

When `discovery.exclude_otel_instrumented_services` is enabled, Beyla stops injecting `traceparent` through its generic HTTP header injector once it detects that a process exports OTLP traces.
TCP option propagation and runtime-specific header injection continue to follow their existing settings.

The deprecated value `ip` is still accepted by upstream Beyla for compatibility, but it has no effect.

#### `payload_extraction`

The `payload_extraction` block configures protocol-aware HTTP payload parsing.

##### `http`

###### `openai`

| Name      | Type   | Description                               | Default | Required |
|-----------|--------|-------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable OpenAI payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported OpenAI HTTP payloads and can enrich traces with GenAI-related attributes.

###### `anthropic`

| Name      | Type   | Description                                  | Default | Required |
|-----------|--------|----------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable Anthropic payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported Anthropic HTTP payloads and can enrich traces with GenAI-related attributes.

###### `gemini`

| Name      | Type   | Description                               | Default | Required |
|-----------|--------|-------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable Gemini payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported Gemini HTTP payloads and can enrich traces with GenAI-related attributes.

###### `bedrock`

| Name      | Type   | Description                                    | Default | Required |
|-----------|--------|------------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable AWS Bedrock payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported AWS Bedrock HTTP payloads and can enrich traces with GenAI-related attributes.

###### `cohere`

| Name      | Type   | Description                               | Default | Required |
|-----------|--------|-------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable Cohere payload extraction parsing. | `false` | no       |

When enabled, Beyla parses Cohere native chat API HTTP payloads and can enrich traces with GenAI-related attributes.

###### `embedding`

| Name      | Type   | Description                                  | Default | Required |
|-----------|--------|----------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable embedding payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported embedding provider HTTP payloads and can enrich traces with GenAI-related attributes.

###### `mcp`

| Name      | Type   | Description                                               | Default | Required |
|-----------|--------|-----------------------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable Model Context Protocol payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported Model Context Protocol HTTP payloads and can enrich traces with GenAI-related attributes.

###### `qwen`

| Name      | Type   | Description                             | Default | Required |
|-----------|--------|-----------------------------------------|---------|----------|
| `enabled` | `bool` | Enable `Qwen` payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported `Qwen` HTTP payloads and can enrich traces with GenAI-related attributes.

###### `rerank`

| Name      | Type   | Description                               | Default | Required |
|-----------|--------|-------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable `rerank` payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported `rerank` HTTP payloads and can enrich traces with GenAI-related attributes.

###### `retrieval`

| Name      | Type   | Description                                  | Default | Required |
|-----------|--------|----------------------------------------------|---------|----------|
| `enabled` | `bool` | Enable retrieval payload extraction parsing. | `false` | no       |

When enabled, Beyla parses supported retrieval HTTP payloads and can enrich traces with GenAI-related attributes.

###### `ollama`

The **ollama** block configures payload extraction for the native **Ollama** API.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable **Ollama** payload extraction. | `false` | no |

###### `openai_compatible`

The `openai_compatible` block enables payload extraction for configured OpenAI-compatible gateway destinations.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable OpenAI-compatible gateway payload extraction. | `false` | no |

###### `gateways`

Each `gateways` block under `openai_compatible` specifies a gateway destination:

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `host` | `string` | Gateway hostname to match, ignoring case. | | yes |
| `port` | `number` | Destination port to match; `0` matches any port. | `0` | no |
| `provider` | `string` | Provider name to report in `gen_ai.provider.name`. | `""` | no |

###### `aws`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable AWS payload extraction parsing. | `false` | no |

###### `elasticsearch`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable Elasticsearch payload extraction parsing. | `false` | no |

###### `graphql`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable GraphQL payload extraction parsing. | `false` | no |

###### `jsonrpc`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable JSON-RPC payload extraction parsing. | `false` | no |

###### `sqlpp`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable SQL++ payload extraction parsing. | `false` | no |
| `endpoint_patterns` | `list(string)` | URL path patterns of SQL++ endpoints. | `["/query/service"]` | no |

###### `enrichment`

The `enrichment` block configures HTTP header and body extraction with ordered `rules` blocks.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable HTTP enrichment. | `false` | no |

###### `policy`

The `policy` block sets the defaults for rules.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `obfuscation_string` | `string` | Replacement text for `action = "obfuscate"`. | `"***"` | no |

###### `default_action`

The `default_action` block sets the action that applies when no rule matches.
The valid actions are `"include"`, `"exclude"`, and `"obfuscate"`.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `body` | `string` | Default action for bodies. | `"exclude"` | no |
| `headers` | `string` | Default action for headers. | `"exclude"` | no |

###### `rules`

Each `rules` block sets one rule.
Beyla applies the rules in order.
Each `rules` block supports an optional replacement string:

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `action` | `string` | Action for a match. Valid values: `"include"`, `"exclude"`, `"obfuscate"`. | Beyla default | no |
| `obfuscation_string` | `string` | Replacement text for `action = "obfuscate"`, including an empty string. | Inherited from `policy`. | no |
| `scope` | `string` | Part of the exchange that the rule covers. Valid values: `"all"`, `"request"`, `"response"`. | Beyla default | no |
| `type` | `string` | Kind of data that the rule covers. Valid values: `"body"`, `"headers"`. | Beyla default | no |

`obfuscation_string` requires `action = "obfuscate"`.

###### `match`

The `match` block selects the requests or responses that a rule covers.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `case_sensitive` | `bool` | Match `patterns` with case sensitivity. | `false` | no |
| `methods` | `list(string)` | HTTP methods to match. | `[]` | no |
| `obfuscation_json_paths` | `list(string)` | JSON paths of body values to obfuscate. | `[]` | no |
| `patterns` | `list(string)` | Patterns to match against header names or body content. | `[]` | no |
| `url_path_patterns` | `list(string)` | URL path patterns to match. | `[]` | no |

###### `response_status_code`

An `enrichment` rule's `match` block can include a `response_status_code` block with the following optional numeric comparisons.
All configured comparisons must match.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `equals` | `number` | Match this status code. | | no |
| `greater_equals` | `number` | Match codes greater than or equal to this value. | | no |
| `greater_than` | `number` | Match codes greater than this value. | | no |
| `less_equals` | `number` | Match codes less than or equal to this value. | | no |
| `less_than` | `number` | Match codes less than this value. | | no |
| `not_equals` | `number` | Exclude this status code. | | no |

#### `maps_config`

The `maps_config` block configures eBPF map sizing.

| Name                  | Type  | Description                                                                | Default | Required |
|-----------------------|-------|----------------------------------------------------------------------------|---------|----------|
| `global_scale_factor` | `int` | Scales all eBPF map sizes in powers of two. Range: -3 to 3; 0 = no change. | `0`     | no       |


#### `redis_db_cache`

The `redis_db_cache` block configures the cache that tracks the selected database of Redis connections.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable the Redis database cache. | `false` | no |
| `max_size` | `number` | Maximum number of cached connections. | `1000` | no |

[cilium]: https://grafana.com/docs/beyla/latest/cilium-compatibility/

### `exceptions`

The `exceptions` block configures runtime exception capture for services selected by `discovery`.
You must configure at least one destination in `output.logs` when you enable exception capture.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enables runtime exception capture. | `false` | no |

#### `go`

The `go` block configures which Go exceptions Beyla captures as OpenTelemetry log records.
Set `exceptions.enabled` to `true` to enable capture.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `formatted_errors` | `bool` | Captures errors created with `fmt.Errorf`. | `false` | no |
| `panics` | `bool` | Captures Go panics. | `true` | no |

#### `python`

When you enable exception capture, Beyla can report CPython request exceptions as OpenTelemetry log records when the server returns an HTTP status code of 500 or higher.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Captures Python exceptions when `exceptions.enabled` is `true`. | `true` | no |

### `filters`

The `filters` block allows you to filter application, network, and stats metrics by attribute values.

For a list of metrics under the application and network family, as well as their attributes, refer to the [Beyla exported metrics][].

It contains the following blocks:

#### `application`

The `application` block configures filtering of application attributes.

| Name        | Type     | Description                         | Required |
|-------------|----------|-------------------------------------|----------|
| `attr`      | `string` | The name of the attribute to match. | yes      |
| `match`     | `string` | String to match attribute values.   | no       |
| `not_match` | `string` | String to exclude matching values.  | no       |
| `equals` | `number` | Match numeric attribute values equal to this value. | no |
| `greater_equals` | `number` | Match numeric attribute values greater than or equal to this value. | no |
| `greater_than` | `number` | Match numeric attribute values greater than this value. | no |
| `less_equals` | `number` | Match numeric attribute values less than or equal to this value. | no |
| `less_than` | `number` | Match numeric attribute values less than this value. | no |
| `not_equals` | `number` | Exclude numeric attribute values equal to this value. | no |

Both properties accept a
[glob-like](https://github.com/gobwas/glob) string (it can be a full value or include
wildcards).

#### `network` filters

The `network` block configures filtering of network attributes.

| Name        | Type     | Description                         | Required |
|-------------|----------|-------------------------------------|----------|
| `attr`      | `string` | The name of the attribute to match. | yes      |
| `match`     | `string` | String to match attribute values.   | no       |
| `not_match` | `string` | String to exclude matching values.  | no       |
| `equals` | `number` | Match numeric attribute values equal to this value. | no |
| `greater_equals` | `number` | Match numeric attribute values greater than or equal to this value. | no |
| `greater_than` | `number` | Match numeric attribute values greater than this value. | no |
| `less_equals` | `number` | Match numeric attribute values less than or equal to this value. | no |
| `less_than` | `number` | Match numeric attribute values less than this value. | no |
| `not_equals` | `number` | Exclude numeric attribute values equal to this value. | no |

Both properties accept a
[glob-like](https://github.com/gobwas/glob) string (it can be a full value or include
wildcards).

Example:

```alloy
beyla.ebpf "default" {
  filters {
    application {
      attr = "url.path"
      match = "/user/*"
    }
    network {
      attr = "k8s.src.owner.name"
      match = "*"
    }
  }
}
```

#### `stats` filters

The `stats` block filters stats metrics by attribute values.
It accepts the same arguments as the [application filter][application filters], including `attr`, `match`, `not_match`, and the numeric comparisons.

### `metrics`

The `metrics` block configures which metrics Beyla collects.

| Name                                  | Type           | Description                                                | Default           | Required |
|---------------------------------------|----------------|------------------------------------------------------------|-------------------|----------|
| `allow_service_graph_self_references` | `bool`         | Allow service graph metrics to reference the same service. | `false`           | no       |
| `disable_build_info` | `bool` | Disable the Prometheus build information metric. | `false` | no |
| `exemplar_filter`                     | `string`       | Controls when exemplars are attached to metrics.           | `"always_off"`    | no       |
| `service_cache_size` | `number` | Maximum number of services cached for span metrics. | `10000` | no |
| `ttl` | `duration` | Time after which Beyla stops reporting a metric series that has no new data. | `"5m"` | no |
| `extra_resource_labels`               | `list(string)` | List of OTEL resource labels to include on `target_info`.  | `[]`              | no       |
| `extra_span_resource_labels`          | `list(string)` | List of OTEL resource labels to include on span metrics.   | `["k8s.cluster.name", "k8s.namespace.name", "service.version", "deployment.environment"]`           | no       |
| `features`                            | `list(string)` | List of features to enable for the metrics.                | `["application"]` | no       |
| `instrumentations`                    | `list(string)` | List of instrumentations to enable for the metrics.        | `["*"]`           | no       |

`exemplar_filter` controls when exemplars are attached to Prometheus metrics, mirroring the `OTEL_METRICS_EXEMPLAR_FILTER` specification.
The accepted values are `always_on`, `always_off`, and `trace_based`.

`features` is a list of features to enable for the metrics. The following features are available:

* `*` or `all` enables all features.
* `application` exports application-level RED metrics and HTTP request and response body-size histograms.
* `application_red` exports application-level RED metrics without HTTP body-size histograms.
* `application_sizes` exports HTTP request and response body-size histograms. Include `application` or `application_red` in the same feature list.
* `application_process` exports metrics about the processes that run the instrumented application.
* `application_service_graph` exports application-level service graph metrics.
* `application_service_graph_connection_info` exports the `traces_service_graph_connection_info` gauge, which is `1` for each observed connection from a client service to a destination. `*`, `all`, `application`, and `application_service_graph` don't include it.
* `application_span` exports application-level metrics in traces span metrics format.
* `application_span_otel` exports OpenTelemetry-compatible span metrics.
* `application_span_sizes` exports span size metrics for trace analysis.
* `application_host` exports application-level host metrics for host-based pricing.
* `application_runtime` exports language-runtime metrics (for example JVM, .NET, Go, and Node.js runtime metrics) from instrumented processes.
* `network` exports network-level metrics.
* `network_inter_zone` exports network-level inter-zone metrics.
* `stats` exports kernel-level connection statistics per service.
* `stats_tcp_successful_connections` exports successful TCP connection counts. The `stats` feature also enables these counts.

`instrumentations` is a list of instrumentations to enable for the metrics. The following instrumentations are available:

* `*` enables all `instrumentations`. If `*` is present in the list, the other values are ignored.
* `aerospike` enables the collection of Aerospike telemetry.
* `genai` enables the collection of GenAI (LLM) application metrics.
* `grpc` enables the collection of gRPC application metrics.
* `gpu` enables the collection of GPU performance metrics.
* `http` enables the collection of HTTP/HTTPS/HTTP2 application metrics.
* `kafka` enables the collection of Kafka client/server message queue metrics.
* `memcached` enables the collection of Memcached client/server metrics.
* `mongo` enables the collection of MongoDB database metrics.
* `redis` enables the collection of Redis client/server database metrics.
* `sql` enables the collection of SQL database client call metrics.

`extra_resource_labels` is a list of OTEL resource labels, supplied through the `OTEL_RESOURCE_ATTRIBUTES` environment variable 
on the service, that you want to include on the `target_info` metric.

`extra_span_resource_labels` is a list of OTEL resource labels, supplied through the `OTEL_RESOURCE_ATTRIBUTES` environment variable 
on the service, that you want to include on the span metrics. The default list includes:

* `k8s.cluster.name`
* `k8s.namespace.name` 
* `service.version`
* `deployment.environment`

The default list of `extra_span_resource_labels` is set to match the defaults chosen by Application Observability plugin in 
Grafana Cloud.

#### `buckets`

The `buckets` block configures explicit histogram bucket boundaries for Prometheus metrics.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `duration_histogram` | `list(number)` | Application request duration boundaries, in seconds. | `[]` | no |
| `gen_ai_client_operation_duration_histogram` | `list(number)` | GenAI client operation duration boundaries, in seconds. | `[]` | no |
| `gen_ai_client_token_usage_histogram` | `list(number)` | GenAI token usage boundaries, in tokens. | `[]` | no |
| `jvm_gc_duration_histogram` | `list(number)` | JVM garbage collection duration boundaries, in seconds. | `[]` | no |
| `request_size_histogram` | `list(number)` | HTTP request body-size boundaries, in bytes. | `[]` | no |
| `response_size_histogram` | `list(number)` | HTTP response body-size boundaries, in bytes. | `[]` | no |
| `stat_tcp_rtt_histogram` | `list(number)` | TCP round-trip time boundaries, in seconds. | `[]` | no |
| `v8js_gc_duration_histogram` | `list(number)` | Node.js V8 garbage collection duration boundaries, in seconds. | `[]` | no |

An empty list uses the default boundaries defined in Beyla.
For `jvm_gc_duration_histogram`, the default boundaries are `[0.01, 0.1, 1, 10]` seconds.
JVM GC duration metrics require `application_runtime` in `metrics.features` and the Java agent enabled.
For `v8js_gc_duration_histogram`, the default boundaries are `[0.005, 0.01, 0.025, 0.05, 0.075, 0.1, 0.25, 0.5, 0.75, 1, 2.5, 5, 7.5, 10]` seconds.
Node.js V8 GC duration metrics require `application_runtime` in `metrics.features` and Node.js instrumentation enabled.

#### `native_histogram`

The `native_histogram` block configures Prometheus native histograms.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `bucket_factor` | `number` | Growth factor between two buckets. | `1.1` | no |
| `max_bucket_number` | `number` | Maximum number of buckets for each histogram. | `100` | no |
| `min_reset_duration` | `duration` | Minimum time between two histogram resets. | `"1h"` | no |

#### `network` metrics

The `network` block configures network metrics options for Beyla. You must append `network` to the `features` list in the `metrics` block to enable network metrics.

| Name                   | Type           | Description                                                           | Default           | Required |
|------------------------|----------------|-----------------------------------------------------------------------|-------------------|----------|
| `agent_ip_iface`       | `string`       | Network interface to get agent IP from.                               | `"external"`      | no       |
| `agent_ip_type`        | `string`       | Type of IP address to use.                                            | `"any"`           | no       |
| `agent_ip`             | `string`       | Allows overriding the reported `beyla.ip` attribute on each metric.   | `""`              | no       |
| `cache_active_timeout` | `duration`     | Timeout for active flow cache entries.                                | `"5s"`            | no       |
| `cache_max_flows`      | `int`          | Maximum number of flows to cache.                                     | `5000`            | no       |
| `cidrs`                | `list(string)` | List of CIDR ranges to monitor.                                       | `[]`              | no       |
| `deduper`              | `string`       | Strategy that removes duplicate flows.                                | `"first_come"`     | no       |
| `deduper_fc_ttl`       | `duration`     | Time that the `first_come` deduper keeps a flow entry.                | Twice `cache_active_timeout`.     | no       |
| `direction`            | `string`       | Direction of traffic to monitor.                                      | `"both"`          | no       |
| `enable`               | `bool`         | Deprecated. Add `network` to `metrics.features` instead.              | `false`           | no       |
| `exclude_interfaces`   | `list(string)` | List of network interfaces to exclude from monitoring.                | `["lo"]`          | no       |
| `exclude_protocols`    | `list(string)` | List of protocols to exclude from monitoring.                         | `[]`              | no       |
| `guess_ports`          | `string`       | Method that guesses which port of a flow is the server port.          | `"disable"`     | no       |
| `interfaces`           | `list(string)` | List of network interfaces to monitor.                                | `[]`              | no       |
| `listen_interfaces`    | `string`       | Method that finds new network interfaces.                             | `"watch"`     | no       |
| `listen_poll_period`   | `duration`     | Interval between interface checks when `listen_interfaces` is `poll`. | `"10s"`     | no       |
| `print_flows`          | `bool`         | Print each flow to standard output for debugging.                     | `false`           | no       |
| `protocols`            | `list(string)` | List of protocols to monitor.                                         | `[]`              | no       |
| `sampling`             | `int`          | Sampling rate for network metrics.                                    | `0` (disabled)    | no       |
| `source`               | `string`       | Linux Kernel feature used to source the network events Beyla reports. | `"socket_filter"` | no       |

You can set `source` to `socket_filter` or `tc`.

* `socket_filter` is used as an event source.
   Beyla installs an eBPF Linux socket filter to capture the network events.
* `tc` is used as a kernel module.
   Beyla uses the Linux Traffic Control ingress and egress filters to capture the network events, in a direct action mode.

You can set `agent_ip_iface` to `external` (default), `local`, or `name:<interface name>`, for example `name:eth0`.

You can set `agent_ip_type` to `ipv4`, `ipv6`, or `any` (default).

`protocols` and `exclude_protocols` are defined in the Linux enumeration of [Standard well-defined IP protocols](https://elixir.bootlin.com/linux/v6.8.7/source/include/uapi/linux/in.h#L28), and can be:

{{< column-list >}}

* `AH`
* `BEETPH`
* `COMP`
* `DCCP`
* `EGP`
* `ENCAP`
* `ESP`
* `ETHERNET`
* `GRE`
* `ICMP`
* `IDP`
* `IGMP`
* `IP`
* `IPIP`
* `IPV6`
* `L2TP`
* `MPLS`
* `MTP`
* `PIM`
* `PUP`
* `RAW`
* `RSVP`
* `SCTP`
* `TCP`
* `TP`
* `UDP`
* `UDPLITE`

{{< /column-list >}}

You can set `direction` to `ingress`, `egress`, or `both` (default).

`deduper` can be `first_come` or `none`.
`first_come` keeps the first flow that Beyla sees and drops later duplicates.

`guess_ports` can be `ordinal` or `disable`.

`listen_interfaces` can be `watch` or `poll`.
`watch` reacts to interface changes, and `poll` checks the interfaces every `listen_poll_period`.

`print_flows` can produce a large volume of output.
Use it only for debugging.

`sampling` defines the rate at which packets should be sampled and sent to the target collector. For example, if you set it to 100, one out of 100 packets, on average, are sent to the target collector.

##### `geo_ip`

The `geo_ip` block decorates network flows with geographic and autonomous system data from IP address databases.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_expiry` | `duration` | Time after which a cached lookup expires. | `"1h"` | no |
| `cache_len` | `number` | Maximum number of cached lookups. | `512` | no |

The `geo_ip` block contains the `ipinfo` and `maxmind` blocks.
Configure one database provider.

###### `ipinfo`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `path` | `string` | Path to the IPinfo database file. | `""` | no |

###### `maxmind`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `asn_path` | `string` | Path to the MaxMind ASN database file. | `""` | no |
| `country_path` | `string` | Path to the MaxMind country database file. | `""` | no |

##### `reverse_dns`

The `reverse_dns` block decorates network flows with host names from reverse DNS lookups.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_expiry` | `duration` | Time after which a cached lookup expires. | `"1h"` | no |
| `cache_len` | `number` | Maximum number of cached lookups. | `256` | no |
| `type` | `string` | Lookup method. Valid values: `"none"`, `"local"`, `"ebpf"`. | `"none"` | no |

### `routes`

The `routes` block configures the routes to match HTTP paths into user-provided HTTP routes.

| Name                           | Type           | Description                                                                              | Default       | Required |
|--------------------------------|----------------|------------------------------------------------------------------------------------------|---------------|----------|
| `ignore_mode`                  | `string`       | The mode to use when ignoring patterns.                                                  | `""`          | no       |
| `ignored_patterns`             | `list(string)` | List of provided URL path patterns to ignore from `http.route` trace/metric property.    | `[]`          | no       |
| `patterns`                     | `list(string)` | List of provided URL path patterns to set the `http.route` trace/metric property.        | `[]`          | no       |
| `unmatched`                    | `string`       | Specifies what to do when a trace HTTP path doesn't match any of the `patterns` entries. | `"heuristic"` | no       |
| `wildcard_char`                | `string`       | Character to use as wildcard in patterns.                                                | `"*"`         | no       |
| `max_path_segment_cardinality` | `number`       | Maximum allowed path segment cardinality (per service) for the heuristic matcher.        | `10`          | no       |

`ignore_mode` properties are:

* `all` discards metrics and traces matching the `ignored_patterns`.
* `metrics` discards only the metrics that match the `ignored_patterns`. No trace events are ignored.
* `traces` discards only the traces that match the `ignored_patterns`. No metric events are ignored.

`patterns` and `ignored_patterns` are a list of patterns which a URL path with specific tags which allow for grouping path segments (or ignored them).
The matcher tags can be in the `:name` or `{name}` format.

`unmatched` properties are:

* `heuristic` automatically derives the `http.route` field property from the path value based on the following rules:
  * Any path components that have numbers or characters outside of the ASCII alphabet (or `-` and _), are replaced by an asterisk `*`.
  * Any alphabetical components that don't look like words are replaced by an asterisk `*`.
* `path` copies the `http.route` field property to the path value.
  {{< admonition type="caution" >}}
  This property could lead to a cardinality explosion on the ingester side.
  {{< /admonition >}}
* `unset` leaves the `http.route` property as unset.
* `wildcard` sets the `http.route` field property to a generic asterisk-based `/**` value.

### `injector`

The `injector` block configures the Beyla SDK injection feature, which automatically instruments services by injecting OpenTelemetry SDKs without requiring eBPF.

| Name                     | Type           | Description                                                                                     | Default | Required |
|--------------------------|----------------|-------------------------------------------------------------------------------------------------|---------|----------|
| `disable_auto_restart`   | `bool`         | Disable automatic restart of instrumented services after SDK injection.                         | `false` | no       |
| `enabled_sdks`           | `list(string)` | List of enabled SDK auto-instrumentations. Use it to limit which language instrumentations run. | `[]`    | no       |
| `exporter_otlp_endpoint` | `string`       | Override for the OTLP endpoint that injected SDKs use to export telemetry.                       | `""`    | no       |
| `exporter_otlp_protocol` | `string`       | OTLP protocol that injected SDKs use to export telemetry, for example `http/protobuf` or `grpc`.| `""`    | no       |
| `image_version`          | `string`       | OCI image version to inject.                                                                     | `""`    | no       |
| `trace_propagators`      | `list(string)` | Context propagation formats for injected SDKs, for example `["tracecontext", "baggage"]`.       | `[]`    | no       |

`enabled_sdks` accepts the following values: `java`, `dotnet`, `nodejs`, `python`, `ruby`.
When the list is empty, Beyla enables all five SDK instrumentations by default.

`exporter_otlp_endpoint` overrides the OTLP endpoint that injected SDKs use to export telemetry, for cases where Beyla isn't configured to export traces. When set, it overrides the global OTLP endpoint for SDK-injected services.

`trace_propagators` common values are `tracecontext`, `baggage`, `b3`, `b3multi`, `jaeger`, and `xray`.

It contains the following blocks:

#### `webhook`

The `webhook` block delegates SDK injection to an external mutating webhook controller or operator instead of Beyla handling it directly.

| Name                       | Type     | Description                                                                | Default | Required |
|----------------------------|----------|----------------------------------------------------------------------------|---------|----------|
| `external_deployment_name` | `string` | Name of the external controller or operator that handles SDK injection.    | `""`    | no       |

#### `otel_exported_signals`

The `otel_exported_signals` block configures which telemetry signals the injected SDK exports through OTLP.
Injected SDKs can only export through OTLP, not Prometheus scraping.

| Name      | Type   | Description                               | Default | Required |
|-----------|--------|-------------------------------------------|---------|----------|
| `logs`    | `bool` | Enable log export from injected SDKs.     | `false` | no       |
| `metrics` | `bool` | Enable metric export from injected SDKs.  | `true`  | no       |
| `traces`  | `bool` | Enable trace export from injected SDKs.   | `true`  | no       |

#### `resources`

The `resources` block configures resource attributes attached to telemetry emitted by injected SDKs.

| Name                                     | Type          | Description                                                                                                       | Default | Required |
|------------------------------------------|---------------|-------------------------------------------------------------------------------------------------------------------|---------|----------|
| `add_k8s_ip_attribute`                   | `bool`        | Set the `k8s.pod.ip` resource attribute from the Kubernetes downward API (`status.podIP`).                        | `false` | no       |
| `add_k8s_uid_attributes`                 | `bool`        | Add Kubernetes UID attributes, for example `k8s.deployment.uid`, to the resource.                                 | `false` | no       |
| `attributes`                             | `map(string)` | Map of additional resource attributes to add, for example `{environment = "production"}`.                         | `{}`    | no       |
| `use_k8s_labels_for_resource_attributes` | `bool`        | Use common Kubernetes labels as resource attributes, for example `app.kubernetes.io/name` as `service.name`.      | `false` | no       |

### `stats`

The `stats` block configures stats observability options for Beyla. You must append `stats` to the `features` list in the `metrics` block to enable stats collection.

| Name             | Type           | Description                                                                       | Default      | Required |
|------------------|----------------|-----------------------------------------------------------------------------------|--------------|----------|
| `agent_ip`       | `string`       | Overrides the reported agent IP address in stats records.                         | `""`         | no       |
| `agent_ip_iface` | `string`       | Network interface to obtain the agent IP from.                                    | `"external"` | no       |
| `agent_ip_type`  | `string`       | Type of IP address to use.                                                        | `"any"`      | no       |
| `cidrs`          | `list(string)` | List of CIDR ranges used to decorate `src.cidr` and `dst.cidr` attributes.        | `[]`         | no       |
| `print_stats`    | `bool`         | Print stats records to stdout for debugging.                                      | `false`      | no       |

You can set `agent_ip_iface` to `external` (default), `local`, or `name:<interface name>`, for example `name:eth0`.

You can set `agent_ip_type` to `ipv4`, `ipv6`, or `any` (default).

The `stats` block contains the following blocks:

##### `geo_ip stats`

The `geo_ip` block decorates stats records with geographic and autonomous system data from IP address databases.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_expiry` | `duration` | Time after which a cached lookup expires. | `"1h"` | no |
| `cache_len` | `number` | Maximum number of cached lookups. | `512` | no |

The `geo_ip` block contains the `ipinfo` and `maxmind` blocks.
Configure one database provider.

###### `ipinfo stats`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `path` | `string` | Path to the IPinfo database file. | `""` | no |

###### `maxmind stats`

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `asn_path` | `string` | Path to the MaxMind ASN database file. | `""` | no |
| `country_path` | `string` | Path to the MaxMind country database file. | `""` | no |

##### `reverse_dns stats`

The `reverse_dns` block decorates stats records with host names from reverse DNS lookups.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_expiry` | `duration` | Time after which a cached lookup expires. | `"1h"` | no |
| `cache_len` | `number` | Maximum number of cached lookups. | `256` | no |
| `type` | `string` | Lookup method. Valid values: `"none"`, `"local"`, `"ebpf"`. | `"none"` | no |

### `javaagent`

The `javaagent` block configures the Java agent.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `attach_timeout` | `duration` | Time that Beyla waits for the agent to attach to a Java process. | `"45s"` | no |
| `debug` | `bool` | Enable debug logs of the Java agent. | `false` | no |
| `debug_instrumentation` | `bool` | Enable debug logs of the Java agent instrumentation. | `false` | no |
| `enabled` | `bool` | Enable the Java agent. | `true` | no |

### `rust`

The `rust` block configures Rust Tokio task tracking.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable Rust Tokio task tracking. | `false` | no |

### `nodejs`

The `nodejs` block configures Node.js agent injection.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `enabled` | `bool` | Enable Node.js agent injection. | `true` | no |
| `manual_spans` | `bool` | Capture spans created through the OpenTelemetry API when no SDK is registered. | `false` | no |

`manual_spans` requires agent injection and Node.js 14 or later.

### `internal_metrics`

The `internal_metrics` block configures Beyla internal metrics.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `bpf_metric_scrape_interval` | `duration` | Interval for collecting internal eBPF metrics. | `"15s"` | no |
| `exporter` | `string` | Exporter for internal metrics: `prometheus`, `otel`, or `disabled`. | `"prometheus"` | no |

The `otel` exporter requires `output.metrics`.

#### `avoided_services`

The `avoided_services` block controls the internal metric for services excluded from instrumentation.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `disabled` | `bool` | Disable the avoided-services metric. | `false` | no |
| `limit` | `number` | Maximum number of series, including the overflow series. | `2000` | no |

Set `limit = 0` to use the OpenTelemetry default metric cardinality limit.

### `jvm_runtime_metrics`

The `jvm_runtime_metrics` block configures collection of JVM runtime metrics, such as heap usage, garbage collection, and thread counts, from instrumented Java processes. You must append `application_runtime` to the `features` list in the `metrics` block to enable JVM runtime metrics.

| Name                | Type       | Description                                                           | Default | Required |
|---------------------|------------|-----------------------------------------------------------------------|---------|----------|
| `enabled`           | `bool`     | Deprecated. Add `application_runtime` to `metrics.features` instead.  | `false` | no  
| `sampling_interval` | `duration` | How often to sample JVM runtime metrics.                              | `""`    | no       |

When `sampling_interval` is unset, Beyla uses its own default interval.

{{< admonition type="note" >}}
The `enabled` attribute is deprecated and has no effect. Add `application_runtime` to `metrics.features` instead.
{{< /admonition >}}

### `dotnet_runtime_metrics`

The `dotnet_runtime_metrics` block configures collection of .NET runtime metrics from instrumented processes.
Add `application_runtime` to `metrics.features` to enable collection.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `sampling_interval` | `duration` | Collection interval requested from .NET runtime event counters and delay before reconnecting after a collection session ends. | `"1s"` | no |
| `timeout` | `duration` | Timeout for diagnostic IPC setup and collection session shutdown. | `"10s"` | no |

Unset or zero values use the defaults defined in Beyla.

### `cloud_metadata`

The `cloud_metadata` block configures cloud inventory refreshes and overrides automatically detected cloud metadata.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cluster_name` | `string` | Overrides the detected cloud cluster name. | `""` | no |
| `refresh_interval` | `duration` | How often Beyla refreshes the cloud inventory used for service name resolution. | `"30s"` | no |
| `region` | `string` | Overrides the detected cloud region. | `""` | no |

Empty values use automatically detected metadata.
An unset or zero `refresh_interval` uses the default defined in Beyla.

`refresh_interval` applies to the `ecs`, `gce`, and `azure` name resolver sources.
It replaces the deprecated `name_resolver` > `ecs` > `refresh_interval` argument.
You can't set both.

#### `route53`

The `route53` block configures how Beyla discovers Amazon Route 53 records for the `route53` name resolver source.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `hosted_zone_ids` | `list(string)` | Restricts discovery to these hosted zones. | `[]` | no |
| `refresh_interval` | `duration` | How often Beyla polls Route 53, independently of the other cloud sources. | `"5m"` | no |

When `hosted_zone_ids` is empty, Beyla discovers the public zones of the account and the private zones associated with the detected VPC.
Beyla reads the A and AAAA records from those zones, and skips alias records, CNAME records, and wildcard names.
An unset or zero `refresh_interval` uses the default defined in Beyla.

### `name_resolver`

The `name_resolver` block configures how Beyla resolves service names.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_expiry` | `duration` | Lifetime of cached IP-to-hostname entries. | `"5m"` | no |
| `cache_len` | `int` | Maximum number of cached IP-to-hostname entries. | `1024` | no |
| `sources` | `list(string)` | Backends for resolving service names. | `["k8s", "rdns"]` | no |

`sources` accepts `azure`, `dns`, `ecs`, `gce`, `k8s`, `kube`, `kubernetes`, `rdns`, and `route53`.
The values `k8s`, `kube`, and `kubernetes` select the same Kubernetes resolver.
An empty list uses the default sources defined in Beyla.
Setting `sources` replaces the default sources, so include `k8s` and `rdns` to keep them.
Unset or zero cache values use the defaults defined in Beyla.

The cloud sources work only when Beyla detects the matching cloud environment:

* `ecs` resolves Amazon ECS task IP addresses. It requires the `ecs:ListTasks` and `ecs:DescribeTasks` permissions.
* `route53` resolves IP addresses from Amazon Route 53 A and AAAA records. It requires detected EC2 metadata and the `route53:ListResourceRecordSets` permission. Configure it in the [`route53`](#route53) block.
* `gce` resolves Google Compute Engine VM addresses to managed instance group names. It requires the `compute.instanceGroupManagers.list`, `compute.instanceGroupManagers.get`, and `compute.instances.get` permissions, for example through the [Compute Viewer role][].
* `azure` resolves Azure VM addresses to scale set names. It requires read access to the VM, scale set, and network interface inventories, for example through the [Azure Reader role][]. Beyla doesn't use this source when it detects Kubernetes.

When both `ecs` and `route53` resolve the same IP address, Beyla uses the ECS name.
The `cloud_metadata` block lets you override automatic cluster and region detection, and sets how often Beyla refreshes the cloud inventory.

For example, this configuration adds ECS resolution while retaining the default sources:

```alloy
cloud_metadata {
  refresh_interval = "30s"
}

name_resolver {
  sources = ["k8s", "rdns", "ecs"]
}
```

#### `azure`

The `azure` block sets the Azure scope that the `azure` source queries.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `resource_group` | `string` | Resource group that contains the scale sets. | `""` | no |
| `subscription_id` | `string` | Azure subscription to query. | `""` | no |

Empty values use the subscription and resource group detected from Azure metadata.
Beyla authenticates with the default Azure credential chain.

#### `ecs`

{{< admonition type="caution" >}}
The `ecs` block is deprecated.
Set `refresh_interval` in the [`cloud_metadata`](#cloud_metadata) block instead.
{{< /admonition >}}

The `ecs` block configures ECS service name resolution.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `refresh_interval` | `duration` | Deprecated. How often Beyla refreshes the ECS task inventory. | `"30s"` | no |

{{< param "PRODUCT_NAME" >}} passes `refresh_interval` to Beyla as `cloud_metadata` > `refresh_interval`, which also applies to the `gce` and `azure` sources.

#### `gce`

The `gce` block sets the Google Compute Engine scope that the `gce` source queries.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `endpoint` | `string` | Overrides the Compute Engine API base URL, for example to use a proxy or an emulator. | `""` | no |
| `project_id` | `string` | Compute Engine project to query. | `""` | no |
| `zone` | `string` | Zone that contains the managed instance groups. | `""` | no |

Empty `project_id` and `zone` values use the project and zone detected from GCE metadata.
An empty `endpoint` uses the Google Compute Engine API.
Beyla authenticates with application default credentials.

### `peer_metadata`

The `peer_metadata` block configures Beyla instances to exchange metadata about the services they instrument.
Beyla uses this metadata to name the service at the other end of a connection in traces and service graph metrics.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `cache_ttl` | `duration` | How long Beyla keeps the metadata fetched from a peer. | `"1m"` | no |
| `caller_ttl` | `duration` | How long Beyla remembers a client that called one of its services. | `"1m"` | no |
| `enabled` | `bool` | Enable the peer metadata exchange. | `false` | no |
| `listen_address` | `string` | IP address to serve the metadata on. | `""` | no |
| `max_cache_bytes` | `int` | Maximum size of the metadata cached from all peers, in bytes. | `67108864` | no |
| `max_caller_entries` | `int` | Maximum number of clients that Beyla remembers. | `16384` | no |
| `max_concurrent` | `int` | Maximum number of peers that Beyla fetches metadata from at the same time. | `8` | no |
| `max_peers` | `int` | Maximum number of peers that Beyla tracks. | `1024` | no |
| `max_response_bytes` | `int` | Maximum size of the metadata that Beyla accepts from one peer, in bytes. | `1048576` | no |
| `mode` | `string` | How Beyla exchanges metadata. Accepts `"peer"` or `"central"`. | `"peer"` | no |
| `peer_cidrs` | `list(string)` | Networks that peers can connect from and that Beyla fetches metadata from. | `[]` | no |
| `port` | `int` | TCP port to serve the metadata on, and to fetch it from on peers. | `8998` | no |
| `refresh_interval` | `duration` | How often Beyla fetches metadata from its peers. | `"10s"` | no |
| `request_timeout` | `duration` | Timeout for fetching metadata from a peer. | `"2s"` | no |
| `token` | `secret` | Bearer token that peers must present. | `""` | no |

Unset or zero values use the defaults defined in Beyla.

In `peer` mode, each Beyla instance serves its list of instrumented services and fetches metadata directly from its peers.
Every instance in the exchange must use the same `port`, `token`, and TLS settings.
When you enable the exchange, Beyla opens a TCP listener on `port`. An empty `listen_address` listens on all interfaces.

In `central` mode, Beyla publishes and fetches metadata through the service at [`central.address`][peer_metadata central].

`peer_cidrs` accepts networks in CIDR notation, for example `10.0.0.0/16`.
Beyla rejects requests from addresses outside these networks, and only fetches metadata from addresses inside them.
When `peer_cidrs` is empty, Beyla uses the private networks, `10.0.0.0/8`, `172.16.0.0/12`, `192.168.0.0/16`, and `fc00::/7`, that contain an address of a local network interface.

`max_cache_bytes` must be at least `max_response_bytes`.

`token` requires TLS, so the token isn't sent in clear text.
{{< param "PRODUCT_NAME" >}} doesn't include the token in its logs.

The following example exchanges metadata over TLS within one network, and requires a token:

```alloy
peer_metadata {
  enabled    = true
  peer_cidrs = ["10.0.0.0/16"]
  token      = sys.env("<BEYLA_PEER_TOKEN>")

  tls {
    enabled   = true
    cert_file = "/etc/beyla/tls.crt"
    key_file  = "/etc/beyla/tls.key"
    ca_file   = "/etc/beyla/ca.crt"
  }
}
```

Replace _`<BEYLA_PEER_TOKEN>`_ with the name of the environment variable that holds the token.

#### `central`

The `central` block configures the connection to the central metadata service.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `address` | `string` | Host and port of the metadata service, for example `metadata:8999`. Required when `peer_metadata.enabled` is `true` and `mode` is `"central"`. | `""` | no |

#### `tls`

The `tls` block configures TLS for connections to peers or the central metadata service.

| Name | Type | Description | Default | Required |
|------|------|-------------|---------|----------|
| `ca_file` | `string` | Path to the CA certificates that verify the peer certificates. | `""` | no |
| `cert_file` | `string` | Path to the certificate that Beyla serves. | `""` | no |
| `enabled` | `bool` | Enable TLS. | `false` | no |
| `key_file` | `string` | Path to the private key of `cert_file`. | `""` | no |
| `server_name` | `string` | Name that peer certificates must be valid for. | `""` | no |

When you enable TLS in `peer` mode, you must also set `cert_file` and `key_file`.
An empty `ca_file` verifies peer certificates with the system certificate pool.
An empty `server_name` verifies the certificate against the host that Beyla connects to.

## Exported fields

The following fields are exported and can be referenced by other components.

| Name      | Type                | Description                                                                         |
|-----------|---------------------|-------------------------------------------------------------------------------------|
| `targets` | `list(map(string))` | The targets that can be used to collect metrics of instrumented services with eBPF. |

For example, the `targets` can either be passed to a `discovery.relabel` component to rewrite the targets' label sets or to a `prometheus.scrape` component that collects the exposed metrics.

The exported targets use the configured [in-memory traffic][] address specified by the [run command][].

## Component health

`beyla.ebpf` is only reported as unhealthy if given an invalid configuration.

## Debug information

`beyla.ebpf` doesn't expose any component-specific debug information.

## Observability considerations

`beyla.ebpf` runs Beyla as a separate child process.
This isolates failures in Beyla from {{< param "PRODUCT_NAME" >}} but changes how {{< param "PRODUCT_NAME" >}} exposes resource usage and profile data.

### Configuration updates

{{< param "PRODUCT_NAME" >}} applies compatible discovery and trace sampling changes to the running Beyla process without restarting it.
When the selected services change, Beyla instruments newly selected services, stops instrumenting services that are no longer selected, and keeps instrumenting the rest.

You can change the global `traces` > `sampler` or a per-service `sampler` in `discovery` > `instrument` or the deprecated `services` block without restarting Beyla.
This includes changing the sampler name or ratio, adding an override, and removing an override to restore the inherited sampler.
Global sampler changes also apply without a restart when `instrument_all_local` is enabled.

Other changes still require a restart, including changes to `survey`, output consumers, and settings such as a selected service's name, namespace, routes, exports, or metric features.
With `instrument_all_local` enabled, changes other than the global sampler require a restart.
If Beyla can't apply an update to the running process, {{< param "PRODUCT_NAME" >}} restarts it with the new configuration.

### Resource metrics

{{< param "PRODUCT_NAME" >}} exposes process-level metrics for the Beyla process under the same name as its own, with a `subprocess="beyla"` label:

```promql
alloy_resources_process_resident_memory_bytes                    # {{< param "PRODUCT_NAME" >}} process only
alloy_resources_process_resident_memory_bytes{subprocess="beyla"} # Beyla subprocess only
```

If you use `alloy_resources_process_*` to approximate total container resource usage, the metrics include only the {{< param "PRODUCT_NAME" >}} process.
To get the combined figure for both processes, sum across the label:

```promql
sum without(subprocess) (alloy_resources_process_resident_memory_bytes)
```

For container-level limits and OOM monitoring, prefer `kubelet`/cAdvisor metrics such as `container_memory_working_set_bytes`, which already account for every process in the container.

### Profiling

The {{< param "PRODUCT_NAME" >}} `/debug/pprof/*` endpoints reflect goroutines, allocations, and CPU from the {{< param "PRODUCT_NAME" >}} process only.
Beyla exposes profile data on its own HTTP port.
You can reach it through the component's reverse-proxy URL, for example:

```
<alloy>/api/v0/component/beyla.ebpf.<LABEL>/debug/pprof/heap
```

When you enable profiling for {{< param "PRODUCT_NAME" >}}, Beyla also exposes pprof endpoints.
The toggle is the `--server.http.enable-pprof` flag, which defaults to `true`.
If you set it to `false`, the proxied URL returns 404, which matches how the {{< param "PRODUCT_NAME" >}} `/debug/pprof/*` endpoints behave.
Beyla doesn't have a separate switch.

Each `beyla.ebpf` component instance has its own pprof URL scoped by component ID.
If you define multiple instances, such as `beyla.ebpf.foo` and `beyla.ebpf.bar`, each one is reachable at its own component path without extra configuration.

To capture Beyla profile data in continuous-profiling pipelines, scrape the component's proxied pprof URL in addition to the {{< param "PRODUCT_NAME" >}} pprof endpoints.
A scrape job that targets only the {{< param "PRODUCT_NAME" >}} pprof endpoints captures only the {{< param "PRODUCT_NAME" >}} profile.

## Examples

The following examples show you how to collect metrics, logs, and traces from `beyla.ebpf`.

### Metrics

This example uses a [`prometheus.scrape` component][scrape] to collect metrics from `beyla.ebpf` of the specified port:

```alloy
beyla.ebpf "default" {
  discovery {
    instrument {
      open_ports = <OPEN_PORT>
    }
  }

  metrics {
    features = [
     "application", 
    ]
  }
}

prometheus.scrape "beyla" {
  targets = beyla.ebpf.default.targets
  honor_labels = true // required to keep job and instance labels
  forward_to = [prometheus.remote_write.demo.receiver]
}

prometheus.remote_write "demo" {
  endpoint {
    url = <PROMETHEUS_REMOTE_WRITE_URL>

    basic_auth {
      username = <USERNAME>
      password = <PASSWORD>
    }
  }
}
```

#### Kubernetes

This example gets metrics from `beyla.ebpf` for the specified namespace and Pods running in a Kubernetes cluster:

```alloy
beyla.ebpf "default" {
  discovery {
    instrument {
     kubernetes {
      namespace = "<NAMESPACE>"
      pod_name = "<POD_NAME>"
     }
    }
  }
  metrics {
    features = [
     "application", 
    ]
  }
}

prometheus.scrape "beyla" {
  targets = beyla.ebpf.default.targets
  honor_labels = true // required to keep job and instance labels
  forward_to = [prometheus.remote_write.demo.receiver]
}

prometheus.remote_write "demo" {
  endpoint {
    url = <PROMETHEUS_REMOTE_WRITE_URL>

    basic_auth {
      username = <USERNAME>
      password = <PASSWORD>
    }
  }
}
```

Replace the following:

* _`<OPEN_PORT>`_: The port of the running service for Beyla automatically instrumented with eBPF.
* _`<NAMESPACE>`_: The namespaces of the applications running in a Kubernetes cluster.
* _`<POD_NAME>`_: The name of the Pods running in a Kubernetes cluster.
* _`<PROMETHEUS_REMOTE_WRITE_URL>`_: The URL of the Prometheus remote_write-compatible server to send metrics to.
* _`<USERNAME>`_: The username to use for authentication to the `remote_write` API.
* _`<PASSWORD>`_: The password to use for authentication to the `remote_write` API.

### Go exception logs

This example captures panics and formatted errors from Go services that listen on the specified port and forwards them through an OpenTelemetry logs pipeline:

```alloy
beyla.ebpf "default" {
  discovery {
    instrument {
      open_ports = "<OPEN_PORT>"
    }
  }

  exceptions {
    enabled = true
    go {
      panics = true
      formatted_errors = true
    }
  }

  output {
    logs = [otelcol.processor.batch.default.input]
  }
}

otelcol.processor.batch "default" {
  output {
    logs = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = "<OTLP_ENDPOINT>"
  }
}
```

Replace the following:

* _`<OPEN_PORT>`_: The port of your Go service.
* _`<OTLP_ENDPOINT>`_: The HTTP endpoint of your OpenTelemetry Collector.


### Traces

This example gets traces from `beyla.ebpf` and forwards them to `otlp`:

```alloy
beyla.ebpf "default" {
  discovery {
    instrument {
      open_ports = <OPEN_PORT>
    }
  }
  output {
    traces = [otelcol.processor.batch.default.input]
  }
}

otelcol.processor.batch "default" {
  output {
    traces  = [otelcol.exporter.otlphttp.default.input]
  }
}

otelcol.exporter.otlphttp "default" {
  client {
    endpoint = sys.env("<OTLP_ENDPOINT>")
  }
}
```

Replace the following:

* _`<OPEN_PORT>`_: The port of the running service for Beyla automatically instrumented with eBPF.
* _`<OTLP_ENDPOINT>`_: The endpoint of the OpenTelemetry Collector to send traces to.

[Grafana Beyla]: https://github.com/grafana/beyla
[eBPF website]: https://ebpf.io/
[in-memory traffic]: ../../../../get-started/components/component-controller/#in-memory-traffic
[run command]: ../../../cli/run/
[scrape]: ../../prometheus/prometheus.scrape/
[Distributed traces with Beyla]: /docs/beyla/latest/distributed-traces/
[Beyla exported metrics]: /docs/beyla/latest/metrics/
[Beyla capabilities]: https://grafana.com/docs/beyla/latest/security/#list-of-capabilities-required-by-beyla
[Unconfined AppArmor profile]: https://kubernetes.io/docs/tutorials/security/apparmor/#securing-a-pod
[Compute Viewer role]: https://docs.cloud.google.com/iam/docs/roles-permissions/compute#compute.viewer
[Azure Reader role]: https://learn.microsoft.com/en-us/azure/role-based-access-control/built-in-roles/general#reader

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`beyla.ebpf` can accept arguments from the following components:

- Components that export [OpenTelemetry `otelcol.Consumer`](../../../compatibility/#opentelemetry-otelcolconsumer-exporters)

`beyla.ebpf` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
