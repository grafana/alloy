---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.exporter.windows/
aliases:
  - ../prometheus.exporter.windows/ # /docs/alloy/latest/reference/components/prometheus.exporter.windows/
description: Learn about prometheus.exporter.windows
labels:
  stage: general-availability
  products:
    - oss
title: prometheus.exporter.windows
---

# `prometheus.exporter.windows`

The `prometheus.exporter.windows` component embeds the [`windows_exporter`][windows_exporter] which exposes a wide variety of hardware and OS metrics for Windows-based systems.

The `windows_exporter` itself comprises various _collectors_, which you can enable and disable as needed.

The available collectors depend on the [`windows_exporter`][windows_exporter] version embedded in your {{< param "PRODUCT_NAME" >}} release. If a documented collector isn't available:

1. Make sure you're using the latest {{< param "PRODUCT_NAME" >}} version.
1. Refer to the {{< param "PRODUCT_NAME" >}} release notes for component upgrades.
1. Upgrade {{< param "PRODUCT_NAME" >}} to a version that includes the collector.

For more information on available collectors, refer to the [Collectors list](#collectors-list).

{{< admonition type="tip" >}}
If a collector is available in the upstream [`windows_exporter`][windows_exporter] repository but isn't available in {{< param "PRODUCT_NAME" >}}, open a GitHub issue to request it.
{{< /admonition >}}

{{< admonition type="note" >}}
The `blacklist` and `whitelist` configuration arguments are deprecated but remain available for backwards compatibility.
Use the `include` and `exclude` arguments instead.
{{< /admonition >}}

{{< admonition type="warning" >}}
Starting with {{< param "PRODUCT_NAME" >}} v1.23.0, this component embeds `windows_exporter` v0.32.
This release renames many metrics and labels, and changes the units of some metrics.
Update your dashboards, recording rules, and alerts when you upgrade.
Refer to the upstream [upgrade guide][upgrade-0.32] for the full list of changes.

Some metrics keep their name but switch between a gauge and a counter.
A query that uses `rate()` on a metric that became a gauge returns wrong results.
Use these sections of the upgrade guide to find and handle those metrics:

- [Changed type, same name][upgrade-type-change] lists the metrics that keep their name but change type.
- [Renamed metrics][upgrade-renamed] lists the renamed metrics, including those that change type.
- [Load the compatibility recording rules][upgrade-rules] keeps most queries that use the v0.31 names working while you migrate.

[upgrade-0.32]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/upgrade/0.32.md
[upgrade-type-change]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/upgrade/0.32.md#changed-type-same-name
[upgrade-renamed]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/upgrade/0.32.md#renamed-metrics
[upgrade-rules]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/upgrade/0.32.md#2-load-the-compatibility-recording-rules

{{< /admonition >}}

[windows_exporter]: https://github.com/prometheus-community/windows_exporter/tree/{{< param "PROM_WIN_EXP_VERSION" >}}

{{< docs/shared lookup="reference/components/exporter-clustering-warning.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Usage

```alloy
prometheus.exporter.windows "<LABEL>" {
}
```

## Arguments

You can use the following arguments with `prometheus.exporter.windows`:

| Name                 | Type           | Description                   | Default                                                | Required |
| -------------------- | -------------- | ----------------------------- | ------------------------------------------------------ | -------- |
| `enabled_collectors` | `list(string)` | List of collectors to enable. | `["cpu","logical_disk","net","os","service","system"]` | no       |

`enabled_collectors` defines a hand-picked list of collectors to enable by default.
If you set this argument, the component disables any collectors not in the list.
Refer to the [Collectors list](#collectors-list) for the default set.

{{< admonition type="caution" >}}
To use any of the configuration blocks below, you must add the corresponding collector name to the `enabled_collectors` list.
For example, to use the `dns` block, you must include `"dns"` in your `enabled_collectors` list.
A block has no effect unless you enable its collector.
{{< /admonition >}}

## Blocks

You can use the following blocks with `prometheus.exporter.windows`.
Each block only takes effect if you include its corresponding collector in `enabled_collectors`.

{{< docs/alloy-config >}}

| Name                                       | Description                                                               | Required |
| ------------------------------------------ | ------------------------------------------------------------------------- | -------- |
| [`container`][container-block]             | Configures the `container` collector.                                     | no       |
| [`dfsr`][dfsr]                             | Configures the `dfsr` collector.                                          | no       |
| [`dhcp`][dhcp-block]                       | Configures the `dhcp` collector.                                          | no       |
| [`dns`][dns]                               | Configures the `dns` collector.                                           | no       |
| [`exchange`][exchange]                     | Configures the `exchange` collector.                                      | no       |
| [`file`][file-block]                       | Configures the `file` collector.                                          | no       |
| [`filetime`][filetime-block]               | Deprecated. Use `file` instead. Configures the `file` collector.          | no       |
| [`hyperv`][hyperv-block]                   | Configures the `hyperv` collector.                                        | no       |
| [`iis`][iis]                               | Configures the `iis` collector.                                           | no       |
| [`logical_disk`][logical_disk]             | Configures the `logical_disk` collector.                                  | no       |
| [`mscluster`][mscluster]                   | Configures the `mscluster` collector.                                     | no       |
| [`mssql`][mssql]                           | Configures the `mssql` collector.                                         | no       |
| [`netframework`][netframework]             | Configures the `netframework` collector.                                  | no       |
| [`net`][net]                               | Configures the `net` collector.                                           | no       |
| [`network`][network]                       | Configures the `network` collector.                                       | no       |
| [`performancecounter`][performancecounter] | Configures the `performancecounter` collector.                            | no       |
| [`physical_disk`][physical_disk]           | Configures the `physical_disk` collector.                                 | no       |
| [`printer`][printer]                       | Configures the `printer` collector.                                       | no       |
| [`process`][process]                       | Configures the `process` collector.                                       | no       |
| [`registry`][registry-block]               | Configures the `registry` collector.                                      | no       |
| [`scheduled_task`][scheduled_task-block]   | Configures the `scheduled_task` collector.                                | no       |
| [`service`][service]                       | Configures the `service` collector.                                       | no       |
| [`smb`][smb]                               | Deprecated. Add `"smb"` to [`enabled_collectors`][] instead.              | no       |
| [`smb_client`][smb_client]                 | Deprecated. Add `"smbclient"` to [`enabled_collectors`][] instead.        | no       |
| [`smtp`][smtp]                             | Configures the `smtp` collector.                                          | no       |
| [`storage_spaces`][storage_spaces-block]   | Configures the `storage_spaces` collector.                                | no       |
| [`tcp`][tcp]                               | Configures the `tcp` collector.                                           | no       |
| [`textfile`][textfile]                     | Configures the `textfile` collector.                                      | no       |
| [`text_file`][text_file]                   | (Deprecated: use `textfile` instead) Configures the `textfile` collector. | no       |
| [`time`][time]                             | Configures the `time` collector.                                          | no       |
| [`update`][update]                         | Configures the `update` collector.                                        | no       |
| [`wmi`][wmi-block]                         | Configures the `wmi` collector.                                           | no       |

[container-block]: #container
[dfsr]: #dfsr
[dhcp-block]: #dhcp
[dns]: #dns
[exchange]: #exchange
[file-block]: #file
[filetime-block]: #filetime
[hyperv-block]: #hyperv
[iis]: #iis
[logical_disk]: #logical_disk
[mscluster]: #mscluster
[mssql]: #mssql
[net]: #net
[netframework]: #netframework
[network]: #network
[performancecounter]: #performancecounter
[physical_disk]: #physical_disk
[printer]: #printer
[process]: #process
[registry-block]: #registry
[scheduled_task-block]: #scheduled_task
[service]: #service
[smb_client]: #smb_client
[smb]: #smb
[smtp]: #smtp
[textfile]: #textfile
[text_file]: #text_file-deprecated-use-textfile-instead
[tcp]: #tcp
[storage_spaces-block]: #storage_spaces
[time]: #time
[update]: #update
[wmi-block]: #wmi
[`enabled_collectors`](#arguments)

{{< /docs/alloy-config >}}

{{< admonition type="caution" >}}
The `text_file` block is deprecated as of {{< param "PRODUCT_NAME" >}} v1.11.0.
Use the `textfile` block to configure the `textfile` collector.
{{< /admonition >}}

{{< admonition type="note" >}}
The `msmq` block is deprecated as of {{< param "PRODUCT_NAME" >}} v1.9.0.
You can still include this block in your configuration files, but it has no effect.
{{< /admonition >}}

Windows exporter v0.32 rejects an unknown name in an `enabled_list` or `sources_enabled` attribute.
The component fails to start and reports the name.
In earlier versions, the exporter ignored a typo in these blocks and silently disabled that collector.

### `container`

| Name           | Type     | Description                                                        | Default                                   | Required |
| -------------- | -------- | ------------------------------------------------------------------ | ----------------------------------------- | -------- |
| `cri_endpoint` | `string` | The Container Runtime Interface (CRI) endpoint of the container runtime. | `"npipe:////./pipe/containerd-containerd"` | no       |

The `container` collector reads the Kubernetes `namespace`, `pod`, and `container` labels from the CRI endpoint.
Set `cri_endpoint` if containerd listens on a different named pipe.
On hosts without a CRI endpoint, the collector exports containers without Kubernetes labels.

### `dfsr`

| Name              | Type           | Description                              | Default                            | Required |
| ----------------- | -------------- | ---------------------------------------- | ---------------------------------- | -------- |
| `sources_enabled` | `list(string)` | A list of DFSR `Perflib` sources to use. | `["connection","folder","volume"]` | no       |

### `dhcp`

| Name           | Type           | Description                  | Default                              | Required |
| -------------- | -------------- | ---------------------------- | ------------------------------------ | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["server_metrics","scope_metrics"]` | no       |

The collectors specified by `enabled_list` can include the following:

- `scope_metrics`
- `server_metrics`

### `dns`

| Name           | Type           | Description                  | Default                    | Required |
| -------------- | -------------- | ---------------------------- | -------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["metrics", "wmi_stats"]` | no       |

### `exchange`

| Name           | Type           | Description                  | Default                                                                                                                                                                                     | Required |
| -------------- | -------------- | ---------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["ADAccessProcesses", "TransportQueues", "HttpProxy", "ActiveSync", "AvailabilityService", "OutlookWebAccess", "Autodiscover", "WorkloadManagement", "RpcClientAccess", "MapiHttpEmsmdb"]` | no       |

### `file`

| Name            | Type           | Description                                          | Default | Required |
| --------------- | -------------- | ---------------------------------------------------- | ------- | -------- |
| `file_patterns` | `list(string)` | A list of glob patterns that match files to monitor. | `[]`    | no       |

### `filetime`

{{< admonition type="caution" >}}
Starting with {{< param "PRODUCT_NAME" >}} v1.23.0, the `filetime` block is deprecated.
It will be removed in a future release.
`windows_exporter` v0.32 replaced the `filetime` collector with the `file` collector, and metrics with the prefix `windows_filetime` have the prefix `windows_file`.
Use the [`file`][file-block] block instead.
{{< /admonition >}}

The `filetime` block configures the `file` collector.

| Name            | Type           | Description                                          | Default | Required |
| --------------- | -------------- | ---------------------------------------------------- | ------- | -------- |
| `file_patterns` | `list(string)` | A list of glob patterns that match files to monitor. | `[]`    | no       |

### `hyperv`

| Name                                 | Type           | Description                                                                    | Default   | Required |
| ------------------------------------ | -------------- | ------------------------------------------------------------------------------ | --------- | -------- |
| `enabled_list`                       | `list(string)` | A list of collectors to use.                                                   | See below | no       |
| `virtual_hard_disk_refresh_interval` | `duration`     | How often the `virtual_hard_disk` collector reads the disks in the background. | `"5m"`    | no       |

The default value of `enabled_list` is every collector in the following list.
The collectors specified by `enabled_list` can include the following:

- `datastore`
- `dynamic_memory_balancer`
- `dynamic_memory_vm`
- `host`
- `hypervisor_logical_processor`
- `hypervisor_root_partition`
- `hypervisor_root_virtual_processor`
- `hypervisor_virtual_processor`
- `legacy_network_adapter`
- `replica_vm`
- `virtual_hard_disk`
- `virtual_machine_health_summary`
- `virtual_machine_vid_partition`
- `virtual_network_adapter`
- `virtual_network_adapter_drop_reasons`
- `virtual_smb`
- `virtual_storage_device`
- `virtual_switch`
- `vm_state`
- `wmi_health`

Windows exporter v0.32 added `host`, `replica_vm`, `virtual_hard_disk`, `vm_state`, and `wmi_health` to the default list.
To keep the v0.31 set of metrics, list the collectors you want in `enabled_list`.

### `iis`

| Name           | Type     | Description                                      | Default  | Required |
| -------------- | -------- | ------------------------------------------------ | -------- | -------- |
| `app_exclude`  | `string` | Regular expression of applications to ignore.    | `"^$"`   | no       |
| `app_include`  | `string` | Regular expression of applications to report on. | `"^.+$"` | no       |
| `site_exclude` | `string` | Regular expression of sites to ignore.           | `"^$"`   | no       |
| `site_include` | `string` | Regular expression of sites to report on.        | `"^.+$"` | no       |

The component [wraps][wrap-regex] user-supplied `app_exclude`, `app_include`, `site_exclude`, and `site_include` strings in a regular expression.

### `logical_disk`

| Name           | Type           | Description                               | Default       | Required |
| -------------- | -------------- | ----------------------------------------- | ------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use.              | `["metrics"]` | no       |
| `exclude`      | `string`       | Regular expression of volumes to exclude. | `"^$"`        | no       |
| `include`      | `string`       | Regular expression of volumes to include. | `"^.+$"`      | no       |

The collectors specified by `enabled_list` can include the following:

- `metrics`
- `bitlocker_status`

The component includes volume names that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `mscluster`

| Name           | Type           | Description                  | Default                                                   | Required |
| -------------- | -------------- | ---------------------------- | --------------------------------------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["cluster","network","node","resource","resourcegroup","shared_volumes"]` | no       |

The collectors specified by `enabled_list` can include the following:

- `cluster`
- `network`
- `node`
- `resource`
- `resourcegroup`
- `shared_volumes`

For example, you can set `enabled_list` to `["cluster"]`.

### `mssql`

| Name              | Type           | Description                         | Default                                                                                                                                                              | Required |
| ----------------- | -------------- | ----------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------- |
| `enabled_classes` | `list(string)` | A list of MSSQL WMI classes to use. | `["accessmethods", "availreplica", "bufman", "databases", "dbreplica", "genstats", "info", "locks", "memmgr", "sqlerrors", "sqlstats", "transactions", "waitstats"]` | no       |

### `net`

| Name           | Type           | Description                                          | Default                   | Required |
| -------------- | -------------- | ---------------------------------------------------- | ------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use.                         | `["metrics", "nic_info"]` | no       |
| `exclude`      | `string`       | Regular expression of network interfaces to exclude. | `"^$"`                    | no       |
| `include`      | `string`       | Regular expression of network interfaces to include. | `"^.+$"`                  | no       |

The collectors specified by `enabled_list` can include the following:

- `metrics`
- `nic_info`

The component includes network interface names that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `network`

| Name      | Type     | Description                                          | Default  | Required |
| --------- | -------- | ---------------------------------------------------- | -------- | -------- |
| `exclude` | `string` | Regular expression of network interfaces to exclude. | `"^$"`   | no       |
| `include` | `string` | Regular expression of network interfaces to include. | `"^.+$"` | no       |

The component includes network interface names that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `netframework`

| Name           | Type           | Description                  | Default                                                                                                             | Required |
| -------------- | -------------- | ---------------------------- | ------------------------------------------------------------------------------------------------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["clrexceptions","clrinterop","clrjit","clrloading","clrlocksandthreads","clrmemory","clrremoting","clrsecurity"]` | no       |

The collectors specified by `enabled_list` can include the following:

- `clrexceptions`
- `clrinterop`
- `clrjit`
- `clrloading`
- `clrlocksandthreads`
- `clrmemory`
- `clrremoting`
- `clrsecurity`

For example, you can set `enabled_list` to `["clrjit"]`.

### `performancecounter`

| Name      | Type     | Description                                       | Default | Required |
| --------- | -------- | ------------------------------------------------- | ------- | -------- |
| `objects` | `string` | YAML string representing the counters to monitor. | `""`    | no       |

The `objects` field accepts a YAML string that satisfies the schema in the exporter's [documentation] for the `performancecounter` collector.
You can construct this directly in {{< param "PRODUCT_NAME" >}} syntax with [raw {{< param "PRODUCT_NAME" >}} syntax strings][raw-strings], but the best way to configure this collector is to use a `local.file` component.

```alloy
local.file "counters" {
  filename = "/etc/alloy/performance_counters.yaml"
}

prometheus.exporter.windows "default" {
  ...

  performancecounter {
    objects = local.file.counters.content
  }

  ...
}
```

The `performance_counters.yaml` file should be a YAML file that represents an array of objects matching the schema in the documentation, like the example below.

```yaml
# Monitor Memory performance counters
- name: memory
  object: "Memory"
  counters:
    - name: "Cache Faults/sec"
      type: "counter" # Use 'counter' for cumulative/rate metrics
    - name: "Available Bytes"
      type: "gauge" # Use 'gauge' for point-in-time values

# Monitor Processor performance counters
- name: processor
  object: "Processor"
  instances: ["_Total"] # Optional: filter to specific instances
  counters:
    - name: "% Processor Time"
      type: "gauge"
    - name: "Interrupts/sec"
      type: "counter"
```

[documentation]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.performancecounter.md
[raw-strings]: ../../../../get-started/expressions/types_and_values/#raw-strings

### `physical_disk`

| Name      | Type     | Description                                     | Default  | Required |
| --------- | -------- | ----------------------------------------------- | -------- | -------- |
| `exclude` | `string` | Regular expression of physical disk to exclude. | `"^$"`   | no       |
| `include` | `string` | Regular expression of physical disk to include. | `"^.+$"` | no       |

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `printer`

| Name      | Type     | Description                               | Default  | Required |
| --------- | -------- | ----------------------------------------- | -------- | -------- |
| `exclude` | `string` | Regular expression of printer to exclude. | `"^$"`   | no       |
| `include` | `string` | Regular expression of printer to include. | `"^.+$"` | no       |

The component includes printers that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `process`

| Name                        | Type     | Description                                 | Default  | Required |
| --------------------------- | -------- | ------------------------------------------- | -------- | -------- |
| `counter_version`           | `int`    | Deprecated. This attribute has no effect.   | `0`      | no       |
| `enable_iis_worker_process` | `bool`   | Enable IIS worker process name queries.     | `false`  | no       |
| `exclude`                   | `string` | Regular expression of processes to exclude. | `"^$"`   | no       |
| `include`                   | `string` | Regular expression of processes to include. | `"^.+$"` | no       |

{{< admonition type="caution" >}}
Starting with {{< param "PRODUCT_NAME" >}} v1.23.0, the `counter_version` attribute is deprecated and has no effect.
It will be removed in a future release.
{{< /admonition >}}

The component includes processes that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

The upstream collector warns that `enable_iis_worker_process` may leak memory. Use with caution.

### `registry`

| Name   | Type     | Description                                          | Default | Required |
| ------ | -------- | ---------------------------------------------------- | ------- | -------- |
| `keys` | `string` | YAML string representing the registry keys to export. | `""`    | no       |

The `keys` field accepts a YAML string that satisfies the schema in the exporter's [`registry` collector documentation][registry].
Like the `performancecounter` block, the best way to configure this collector is to use a `local.file` component.
Include `"registry"` in [`enabled_collectors`](#arguments) to enable the collector.
The component fails to start if the YAML contains a key that the schema doesn't define.

```alloy
local.file "registry_keys" {
  filename = "C:\\Program Files\\GrafanaLabs\\Alloy\\registry_keys.yaml"
}

prometheus.exporter.windows "default" {
  enabled_collectors = ["registry"]

  registry {
    keys = local.file.registry_keys.content
  }
}
```

### `scheduled_task`

| Name      | Type     | Description                             | Default  | Required |
| --------- | -------- | --------------------------------------- | -------- | -------- |
| `exclude` | `string` | Regular expression of tasks to exclude. | `"^(?:/Microsoft/.+)$"` | no |
| `include` | `string` | Regular expression of tasks to include. | `"^.+$"` | no       |
| `missed_runs` | `bool` | Report the number of missed runs of each task in `windows_scheduled_task_missed_runs`. | `false` | no |

The component includes tasks that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The `include` and `exclude` expressions match task paths that use forward slashes, for example `/Microsoft/Windows/Chkdsk/SyspartRepair`.

By default, `exclude` skips the tasks below `/Microsoft/`.
The `exclude` expression also applies to tasks that match `include`.
For example, `include = "/Microsoft/.+"` with the default `exclude` reports no tasks, and the collector still reports success.

To include every task, as {{< param "PRODUCT_NAME" >}} did before v1.23.0, set `exclude` to `""`:

```alloy
prometheus.exporter.windows "default" {
  enabled_collectors = ["scheduled_task"]

  scheduled_task {
    exclude = ""
  }
}
```

Reading the missed runs of a task costs the Task Scheduler service extra requests, so `missed_runs` is off by default.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `service`

| Name      | Type     | Description                                | Default  | Required |
| --------- | -------- | ------------------------------------------ | -------- | -------- |
| `exclude` | `string` | Regular expression of services to exclude. | `"^$"`   | no       |
| `include` | `string` | Regular expression of services to include. | `"^.+$"` | no       |

The component includes services that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

{{< admonition type="note" >}}
The `use_api`, `where_clause`, and `enable_v2_collector` attributes are deprecated as of {{< param "PRODUCT_NAME" >}} v1.9.0.
You can still include these attributes in your configuration files, but they have no effect.
{{< /admonition >}}

### `smb`

This block and its `enabled_list` argument are deprecated.

You can still include this block and its argument in your configuration files, but they have no effect.

To collect SMB Server metrics, include `"smb"` in [`enabled_collectors`](#arguments).

### `smb_client`

This block and its `enabled_list` argument are deprecated.

You can still include this block and its argument in your configuration files, but they have no effect.

To collect SMB Client metrics, include `"smbclient"` in [`enabled_collectors`](#arguments).
The collector name has no underscore, unlike the block name.

### `smtp`

| Name      | Type     | Description                                       | Default  | Required |
| --------- | -------- | ------------------------------------------------- | -------- | -------- |
| `exclude` | `string` | Regular expression of virtual servers to ignore.  | `"^$"`   | no       |
| `include` | `string` | Regular expression of virtual servers to include. | `"^.+$"` | no       |

The component includes server names that match the regular expression specified by `include` and don't match the regular expression specified by `exclude`.

The component [wraps][wrap-regex] user-supplied `exclude` and `include` strings in a regular expression.

### `storage_spaces`

The `storage_spaces` collector exposes Storage Spaces pool and virtual disk metrics.
It works on standalone hosts and doesn't need a failover cluster.

| Name           | Type           | Description                  | Default                     | Required |
| -------------- | -------------- | ---------------------------- | --------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["pool","virtual_disk"]`   | no       |

The collectors specified by `enabled_list` can include the following:

- `pool`
- `virtual_disk`

### `tcp`

| Name           | Type           | Description                  | Default                           | Required |
| -------------- | -------------- | ---------------------------- | --------------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["metrics","connections_state"]` | no       |

The collectors specified by `enabled_list` can include the following:

- `connections_state`
- `metrics`

For example, you can set `enabled_list` to `["metrics"]`.

### `textfile`

| Name                  | Type           | Description                                           | Default     | Required |
| --------------------- | -------------- | ----------------------------------------------------- | ----------- | -------- |
| `directories`         | `list(string)` | The list of directories containing files to ingest.   | _see below_ | no       |
| `text_file_directory` | `string`       | Deprecated. The directory containing files to ingest. |             | no       |

By default, `directories` contains the `textfile_inputs` directory in the {{< param "PRODUCT_NAME" >}} installation directory.
For example, if you install {{< param "PRODUCT_NAME" >}} in `C:\Program Files\GrafanaLabs\Alloy\`, the default is `["C:\Program Files\GrafanaLabs\Alloy\textfile_inputs"]`.

The deprecated `text_file_directory` attribute accepts a comma-separated string of directories.
If you set both `text_file_directory` and `directories`, the component combines them into a single list.

For backwards compatibility, you can also use the deprecated `text_file` block to configure the `textfile` collector.
If you configure both blocks, the component combines the distinct directory values from each.

The component only reads files with the `.prom` extension inside the specified directories.

{{< admonition type="note" >}}
The `.prom` files must end with an empty line feed for the component to recognize and read them.
{{< /admonition >}}

### `text_file` (Deprecated: use `textfile` instead)

| Name                  | Type           | Description                                           | Default     | Required |
| --------------------- | -------------- | ----------------------------------------------------- | ----------- | -------- |
| `directories`         | `list(string)` | The list of directories containing files to ingest.   | _see below_ | no       |
| `text_file_directory` | `string`       | Deprecated. The directory containing files to ingest. |             | no       |

This block is deprecated. Use the `textfile` block instead.

By default, `directories` contains the `textfile_inputs` directory in the {{< param "PRODUCT_NAME" >}} installation directory.
For example, if you install {{< param "PRODUCT_NAME" >}} in `C:\Program Files\GrafanaLabs\Alloy\`, the default is `["C:\Program Files\GrafanaLabs\Alloy\textfile_inputs"]`.

The deprecated `text_file_directory` attribute accepts a comma-separated string of directories.
If you set both `text_file_directory` and `directories`, the component combines them into a single list.

If you configure both `text_file` and `textfile` blocks, the component combines the distinct directory values from each.

The component only reads files with the `.prom` extension inside the specified directories.

{{< admonition type="note" >}}
The `.prom` files must end with an empty line feed for the component to recognize and read them.
{{< /admonition >}}

### `time`

The time collector exposes the Windows Time Service and other time related metrics.
If the Windows Time Service is stopped after collection has started, collector metric values reset to 0.

| Name           | Type           | Description                  | Default                                       | Required |
| -------------- | -------------- | ---------------------------- | --------------------------------------------- | -------- |
| `enabled_list` | `list(string)` | A list of collectors to use. | `["system_time","clock_source","ntp","sync_status"]`        | no       |

The collectors specified by `enabled_list` can include the following:

- `clock_source`
- `ntp`
- `sync_status`
- `system_time`

The `ntp` sub-collector reads the Windows Time Service performance counters, which are only available on [Windows Server 2016 or newer][win2016-time-svc-improv]. It produces no metrics on older systems.

[win2016-time-svc-improv]: https://docs.microsoft.com/en-us/windows-server/networking/windows-time-service/windows-server-2016-improvements

### `update`

| Name              | Type       | Description                                          | Default | Required |
| ----------------- | ---------- | ---------------------------------------------------- | ------- | -------- |
| `online`          | `bool`     | Whether to search for updates online.                | `false` | no       |
| `scrape_interval` | `duration` | How frequently to scrape Windows Update information. | `6h`    | no       |

### `wmi`

| Name      | Type     | Description                                | Default | Required |
| --------- | -------- | ------------------------------------------ | ------- | -------- |
| `queries` | `string` | YAML string representing the WMI queries to export. | `""`    | no       |

The `queries` field accepts a YAML string that satisfies the schema in the exporter's [`wmi` collector documentation][wmi].
Like the `performancecounter` block, the best way to configure this collector is to use a `local.file` component.
Include `"wmi"` in [`enabled_collectors`](#arguments) to enable the collector.
The component fails to start if the YAML contains a key that the schema doesn't define.

```alloy
local.file "wmi_queries" {
  filename = "C:\\Program Files\\GrafanaLabs\\Alloy\\wmi_queries.yaml"
}

prometheus.exporter.windows "default" {
  enabled_collectors = ["wmi"]

  wmi {
    queries = local.file.wmi_queries.content
  }
}
```

## Exported fields

{{< docs/shared lookup="reference/components/exporter-component-exports.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Component health

`prometheus.exporter.windows` reports as unhealthy only when you provide an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`prometheus.exporter.windows` doesn't expose any component-specific
debug information.

## Debug metrics

`prometheus.exporter.windows` doesn't expose any component-specific
debug metrics.

[wrap-regex]: #wrap-regular-expression-strings

## Wrap regular expression strings

Some collector blocks such as [`scheduled_task`][scheduled_task-block] accept a regular expression as a string argument.
`prometheus.exporter.windows` prefixes some regular expression string arguments with `^(?:` and suffixes them with `)$`.
For example, if a user sets an `exclude` argument to `".*"`, Alloy sets it to `"^(?:.*)$"`.

To find out if the component wraps a particular regular expression argument, refer to the collector block documentation.

{{< admonition type="note" >}}
The wrapping may change the behaviour of your regular expression.
For example, the `e.*` regular expression would normally match both the "service" and "email" strings.
However, `^(?:e.*)$` would only match "email".
{{< /admonition >}}

## Collectors list

The following table lists the available collectors in `windows_exporter`.
Some collectors only work on specific operating systems. If you enable a collector that the host OS doesn't support, it has no effect.

You can enable a subset of collectors to limit the amount of metrics that the `prometheus.exporter.windows` component exposes, or disable collectors that are expensive to run.

| Name                                       | Description                                                    | Enabled by default |
| ------------------------------------------ | -------------------------------------------------------------- | ------------------ |
| [`ad`][ad]                                 | Active Directory Domain Services                               |                    |
| [`adcs`][adcs]                             | Active Directory Certificate Services                          |                    |
| [`adfs`][adfs]                             | Active Directory Federation Services                           |                    |
| [`cache`][cache]                           | Cache metrics                                                  |                    |
| [`cpu`][cpu]                               | CPU usage                                                      | Yes                |
| [`cpu_info`][cpu_info]                     | CPU Information                                                |                    |
| [`container`][container]                   | Container metrics                                              |                    |
| [`dfsr`][dfsr]                             | DFSR metrics                                                   |                    |
| [`dhcp`][dhcp]                             | DHCP Server                                                    |                    |
| [`dmi`][dmi]                               | DMI (SMBIOS) hardware information                              |                    |
| [`dns`][dns]                               | DNS Server                                                     |                    |
| [`exchange`][exchange]                     | Exchange metrics                                               |                    |
| [`file`][file]                             | File modification time and size metrics                        |                    |
| [`filetime`][filetime]                     | Deprecated. Use `file` instead. File modification time metrics |                    |
| [`fsrmquota`][fsrmquota]                   | Microsoft File Server Resource Manager (FSRM) Quotas collector |                    |
| [`gpu`][gpu]                               | GPU usage and memory consumption                               |                    |
| [`hyperv`][hyperv]                         | Hyper-V hosts                                                  |                    |
| [`iis`][iis]                               | IIS sites and applications                                     |                    |
| [`logical_disk`][logical_disk]             | Logical disks, disk I/O                                        | Yes                |
| [`memory`][memory]                         | Memory usage metrics                                           |                    |
| [`mscluster`][mscluster]                   | MSCluster metrics                                              |                    |
| [`msmq`][msmq]                             | MSMQ queues                                                    |                    |
| [`mssql`][mssql]                           | [SQL Server Performance Objects][sql_server] metrics           |                    |
| [`netframework`][netframework]             | .NET Framework metrics                                         |                    |
| [`net`][net]                               | Network interface I/O                                          | Yes                |
| [`os`][os]                                 | OS metrics (memory, processes, users)                          | Yes                |
| [`pagefile`][pagefile]                     | `pagefile` metrics                                             |                    |
| [`performancecounter`][performancecounter] | Performance Counter metrics                                    |                    |
| [`physical_disk`][physical_disk]           | Physical disks                                                 |                    |
| [`printer`][printer]                       | Printer metrics                                                |                    |
| [`process`][process]                       | Per-process metrics                                            |                    |
| [`registry`][registry]                     | Windows registry values                                        |                    |
| [`remote_fx`][remote_fx]                   | RemoteFX protocol (RDP) metrics                                |                    |
| [`scheduled_task`][scheduled_task]         | Scheduled Tasks metrics                                        |                    |
| [`service`][service]                       | Service state metrics                                          | Yes                |
| [`smb`][smb]                               | SMB Server shares                                              |                    |
| [`smbclient`][smbclient]                   | SMB Client shares                                              |                    |
| [`smtp`][smtp]                             | IIS SMTP Server                                                |                    |
| [`storage_spaces`][storage_spaces]         | Storage Spaces pools and virtual disks                         |                    |
| [`system`][system]                         | System calls                                                   | Yes                |
| [`tcp`][tcp]                               | TCP connections                                                |                    |
| [`time`][time]                             | Windows Time Service                                           |                    |
| [`terminal_services`][terminal_services]   | Terminal services (RDS)                                        |                    |
| [`textfile`][textfile]                     | Read Prometheus metrics from a text file                       |                    |
| [`udp`][udp]                               | UDP connections                                                |                    |
| [`wmi`][wmi]                               | User-defined WMI queries                                       |                    |
| [`update`][update]                         | Windows Update service metrics                                 |                    |
| [`vmware`][vmware]                         | Performance counters installed by the VMware Guest agent       |                    |
| `thermalzone`                              | Windows exporter v0.32 removed it. {{< param "PRODUCT_NAME" >}} ignores it. Use the [`performancecounter`][performancecounter] block instead. |                    |

[ad]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.ad.md
[adcs]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.adcs.md
[adfs]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.adfs.md
[cache]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.cache.md
[cpu]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.cpu.md
[cpu_info]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.cpu_info.md
[dmi]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.dmi.md
[registry]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.registry.md
[storage_spaces]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.storage_spaces.md
[wmi]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.wmi.md
[container]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.container.md
[dfsr]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.dfsr.md
[dhcp]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.dhcp.md
[dns]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.dns.md
[exchange]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.exchange.md
[file]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.file.md
[filetime]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/upgrade/0.32.md#filetime-collector-removed
[fsrmquota]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.fsrmquota.md
[gpu]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.gpu.md
[hyperv]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.hyperv.md
[iis]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.iis.md
[logical_disk]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.logical_disk.md
[memory]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.memory.md
[mscluster]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.mscluster.md
[msmq]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.msmq.md
[mssql]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.mssql.md
[netframework]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.netframework.md
[net]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.net.md
[os]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.os.md
[pagefile]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.pagefile.md
[performancecounter]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.performancecounter.md
[physical_disk]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.physical_disk.md
[printer]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.printer.md
[process]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.process.md
[remote_fx]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.remote_fx.md
[scheduled_task]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.scheduled_task.md
[service]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.service.md
[smb]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.smb.md
[smbclient]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.smbclient.md
[smtp]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.smtp.md
[system]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.system.md
[tcp]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.tcp.md
[time]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.time.md
[terminal_services]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.terminal_services.md
[textfile]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.textfile.md
[udp]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.udp.md
[update]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.update.md
[vmware]: https://github.com/prometheus-community/windows_exporter/blob/{{< param "PROM_WIN_EXP_VERSION" >}}/docs/collector.vmware.md
[sql_server]: https://docs.microsoft.com/en-us/sql/relational-databases/performance-monitor/use-sql-server-objects#SQLServerPOs

Refer to the linked documentation on each collector for more information on reported metrics, configuration settings and usage examples.

{{< admonition type="caution" >}}
Certain collectors cause {{< param "PRODUCT_NAME" >}} to crash if you use them without the required infrastructure.
These include but aren't limited to `mscluster`, `VMware`, `nps`, `dns`, `msmq`, `ad`, `hyperv`, and `scheduled_task`.

The `cs` and `logon` collectors are deprecated and removed from the exporter.
You can still configure these collectors, but they have no effect.
{{< /admonition >}}

## Example

The following example uses a [`prometheus.scrape`][scrape] component to collect metrics from `prometheus.exporter.windows`:

```alloy
prometheus.exporter.windows "default" { }

// Configure a prometheus.scrape component to collect windows metrics.
prometheus.scrape "example" {
  targets    = prometheus.exporter.windows.default.targets
  forward_to = [prometheus.remote_write.demo.receiver]
}

prometheus.remote_write "demo" {
  endpoint {
    url = "<PROMETHEUS_REMOTE_WRITE_URL>"

    basic_auth {
      username = "<USERNAME>"
      password = "<PASSWORD>"
    }
  }
}
```

The following example shows you how to enable additional collectors and configure them:

```alloy
prometheus.exporter.windows "advanced" {
  // Enable additional collectors beyond the default set
  enabled_collectors = [
    "cpu", "logical_disk", "net", "os", "service", "system",  // defaults
    "dns", "iis", "process", "scheduled_task"                 // additional
  ]

  // Configure DNS collector settings
  dns {
    enabled_list = ["metrics", "wmi_stats"]
  }

  // Configure IIS collector settings
  iis {
    site_include = "^(Default Web Site|Production)$"
    app_exclude  = "^$"
  }

  // Configure process collector settings
  process {
    include = "^(chrome|firefox|notepad).*"
    exclude = "^$"
  }
}

prometheus.scrape "advanced_example" {
  targets    = prometheus.exporter.windows.advanced.targets
  forward_to = [prometheus.remote_write.demo.receiver]
}
```

Replace the following:

- _`<PROMETHEUS_REMOTE_WRITE_URL>`_: The URL of the Prometheus `remote_write` compatible server to send metrics to.
- _`<USERNAME>`_: The username to use for authentication to the `remote_write` API.
- _`<PASSWORD>`_: The password to use for authentication to the `remote_write` API.

[scrape]: ../prometheus.scrape/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.exporter.windows` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
