---
aliases:
- /docs/alloy/latest/reference/components/loki/loki.buffer/
canonical: https://grafana.com/docs/alloy/latest/reference/components/loki/loki.buffer/
title: loki.buffer
labels:
  stage: experimental
  products:
    - oss
description: The loki.buffer component keeps a bounded on-disk copy of log entries and replays the ones that match a selector on request.
---

# `loki.buffer`

{{< docs/shared lookup="stability/experimental.md" source="alloy" version="<ALLOY_VERSION>" >}}

The `loki.buffer` component keeps a bounded on-disk copy of log entries that your pipeline doesn't otherwise send anywhere, such as logs you drop to reduce costs.
When you add an `active` block, `loki.buffer` replays the recent entries that match the block's selector to the receivers in `forward_to`, and forwards new matching entries there until the activation ends.

`loki.buffer` stores entries in partitions.
Each partition is a ring buffer on disk with its own size limit, age limit, and replay lookback.
An entry goes to the partition named by the value of its partition label, `__buffer_partition__` by default.
`loki.buffer` removes the partition label before it stores the entry.

`loki.buffer` queues up to 10,000 entries for writing to disk.
When the queue is full, it waits for space by default, which slows down the components that send to it, like `loki.write` does.
Set `block_on_overflow` to `false` to drop entries instead.
When the disk is almost full, `loki.buffer` removes the oldest entries of a partition to make room for new ones, so a full disk shortens how far back the partition reaches instead of stopping new entries.
It keeps two segments of free space, at most 8 MiB per partition.
If it can't make room, or writing fails for another reason, `loki.buffer` drops the entry and logs a warning.
Those entries are ones your pipeline already chose not to send, so a failed write only leaves a gap in what a later replay can send, and doesn't stall the rest of the pipeline.
`loki.buffer` counts dropped entries in the `loki_buffer_dropped_entries_total` metric.

You can specify multiple `loki.buffer` components by giving them different labels.

## Usage

```alloy
loki.buffer "<LABEL>" {
  forward_to = <RECEIVER_LIST>

  partition {
    name = "<PARTITION_NAME>"
  }
}
```

## Arguments

You can use the following arguments with `loki.buffer`:

| Name                | Type                 | Description                                                         | Default                  | Required |
| ------------------- | -------------------- | ------------------------------------------------------------------- | ------------------------ | -------- |
| `forward_to`        | `list(LogsReceiver)` | List of receivers to send replayed and forwarded log entries to.    |                          | yes      |
| `block_on_overflow` | `bool`               | Whether to wait for space instead of dropping entries when full.    | `true`                   | no       |
| `partition_label`   | `string`             | Label whose value names the partition an entry is stored in.        | `"__buffer_partition__"` | no       |
| `replay_max_bytes`  | `string`             | Maximum number of bytes to replay for one activation.               | `"256MiB"`               | no       |
| `replay_rate_limit` | `string`             | Maximum number of bytes per second to replay across all partitions. | `"1MiB"`                 | no       |

`loki.buffer` drops entries without the partition label, and entries whose partition label doesn't name a configured partition.

The `replay_max_bytes` and `replay_rate_limit` arguments use the size of the log line and its structured metadata, not the size on disk.
When a replay reaches `replay_max_bytes`, it stops and doesn't send the remaining entries.

## Blocks

You can use the following blocks with `loki.buffer`:

| Block                    | Description                                         | Required |
| ------------------------ | --------------------------------------------------- | -------- |
| [`active`][active]       | Requests a replay of entries that match a selector. | no       |
| [`partition`][partition] | Configures a partition.                             | no       |

You can use each block multiple times.

[active]: #active
[partition]: #partition

### `active`

The `active` block requests a replay of buffered entries that match a selector.

| Name       | Type     | Description                                                                  | Default | Required |
| ---------- | -------- | ---------------------------------------------------------------------------- | ------- | -------- |
| `from`     | `string` | Start of the activation as an RFC 3339 timestamp. Identifies the activation. |         | yes      |
| `selector` | `string` | LogQL stream selector and line filter expressions that select entries.       |         | yes      |
| `until`    | `string` | End of the activation as an RFC 3339 timestamp. Must be after `from`.        |         | yes      |

The `selector` argument supports the same syntax as the `selector` argument of the [`stage.match`][stage.match] block of `loki.process`.
`loki.buffer` matches it against the labels of an entry without the partition label.

An activation is identified by its `selector` and `from` arguments.
When `loki.buffer` first applies a configuration with an activation whose `until` time is in the future, it records the current time as the handoff time.
It then replays, from every partition, the entries that it stored before the handoff, that match the selector, and whose timestamp is at most the partition's lookback before the handoff.
`loki.buffer` replays entries oldest first, and adds the structured metadata `__adaptive_logs_replayed__` to each replayed entry, with the name of the partition as its value.

`loki.buffer` replays an activation once.
Changing the `until` argument doesn't replay it again.
If an activation is missing from an applied configuration, or its `until` time has passed, its replay ends.
If the same activation is active again later, `loki.buffer` replays it again with a new handoff time.

From the handoff until the `until` time, `loki.buffer` sends entries that match the selector of an activation to the receivers in `forward_to` instead of storing them.
It removes the partition label from those entries and leaves them otherwise unchanged, without the `__adaptive_logs_replayed__` structured metadata.
Each entry that matches an activation is either replayed or forwarded, never both.
`loki.buffer` keeps up to 1,000 entries to forward in memory.
When a receiver is slow, further entries wait on disk in the data directory, so a slow receiver doesn't slow down storing other entries.
When Alloy stops, `loki.buffer` writes the entries that are still waiting to disk and forwards them after it starts again.
Entries waiting on disk can use up to 256 MiB.
Entries to forward come before stored entries: when the disk is almost full, `loki.buffer` removes the oldest stored entries of any partition to make room for them.
When the spool is still full, or writing to it fails, `loki.buffer` keeps the entries in memory and stops taking new entries until the receivers catch up.
If `block_on_overflow` is `false`, it drops those entries instead.
Forwarded entries don't count towards `replay_max_bytes` or `replay_rate_limit`.

`loki.buffer` replays activations one at a time.
It doesn't send an entry again if an earlier replay already sent it.

`loki.buffer` saves activations and replay progress in its data directory, so a restart doesn't replay an activation again and an interrupted replay continues where it stopped.
It saves replay progress once per second, so a crash can send up to one second of replayed entries again.

### `partition`

The `partition` block configures a partition.

| Name        | Type       | Description                                                         | Default   | Required |
| ----------- | ---------- | ------------------------------------------------------------------- | --------- | -------- |
| `name`      | `string`   | Name of the partition. Must be unique.                              |           | yes      |
| `lookback`  | `duration` | How far before the handoff time a replay reads from the partition.  | `"15m"`   | no       |
| `max_age`   | `duration` | How long the partition keeps entries after writing them.            | `"1h"`    | no       |
| `max_bytes` | `string`   | Maximum size of the partition on disk.                              | `"64MiB"` | no       |

The `name` argument can only contain letters, digits, `_`, `.`, and `-`, and must start with a letter or a digit.

The `max_bytes` argument must be at least `1MiB`.
The `lookback` argument must be greater than 0 and at most `max_age`.

`loki.buffer` stores each partition as a series of compressed segments in its data directory, and removes the oldest segment when the partition is larger than `max_bytes` or when the newest entry of the segment was written more than `max_age` ago.
Because `loki.buffer` removes whole segments, a partition can briefly be larger than `max_bytes` and keep entries longer than `max_age`.

When you remove a `partition` block, `loki.buffer` deletes the data of that partition.
It also deletes the data of partitions that aren't in the configuration when it starts.

## Exported fields

The following fields are exported and can be referenced by other components:

| Name       | Type           | Description                                                   |
| ---------- | -------------- | ------------------------------------------------------------- |
| `receiver` | `LogsReceiver` | A value that other components can use to send log entries to. |

## Component health

`loki.buffer` is reported as unhealthy if given an invalid configuration, and for one minute after an operation on its data directory fails, for example writing an entry, the spool or the activation state.
The health message names the error.

## Debug information

`loki.buffer` doesn't expose any component-specific debug information.

## Debug metrics

The following Prometheus metrics are exposed:

| Name                                        | Type      | Description                                                                            |
| ------------------------------------------- | --------- | -------------------------------------------------------------------------------------- |
| `loki_buffer_bytes`                         | `gauge`   | Bytes a partition uses on disk.                                                        |
| `loki_buffer_captured_bytes_total`          | `counter` | Bytes of log lines and structured metadata written to a partition.                     |
| `loki_buffer_captured_entries_total`        | `counter` | Number of entries written to a partition.                                              |
| `loki_buffer_dropped_entries_total`         | `counter` | Number of entries that were neither stored nor forwarded, by `reason`.                 |
| `loki_buffer_effective_retention_seconds`   | `gauge`   | Estimated time a partition keeps entries.                                              |
| `loki_buffer_flushed_bytes_total`           | `counter` | Bytes of log lines and structured metadata replayed from a partition.                  |
| `loki_buffer_flushed_entries_total`         | `counter` | Number of entries replayed from a partition.                                           |
| `loki_buffer_forward_spooled_entries_total` | `counter` | Number of entries to forward that waited on disk.                                      |
| `loki_buffer_forwarded_bytes_total`         | `counter` | Bytes of log lines and structured metadata forwarded because they match an activation. |
| `loki_buffer_forwarded_entries_total`       | `counter` | Number of entries forwarded because they match an activation.                          |
| `loki_buffer_replay_skipped_entries_total`  | `counter` | Number of matching entries not replayed because an earlier replay already sent them.   |

The effective retention is the lower of `max_age` and `max_bytes` divided by the recent ingest rate of the partition.

The `reason` label of `loki_buffer_dropped_entries_total` has one of the following values:

- **`disk_full`:** The disk is full. Entries to forward are only dropped this way when `block_on_overflow` is `false`.
- **`forward_spool_full`:** The entry matches an activation, the disk space for entries waiting to be forwarded is full, and `block_on_overflow` is `false`.
- **`queue_full`:** The queue of entries waiting to be written is full and `block_on_overflow` is `false`.
- **`unknown_partition`:** The entry has no partition label, or its value doesn't name a configured partition.
- **`write_error`:** Writing the entry to disk failed for another reason. Entries to forward are only dropped this way when `block_on_overflow` is `false`.

The `partition` label is empty for the `queue_full` and `unknown_partition` reasons.

`loki.buffer` logs a warning when the effective retention of a partition is shorter than its lookback.

## Example

The following example receives logs over HTTP, sends everything except debug logs to Loki, and keeps the debug logs in a buffer.
When you add the `active` block, `loki.buffer` sends the debug logs of the `checkout` job from the 15 minutes before the configuration was applied to Loki, and keeps sending new ones until the `until` time.

```alloy
loki.source.api "default" {
  http {
    listen_address = "0.0.0.0"
    listen_port    = 3500
  }
  forward_to = [loki.process.live.receiver, loki.process.to_buffer.receiver]
}

loki.process "live" {
  forward_to = [loki.write.default.receiver]

  stage.match {
    selector = `{level="debug"}`
    action   = "drop"
  }
}

loki.process "to_buffer" {
  forward_to = [loki.buffer.debug.receiver]

  stage.match {
    selector = `{level!="debug"}`
    action   = "drop"
  }

  stage.static_labels {
    values = {
      "__buffer_partition__" = "debug-logs",
    }
  }
}

loki.buffer "debug" {
  forward_to = [loki.write.default.receiver]

  partition {
    name      = "debug-logs"
    max_bytes = "256MiB"
    max_age   = "2h"
    lookback  = "15m"
  }

  active {
    selector = `{job="checkout"}`
    from     = "2026-12-01T10:02:00Z"
    until    = "2026-12-01T11:02:00Z"
  }
}

loki.write "default" {
  endpoint {
    url = "http://localhost:3100/loki/api/v1/push"
  }
}
```

[stage.match]: ../loki.process/#stagematch
<!-- START GENERATED COMPATIBLE COMPONENTS -->

## Compatible components

`loki.buffer` can accept arguments from the following components:

- Components that export [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-exporters)

`loki.buffer` has exports that can be consumed by the following components:

- Components that consume [Loki `LogsReceiver`](../../../compatibility/#loki-logsreceiver-consumers)

{{< admonition type="note" >}}
Connecting some components may not be sensible or components may require further configuration to make the connection work correctly.
Refer to the linked documentation for more details.
{{< /admonition >}}

<!-- END GENERATED COMPATIBLE COMPONENTS -->