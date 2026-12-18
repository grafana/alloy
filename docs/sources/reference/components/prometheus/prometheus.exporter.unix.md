---
canonical: https://grafana.com/docs/alloy/latest/reference/components/prometheus/prometheus.exporter.unix/
aliases:
  - ../prometheus.exporter.unix/ # /docs/alloy/latest/reference/components/prometheus.exporter.unix/
description: Learn about prometheus.exporter.unix
labels:
  stage: general-availability
  products:
    - oss
review_date: 2026-11-30
title: prometheus.exporter.unix
---

<!-- vale Grafana.Spelling = NO -->

# `prometheus.exporter.unix`

The `prometheus.exporter.unix` component embeds the [`node_exporter`][node-exporter] to collect hardware and OS metrics from Unix-based systems.

The `node_exporter` consists of _collectors_, which you can enable and disable.
For more information on collectors, refer to the [Collectors list][collectors-list] section.

{{< docs/shared lookup="reference/components/exporter-clustering-warning.md" source="alloy" version="<ALLOY_VERSION>" >}}

You can specify multiple `prometheus.exporter.unix` components by giving them different labels.

[node-exporter]: https://github.com/prometheus/node_exporter
[collectors-list]: #collectors-list

## Usage

```alloy
prometheus.exporter.unix "<LABEL>" {
}
```

## Arguments

You can use the following arguments with `prometheus.exporter.unix`:

| Name                       | Type           | Description                                                                 | Default            | Required |
| -------------------------- | -------------- | --------------------------------------------------------------------------- | ------------------ | -------- |
| `disable_collectors`       | `list(string)` | Collectors to disable.                                                      | `[]`               | no       |
| `enable_collectors`        | `list(string)` | Collectors to enable.                                                       | `[]`               | no       |
| `include_exporter_metrics` | `bool`         | Include metrics about the exporter itself.                                  | `false`            | no       |
| `procfs_path`              | `string`       | The procfs mount point.                                                     | `"/proc"`          | no       |
| `rootfs_path`              | `string`       | Prefix for accessing the host filesystem.                                   | `"/"`              | no       |
| `set_collectors`           | `list(string)` | Overrides the default set of enabled collectors with the collectors listed. | `[]`               | no       |
| `sysfs_path`               | `string`       | The sysfs mount point.                                                      | `"/sys"`           | no       |
| `udev_data_path`           | `string`       | The udev data path.                                                         | `"/run/udev/data"` | no       |

`set_collectors` replaces the default set of enabled collectors.
If you set it, the component disables every collector that isn't in the list.
Refer to the [Collectors list][collectors-list] for the default set of enabled collectors for each supported operating system.

`enable_collectors` enables more collectors in addition to the default set, or in addition to the collectors in `set_collectors`.

`disable_collectors` adds collectors to the default set of disabled collectors.
If a collector is in both `disable_collectors` and `enable_collectors`, `enable_collectors` takes precedence.

The component ignores collector names it doesn't recognize, including misspelled names.

The component sets the `instance` label on its exported targets to the `HOSTNAME` environment variable.
If `HOSTNAME` isn't set, the component uses the operating system hostname, or `unknown` if it can't determine one.

## Blocks

You can use the following blocks with `prometheus.exporter.unix`:

{{< docs/alloy-config >}}

| Block                        | Description                                  | Required |
| ---------------------------- | -------------------------------------------- | -------- |
| [`arp`][arp]                 | Configures the `arp` collector.              | no       |
| [`bcache`][bcache]           | Configures the `bcache` collector.           | no       |
| [`cpu`][cpu]                 | Configures the `cpu` collector.              | no       |
| [`disk`][disk]               | Configures the `diskstats` collector.        | no       |
| [`ethtool`][ethtool]         | Configures the `ethtool` collector.          | no       |
| [`filesystem`][filesystem]   | Configures the `filesystem` collector.       | no       |
| [`hwmon`][hwmon]             | Configures the `hwmon` collector.            | no       |
| [`ipvs`][ipvs]               | Configures the `ipvs` collector.             | no       |
| [`netclass`][netclass]       | Configures the `netclass` collector.         | no       |
| [`netdev`][netdev]           | Configures the `netdev` collector.           | no       |
| [`netstat`][netstat]         | Configures the `netstat` collector.          | no       |
| [`ntp`][ntp]                 | Configures the `ntp` collector.              | no       |
| [`perf`][perf]               | Configures the `perf` collector.             | no       |
| [`powersupply`][powersupply] | Configures the `powersupplyclass` collector. | no       |
| [`runit`][runit]             | Configures the `runit` collector.            | no       |
| [`supervisord`][supervisord] | Configures the `supervisord` collector.      | no       |
| [`sysctl`][sysctl]           | Configures the `sysctl` collector.           | no       |
| [`systemd`][systemd]         | Configures the `systemd` collector.          | no       |
| [`tapestats`][tapestats]     | Configures the `tapestats` collector.        | no       |
| [`textfile`][textfile]       | Configures the `textfile` collector.         | no       |
| [`vmstat`][vmstat]           | Configures the `vmstat` collector.           | no       |

[arp]: #arp
[bcache]: #bcache
[cpu]: #cpu
[disk]: #disk
[ethtool]: #ethtool
[filesystem]: #filesystem
[hwmon]: #hwmon
[ipvs]: #ipvs
[netclass]: #netclass
[netdev]: #netdev
[netstat]: #netstat
[ntp]: #ntp
[perf]: #perf
[powersupply]: #powersupply
[runit]: #runit
[supervisord]: #supervisord
[sysctl]: #sysctl
[systemd]: #systemd
[tapestats]: #tapestats
[textfile]: #textfile
[vmstat]: #vmstat

{{< /docs/alloy-config >}}

{{< admonition type="caution" >}}
Make sure the regular expressions you set in block arguments are valid.
If a regular expression is invalid and the related collector is enabled, {{< param "PRODUCT_NAME" >}} exits.
{{< /admonition >}}

### `arp`

The `arp` block configures the `arp` collector.

You can use the following arguments with the `arp` block:

| Name             | Type     | Description                                                       | Default | Required |
| ---------------- | -------- | ----------------------------------------------------------------- | ------- | -------- |
| `device_exclude` | `string` | Regular expression of devices to exclude for the `arp` collector. |         | no       |
| `device_include` | `string` | Regular expression of devices to include for the `arp` collector. |         | no       |
| `netlink`        | `bool`   | Use netlink to gather ARP stats instead of `/proc/net/arp`.       | `false` | no       |

If you set both `device_include` and `device_exclude`, a device must match `device_include` and not match `device_exclude`.

Set `netlink` to `true` on systems with InfiniBand or other non-Ethernet devices.

### `bcache`

The `bcache` block configures the `bcache` collector.

You can use the following arguments with the `bcache` block:

| Name             | Type   | Description                                    | Default | Required |
| ---------------- | ------ | ---------------------------------------------- | ------- | -------- |
| `priority_stats` | `bool` | Expose expensive `bcache` priority statistics. | `false` | no       |

### `cpu`

The `cpu` block configures the `cpu` collector.

You can use the following arguments with the `cpu` block:

| Name            | Type      | Description                                                                                  | Default | Required |
| --------------- | --------- | -------------------------------------------------------------------------------------------- | ------- | -------- |
| `bugs_include`  | `string`  | Regular expression of `bugs` values from `/proc/cpuinfo` to expose as `node_cpu_bug_info`.   |         | no       |
| `flags_include` | `string`  | Regular expression of `flags` values from `/proc/cpuinfo` to expose as `node_cpu_flag_info`. |         | no       |
| `guest`         | `bool`    | Enable the `node_cpu_guest_seconds_total` metric.                                            | `false` | no       |
| `info`          | `bool`    | Enable the `node_cpu_info` metric for the `cpu` collector.                                   | `false` | no       |

Setting `bugs_include` or `flags_include` also enables `info`.

### `disk`

The `disk` block configures the `diskstats` collector.

You can use the following arguments with the `disk` block:

| Name             | Type     | Description                                                                                                      | Default                                                        | Required |
| ---------------- | -------- | ---------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------- | -------- |
| `device_exclude` | `string` | Regular expression of devices to exclude for `diskstats`.                                                        | `"^(ram\|loop\|fd\|(h\|s\|v\|xv)d[a-z]\|nvme\\d+n\\d+p)\\d+$"` | no       |
| `device_include` | `string` | Regular expression of devices to include for `diskstats`. If you set it, the component ignores `device_exclude`. |                                                                | no       |

### `ethtool`

The `ethtool` block configures the `ethtool` collector.

You can use the following arguments with the `ethtool` block:

| Name              | Type     | Description                                         | Default | Required |
| ----------------- | -------- | --------------------------------------------------- | ------- | -------- |
| `device_exclude`  | `string` | Regular expression of `ethtool` devices to exclude. |         | no       |
| `device_include`  | `string` | Regular expression of `ethtool` devices to include. |         | no       |
| `metrics_include` | `string` | Regular expression of `ethtool` stats to include.   | `".*"`  | no       |

If you set both `device_include` and `device_exclude`, a device must match `device_include` and not match `device_exclude`.

### `filesystem`

The `filesystem` block configures the `filesystem` collector.
The default values vary by the operating system {{< param "PRODUCT_NAME" >}} runs on.

You can use the following arguments with the `filesystem` block:

| Name                   | Type       | Description                                                                      | Default     | Required |
| ---------------------- | ---------- | -------------------------------------------------------------------------------- | ----------- | -------- |
| `fs_types_exclude`     | `string`   | Regular expression of filesystem types to ignore for the `filesystem` collector. | _see below_ | no       |
| `mount_points_exclude` | `string`   | Regular expression of mount points to ignore for the `filesystem` collector.     | _see below_ | no       |
| `mount_timeout`        | `duration` | How long to wait for a mount to respond before marking it as stale.              | `"5s"`      | no       |

`fs_types_exclude` defaults to the following regular expression string:

{{< code >}}

```linux
^(autofs|binfmt_misc|bpf|cgroup2?|configfs|debugfs|devpts|devtmpfs|fusectl|hugetlbfs|iso9660|mqueue|nsfs|overlay|proc|procfs|pstore|rpc_pipefs|securityfs|selinuxfs|squashfs|sysfs|tracefs)$
```

```osx
^(autofs|devfs)$
```

```bsd
^devfs$
```

{{< /code >}}

`mount_points_exclude` defaults to the following regular expression string:

{{< code >}}

```linux
^/(dev|proc|run/credentials/.+|sys|var/lib/docker/.+)($|/)
```

```osx
^/(dev)($|/)
```

```bsd
^/(dev)($|/)
```

{{< /code >}}

### `hwmon`

The `hwmon` block configures the `hwmon` collector.

You can use the following arguments with the `hwmon` block:

| Name           | Type     | Description                                     | Default | Required |
| -------------- | -------- | ----------------------------------------------- | ------- | -------- |
| `chip_exclude` | `string` | Regular expression of `hwmon` chips to exclude. |         | no       |
| `chip_include` | `string` | Regular expression of `hwmon` chips to include. |         | no       |

If you set both `chip_include` and `chip_exclude`, a chip must match `chip_include` and not match `chip_exclude`.

### `ipvs`

The `ipvs` block configures the `ipvs` collector.

You can use the following arguments with the `ipvs` block:

| Name             | Type           | Description                         | Default                                                                                   | Required |
| ---------------- | -------------- | ----------------------------------- | ----------------------------------------------------------------------------------------- | -------- |
| `backend_labels` | `list(string)` | Array of IPVS backend stats labels. | `["local_address", "local_port", "remote_address", "remote_port", "proto", "local_mark"]` | no       |

### `netclass`

The `netclass` block configures the `netclass` collector.

You can use the following arguments with the `netclass` block:

| Name                          | Type      | Description                                                               | Default | Required |
| ----------------------------- | --------- | ------------------------------------------------------------------------- | ------- | -------- |
| `ignore_invalid_speed_device` | `bool`    | Ignore net devices with invalid speed values.                             | `false` | no       |
| `ignored_devices`             | `string`  | Regular expression of net devices to ignore for the `netclass` collector. | `"^$"`  | no       |

### `netdev`

The `netdev` block configures the `netdev` collector.

You can use the following arguments with the `netdev` block:

| Name             | Type      | Description                                                                             | Default | Required |
| ---------------- | --------- | --------------------------------------------------------------------------------------- | ------- | -------- |
| `address_info`   | `bool`    | Enable collecting address-info for every device.                                        | `false` | no       |
| `device_exclude` | `string`  | Regular expression of net devices to exclude. Mutually exclusive with `device_include`. |         | no       |
| `device_include` | `string`  | Regular expression of net devices to include. Mutually exclusive with `device_exclude`. |         | no       |

### `netstat`

The `netstat` block configures the `netstat` collector.

You can use the following arguments with the `netstat` block:

| Name     | Type     | Description                                                         | Default     | Required |
| -------- | -------- | ------------------------------------------------------------------- | ----------- | -------- |
| `fields` | `string` | Regular expression of fields to return for the `netstat` collector. | _see below_ | no       |

`fields` defaults to the following regular expression string:

```text
"^(.*_(InErrors|InErrs)|Ip_Forwarding|Ip(6|Ext)_(InOctets|OutOctets)|Icmp6?_(InMsgs|OutMsgs)|TcpExt_(Listen.*|Syncookies.*|TCPSynRetrans|TCPTimeouts)|Tcp_(ActiveOpens|InSegs|OutSegs|OutRsts|PassiveOpens|RetransSegs|CurrEstab)|Udp6?_(InDatagrams|OutDatagrams|NoPorts|RcvbufErrors|SndbufErrors))$"
```

### `ntp`

The `ntp` block configures the `ntp` collector.

You can use the following arguments with the `ntp` block:

| Name                     | Type       | Description                                                  | Default       | Required |
| ------------------------ | ---------- | ------------------------------------------------------------ | ------------- | -------- |
| `ip_ttl`                 | `int`      | IP TTL to use for NTP queries.                               | `1`           | no       |
| `local_offset_tolerance` | `duration` | Offset between local clock and local NTPD time to tolerate.  | `"1ms"`       | no       |
| `max_distance`           | `duration` | Maximum accumulated distance to the root.                    | `"3466080us"` | no       |
| `protocol_version`       | `int`      | NTP protocol version.                                        | `4`           | no       |
| `server`                 | `string`   | NTP server to use for the collector.                         | `"127.0.0.1"` | no       |
| `server_is_local`        | `bool`     | Certifies that the server address isn't a public NTP server. | `false`       | no       |

`server` must be a loopback IP address unless you set `server_is_local` to `true`.
`protocol_version` must be `2`, `3`, or `4`.
Otherwise, the component fails to start.

### `perf`

The `perf` block configures the `perf` collector.

You can use the following arguments with the `perf` block:

| Name                         | Type           | Description                                                 | Default | Required |
| ---------------------------- | -------------- | ----------------------------------------------------------- | ------- | -------- |
| `cache_profilers`            | `list(string)` | `perf` cache profilers to collect.                          |         | no       |
| `cpus`                       | `string`       | List of CPUs to collect `perf` metrics from.                |         | no       |
| `disable_cache_profilers`    | `bool`         | Disable `perf` cache profilers.                             | `false` | no       |
| `disable_hardware_profilers` | `bool`         | Disable `perf` hardware profilers.                          | `false` | no       |
| `disable_software_profilers` | `bool`         | Disable `perf` software profilers.                          | `false` | no       |
| `hardware_profilers`         | `list(string)` | `perf` hardware profilers to collect.                       |         | no       |
| `software_profilers`         | `list(string)` | `perf` software profilers to collect.                       |         | no       |
| `tracepoint`                 | `list(string)` | Array of `perf` tracepoints to collect.                     |         | no       |

### `powersupply`

The `powersupply` block configures the `powersupplyclass` collector.

You can use the following arguments with the `powersupply` block:

| Name               | Type     | Description                                                                          | Default | Required |
| ------------------ | -------- | ------------------------------------------------------------------------------------ | ------- | -------- |
| `ignored_supplies` | `string` | Regular expression of power supplies to ignore for the `powersupplyclass` collector. | `"^$"`  | no       |

### `runit`

The `runit` block configures the `runit` collector.

You can use the following arguments with the `runit` block:

| Name          | Type     | Description                        | Default          | Required |
| ------------- | -------- | ---------------------------------- | ---------------- | -------- |
| `service_dir` | `string` | Path to `runit` service directory. | `"/etc/service"` | no       |

### `supervisord`

The `supervisord` block configures the `supervisord` collector.

You can use the following arguments with the `supervisord` block:

| Name  | Type     | Description                                       | Default                        | Required |
| ----- | -------- | ------------------------------------------------- | ------------------------------ | -------- |
| `url` | `string` | XML-RPC endpoint for the `supervisord` collector. | `"http://localhost:9001/RPC2"` | no       |

Setting `SUPERVISORD_URL` in the environment overrides the default value.
An explicit value in the block takes precedence over the environment variable.

### `sysctl`

The `sysctl` block configures the `sysctl` collector.

You can use the following arguments with the `sysctl` block:

| Name           | Type           | Description                        | Default | Required |
| -------------- | -------------- | ---------------------------------- | ------- | -------- |
| `include`      | `list(string)` | Numeric `sysctl` values to expose. | `[]`    | no       |
| `include_info` | `list(string)` | String `sysctl` values to expose.  | `[]`    | no       |

### `systemd`

The `systemd` block configures the `systemd` collector.

You can use the following arguments with the `systemd` block:

| Name              | Type      | Description                                                                                            | Default                                           | Required |
| ----------------- | --------- | ------------------------------------------------------------------------------------------------------ | ------------------------------------------------- | -------- |
| `enable_restarts` | `bool`    | Enables service unit metric `node_systemd_service_restart_total`.                                      | `false`                                           | no       |
| `start_time`      | `bool`    | Enables service unit metric `node_systemd_unit_start_time_seconds`.                                    | `false`                                           | no       |
| `task_metrics`    | `bool`    | Enables service unit task metrics `node_systemd_unit_tasks_current` and `node_systemd_unit_tasks_max`. | `false`                                           | no       |
| `unit_exclude`    | `string`  | Regular expression of systemd units to exclude.                                                        | `".+\\.(automount\|device\|mount\|scope\|slice)"` | no       |
| `unit_include`    | `string`  | Regular expression of systemd units to include.                                                        | `".+"`                                            | no       |

The component collects a unit only if it matches `unit_include` and doesn't match `unit_exclude`.
Both patterns must match the full unit name.

### `tapestats`

The `tapestats` block configures the `tapestats` collector.

You can use the following arguments with the `tapestats` block:

| Name              | Type     | Description                                          | Default | Required |
| ----------------- | -------- | ---------------------------------------------------- | ------- | -------- |
| `ignored_devices` | `string` | Regular expression of `tapestats` devices to ignore. | `"^$"`  | no       |

### `textfile`

The `textfile` block configures the `textfile` collector.

You can use the following arguments with the `textfile` block:

| Name        | Type     | Description                                                                         | Default | Required |
| ----------- | -------- | ----------------------------------------------------------------------------------- | ------- | -------- |
| `directory` | `string` | Directory or glob pattern to read `*.prom` files from for the `textfile` collector. |         | no       |

### `vmstat`

The `vmstat` block configures the `vmstat` collector.

You can use the following arguments with the `vmstat` block:

| Name     | Type     | Description                                                        | Default                                  | Required |
| -------- | -------- | ------------------------------------------------------------------ | ---------------------------------------- | -------- |
| `fields` | `string` | Regular expression of fields to return for the `vmstat` collector. | `"^(oom_kill\|pgpg\|pswp\|pg.*fault).*"` | no       |

## Exported fields

{{< docs/shared lookup="reference/components/exporter-component-exports.md" source="alloy" version="<ALLOY_VERSION>" >}}

## Component health

`prometheus.exporter.unix` is only reported as unhealthy if given an invalid configuration.
In those cases, exported fields retain their last healthy values.

## Debug information

`prometheus.exporter.unix` doesn't expose any component-specific debug information.

## Debug metrics

`prometheus.exporter.unix` doesn't expose any component-specific debug metrics.

## Collectors list

The following table lists the collectors that `node_exporter` includes.
Some collectors only work on specific operating systems.
The component ignores collectors that the host operating system doesn't support.

You can choose to enable a subset of collectors to limit the amount of metrics exposed by the `prometheus.exporter.unix` component, or disable collectors that are expensive to run.

| Name                  | Description                                                                                                                                                                     | OS                                                                 | Enabled by default |
| --------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------ | ------------------ |
| `arp`                 | Exposes ARP statistics from `/proc/net/arp` or via netlink.                                                                                                                     | Linux                                                              | yes                |
| `bcache`              | Exposes bcache statistics from `/sys/fs/bcache`.                                                                                                                                | Linux                                                              | yes                |
| `bonding`             | Exposes the number of configured and active member interfaces of Linux bonding interfaces.                                                                                      | Linux                                                              | yes                |
| `boottime`            | Exposes system boot time derived from the `kern.boottime` sysctl.                                                                                                               | Darwin, Dragonfly, FreeBSD, NetBSD, OpenBSD, Oracle Solaris        | yes                |
| `btrfs`               | Exposes statistics on btrfs.                                                                                                                                                    | Linux                                                              | yes                |
| `buddyinfo`           | Exposes statistics of memory fragments as reported by `/proc/buddyinfo`.                                                                                                        | Linux                                                              | no                 |
| `cgroups`             | Exposes a summary of the number of active and enabled cgroups.                                                                                                                  | Linux                                                              | no                 |
| `conntrack`           | Exposes conntrack statistics. Does nothing if no `/proc/sys/net/netfilter/` is present.                                                                                         | Linux                                                              | yes                |
| `cpu`                 | Exposes CPU statistics.                                                                                                                                                         | Darwin, Dragonfly, FreeBSD, Linux, NetBSD, OpenBSD, Oracle Solaris | yes                |
| `cpu_vulnerabilities` | Exposes CPU vulnerability information from sysfs.                                                                                                                               | Linux                                                              | no                 |
| `cpufreq`             | Exposes CPU frequency statistics.                                                                                                                                               | Linux, Oracle Solaris                                              | yes                |
| `devstat`             | Exposes device statistics.                                                                                                                                                      | Dragonfly, FreeBSD                                                 | no                 |
| `diskstats`           | Exposes disk I/O statistics.                                                                                                                                                    | Darwin, Linux, OpenBSD                                             | yes                |
| `dmi`                 | Exposes DMI information.                                                                                                                                                        | Linux                                                              | yes                |
| `drbd`                | Exposes Distributed Replicated Block Device statistics up to version 8.4.                                                                                                       | Linux                                                              | no                 |
| `drm`                 | Exposes GPU card info from `/sys/class/drm/card?/device`.                                                                                                                       | Linux                                                              | no                 |
| `edac`                | Exposes error detection and correction statistics.                                                                                                                              | Linux                                                              | yes                |
| `entropy`             | Exposes available entropy.                                                                                                                                                      | Linux                                                              | yes                |
| `ethtool`             | Exposes ethtool statistics.                                                                                                                                                     | Linux                                                              | no                 |
| `exec`                | Exposes execution statistics.                                                                                                                                                   | Dragonfly, FreeBSD                                                 | yes                |
| `fibrechannel`        | Exposes FibreChannel statistics.                                                                                                                                                | Linux                                                              | yes                |
| `filefd`              | Exposes file descriptor statistics from `/proc/sys/fs/file-nr`.                                                                                                                 | Linux                                                              | yes                |
| `filesystem`          | Exposes filesystem statistics, such as disk space used.                                                                                                                         | Darwin, Dragonfly, FreeBSD, Linux, OpenBSD                         | yes                |
| `hwmon`               | Exposes hardware monitoring and sensor data from `/sys/class/hwmon`.                                                                                                            | Linux                                                              | yes                |
| `infiniband`          | Exposes network statistics specific to InfiniBand and Intel OmniPath configurations.                                                                                            | Linux                                                              | yes                |
| `interrupts`          | Exposes detailed interrupts statistics.                                                                                                                                         | Linux, OpenBSD                                                     | no                 |
| `ipvs`                | Exposes IPVS status from `/proc/net/ip_vs` and statistics from `/proc/net/ip_vs_stats`.                                                                                         | Linux                                                              | yes                |
| `ksmd`                | Exposes kernel and system statistics from `/sys/kernel/mm/ksm`.                                                                                                                 | Linux                                                              | no                 |
| `lnstat`              | Exposes Linux network cache statistics.                                                                                                                                         | Linux                                                              | no                 |
| `loadavg`             | Exposes load average.                                                                                                                                                           | Darwin, Dragonfly, FreeBSD, Linux, NetBSD, OpenBSD, Oracle Solaris | yes                |
| `logind`              | Exposes session counts from logind.                                                                                                                                             | Linux                                                              | no                 |
| `mdadm`               | Exposes statistics about devices in `/proc/mdstat`. Does nothing if no `/proc/mdstat` is present.                                                                               | Linux                                                              | yes                |
| `meminfo_numa`        | Exposes memory statistics from `/proc/meminfo_numa`.                                                                                                                            | Linux                                                              | no                 |
| `meminfo`             | Exposes memory statistics.                                                                                                                                                      | Darwin, Dragonfly, FreeBSD, Linux, NetBSD, OpenBSD                 | yes                |
| `mountstats`          | Exposes filesystem statistics from `/proc/self/mountstats`. Exposes detailed NFS client statistics.                                                                             | Linux                                                              | no                 |
| `netclass`            | Exposes network interface info from `/sys/class/net`.                                                                                                                           | Linux                                                              | yes                |
| `netdev`              | Exposes network interface statistics such as bytes transferred.                                                                                                                 | Darwin, Dragonfly, FreeBSD, Linux, OpenBSD                         | yes                |
| `netisr`              | Exposes netisr statistics.                                                                                                                                                      | FreeBSD                                                            | yes                |
| `netstat`             | Exposes network statistics from `/proc/net/netstat`. This is the same information as `netstat -s`.                                                                              | Linux                                                              | yes                |
| `network_route`       | Exposes network route statistics.                                                                                                                                               | Linux                                                              | no                 |
| `nfs`                 | Exposes NFS client statistics from `/proc/net/rpc/nfs`. This is the same information as `nfsstat -c`.                                                                           | Linux                                                              | yes                |
| `nfsd`                | Exposes NFS kernel server statistics from `/proc/net/rpc/nfsd`. This is the same information as `nfsstat -s`.                                                                   | Linux                                                              | yes                |
| `ntp`                 | Deprecated in `node_exporter`. Exposes local NTP daemon health to check time.                                                                                                   | any                                                                | no                 |
| `nvme`                | Exposes NVMe statistics.                                                                                                                                                        | Linux                                                              | yes                |
| `os`                  | Exposes os-release information.                                                                                                                                                 | Linux                                                              | yes                |
| `perf`                | Exposes perf-based metrics. **Warning**: Metrics are dependent on kernel configuration and settings.                                                                            | Linux                                                              | no                 |
| `powersupplyclass`    | Collects information on power supplies.                                                                                                                                         | Darwin, Linux                                                      | yes                |
| `pressure`            | Exposes pressure stall statistics from `/proc/pressure/`.                                                                                                                       | Linux kernel 4.20+ or `CONFIG_PSI`                                 | yes                |
| `processes`           | Exposes aggregate process statistics from `/proc`.                                                                                                                              | Linux                                                              | no                 |
| `qdisc`               | Exposes queuing discipline statistics.                                                                                                                                          | Linux                                                              | no                 |
| `rapl`                | Exposes various statistics from `/sys/class/powercap`.                                                                                                                          | Linux                                                              | yes                |
| `runit`               | Deprecated in `node_exporter`. Exposes service status from runit.                                                                                                               | any                                                                | no                 |
| `schedstat`           | Exposes task scheduler statistics from `/proc/schedstat`.                                                                                                                       | Linux                                                              | yes                |
| `selinux`             | Exposes SELinux statistics.                                                                                                                                                     | Linux                                                              | yes                |
| `slabinfo`            | Exposes slab statistics from `/proc/slabinfo`.                                                                                                                                  | Linux                                                              | no                 |
| `sockstat`            | Exposes various statistics from `/proc/net/sockstat`.                                                                                                                           | Linux                                                              | yes                |
| `softirqs`            | Exposes detailed softirq statistics from `/proc/softirqs`.                                                                                                                      | Linux                                                              | no                 |
| `softnet`             | Exposes statistics from `/proc/net/softnet_stat`.                                                                                                                               | Linux                                                              | yes                |
| `stat`                | Exposes various statistics from `/proc/stat`. This includes boot time, forks and interrupts.                                                                                    | Linux                                                              | yes                |
| `supervisord`         | Deprecated in `node_exporter`. Exposes service status from supervisord.                                                                                                         | any                                                                | no                 |
| `sysctl`              | Exposes sysctl values from `/proc/sys`.                                                                                                                                         | Linux                                                              | no                 |
| `systemd`             | Exposes service and system status from systemd.                                                                                                                                 | Linux                                                              | no                 |
| `tapestats`           | Exposes tape device statistics.                                                                                                                                                 | Linux                                                              | yes                |
| `tcpstat`             | Exposes TCP connection status information from `/proc/net/tcp` and `/proc/net/tcp6`. **Warning**: The current version has potential performance issues in high load situations. | Linux                                                              | no                 |
| `textfile`            | Collects metrics from files in a directory matching the filename pattern `*.prom`. The files must use [text-based exposition formats][formats].                                 | any                                                                | yes                |
| `thermal_zone`        | Exposes thermal zone and cooling device statistics from `/sys/class/thermal`.                                                                                                   | Linux                                                              | yes                |
| `thermal`             | Exposes thermal statistics.                                                                                                                                                     | Darwin                                                             | yes                |
| `time`                | Exposes the current system time.                                                                                                                                                | any                                                                | yes                |
| `timex`               | Exposes selected `adjtimex(2)` system call statistics.                                                                                                                          | Linux                                                              | yes                |
| `udp_queues`          | Exposes UDP total lengths of the `rx_queue` and `tx_queue` from `/proc/net/udp` and `/proc/net/udp6`.                                                                           | Linux                                                              | yes                |
| `uname`               | Exposes system information as provided by the uname system call.                                                                                                                | Darwin, FreeBSD, Linux, NetBSD, OpenBSD                            | yes                |
| `vmstat`              | Exposes statistics from `/proc/vmstat`.                                                                                                                                         | Linux                                                              | yes                |
| `wifi`                | Exposes Wi-Fi device and station statistics.                                                                                                                                    | Linux                                                              | no                 |
| `xfs`                 | Exposes XFS runtime statistics.                                                                                                                                                 | Linux kernel 4.4+                                                  | yes                |
| `zfs`                 | Exposes ZFS performance statistics.                                                                                                                                             | FreeBSD, Linux, Oracle Solaris                                     | yes                |
| `zoneinfo`            | Exposes zone statistics.                                                                                                                                                        | Linux                                                              | no                 |

## Run on Docker/Kubernetes

When you run {{< param "PRODUCT_NAME" >}} in a Docker container, bind mount the host root filesystem, procfs, and sysfs into the container.
Set `rootfs_path`, `procfs_path`, and `sysfs_path` to the paths where you mount them.

Some collectors require {{< param "PRODUCT_NAME" >}} to run with elevated privileges.
On some systems, the `timex` collector also requires the `SYS_TIME` capability.

## Example

This example uses a [`prometheus.scrape` component][scrape] to collect metrics from `prometheus.exporter.unix`:

```alloy
prometheus.exporter.unix "demo" { }

// Configure a prometheus.scrape component to collect unix metrics.
prometheus.scrape "demo" {
  targets    = prometheus.exporter.unix.demo.targets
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

Replace the following:

- _`<PROMETHEUS_REMOTE_WRITE_URL>`_: The URL of the Prometheus `remote_write` compatible server to send metrics to.
- _`<USERNAME>`_: The username to use for authentication to the `remote_write` API.
- _`<PASSWORD>`_: The password to use for authentication to the `remote_write` API.

[formats]: https://prometheus.io/docs/instrumenting/exposition_formats/
[scrape]: ../prometheus.scrape/

<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`prometheus.exporter.unix` has exports that can be consumed by the following components:

- Components that consume [Targets](../../../compatibility/#targets-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->
