---
canonical: https://grafana.com/docs/alloy/latest/troubleshoot/capture-telemetry/
description: Learn how to stream a copy of the traces that pass through Alloy to your computer, and explore it with SQL
menuTitle: Capture telemetry
title: Capture telemetry
weight: 400
---

# Capture telemetry

Telemetry capture streams a copy of the traces that pass through your {{< param "PRODUCT_NAME" >}} instances to your computer, on demand.
You explore the copy with SQL in DuckDB, so you can troubleshoot a problem, or check the volume and the quality of your telemetry, without a change to your pipelines and without a restart.

Use telemetry capture to:

- Find out which services send the most traces, and the biggest ones.
- Look at the slow or failing traces of one service.
- Try a filter or a sampling rate on real traffic, and see what it keeps.
- Check that your telemetry doesn't contain personal data before you send it to a vendor.

Capture works in two steps:

1. **Overview:** a _summary_ of every trace, with its number of spans, its size, and its errors, before any sampling. It shows how much passes through, and where it comes from.
1. **Drill-down:** a sample of the spans themselves, filtered and sampled on the instance, so only what you want crosses the network.

It works the same way on Kubernetes, in Docker, on virtual machines, and on bare metal.

{{< admonition type="note" >}}
Telemetry capture is experimental.
The configuration, the protocol, and the tables can change.
It records traces only.
{{< /admonition >}}

{{< admonition type="warning" >}}
A capture copies your production telemetry, including any personal data or secrets it contains, to your computer.
Read [Security][security] before you capture.
{{< /admonition >}}

## Before you begin

Before you begin, ensure you have the following:

- {{< param "PRODUCT_NAME" >}} instances that run the [OpenTelemetry Collector engine][otel-engine] with `alloy otel`. The tap is a component of that engine.
- {{< param "PRODUCT_NAME" >}} on your computer, to receive the copy. It's the same binary, run with `alloy otel`.
- [DuckDB][] 1.5 or later on your computer, with access to the internet the first time, to install its `otlp` community extension.
- A way to reach a port of each instance from your computer, such as `kubectl port-forward` or `ssh -L`.

## How capture works

Each instance has a _tap_: the last processor of each of its traces pipelines.
The tap passes everything on unchanged.
While nothing records, it costs almost nothing.

```text
  your applications
         │
         ▼
  Alloy instance ─────────────────────────────────────────► your backends
    └─ tap ─┬─► summaries (every trace) ──┐
            └─► filter ─► sampler ────────┴─► listener ◄══╗
                                                          ║ one gRPC stream, through
                                                          ║ kubectl port-forward or ssh -L
  your computer                                           ║
    Alloy (alloy otel) ─► tap receiver ═══════════════════╝
         ├─ spans ──────────────► DuckDB: lake
         └─ summaries, stats ───► DuckDB: tap_meta
```

You turn capture on with a _session file_ on each instance.
The file names a _destination_ of the tap, and the destination says where the copy may go.
The tap reads the file every few seconds, so a session starts, changes, and ends without a restart.

A destination that _listens_ waits for you to connect.
Your computer connects to it, says what to record, and receives the copy on the same connection.
That's what works through `kubectl port-forward` and `ssh -L`: both carry connections that start on your computer, and nothing else.

The copy is compressed with zstd.
Each connection gets its own copy, with its own filter and sampling rate, so two people can capture from the same instance at the same time.
If your computer falls behind, the tap drops what it can't send and counts it.
It never slows down your pipelines.

## Tap your instances

You change the configuration of your instances once.
After that, each capture is a change to the session file.

1. Add the `tap` extension to the configuration of each instance, with a destination that listens:

   ```yaml
   extensions:
     bearertokenauth/tap:
       token: ${env:TAP_TOKEN}
     tap:
       session: /etc/tap/session.yaml
       destinations:
         laptop:
           listen:
             endpoint: localhost:4320
             auth:
               authenticator: bearertokenauth/tap

   service:
     extensions: [bearertokenauth/tap, tap]
   ```

   {{< param "PRODUCT_NAME" >}} adds the tap to every traces pipeline, in memory, when the `tap` extension is in `service.extensions`.
   You don't edit your pipelines.

   `listen` takes the settings of a gRPC server, as the `otlp` receiver does: `endpoint`, `tls`, `auth`, `keepalive`, and so on.
   The endpoint is `localhost:4320` by default, so only a port-forward, or a program on the same machine, can reach it.
   Authentication is optional, and recommended.

1. Make the directory of the session file readable by the instance: a ConfigMap on Kubernetes, a bind mount in Docker, or a plain directory on a machine.
   The file can be missing. Without it, nothing records.

## Start a session

A session starts when the session file names a destination, and ends when it doesn't.

1. Write the session file on each instance:

   ```yaml
   sessions:
     - destination: laptop
   ```

   On Kubernetes, put it in the ConfigMap that each pod mounts, so one change reaches every pod.
   A change to a mounted ConfigMap takes about a minute to reach the pods.

1. Reach the tap of each instance from your computer, on its own local port.
   On Kubernetes, forward a port to each pod:

   ```shell
   kubectl port-forward --namespace <NAMESPACE> pod/<POD_1> 4321:4320
   kubectl port-forward --namespace <NAMESPACE> pod/<POD_2> 4322:4320
   ```

   On virtual machines and bare metal, forward a port over SSH to each machine:

   ```shell
   ssh -N -L 4321:localhost:4320 <HOST_1>
   ssh -N -L 4322:localhost:4320 <HOST_2>
   ```

   Replace the following:

   - _`<NAMESPACE>`_: The namespace of your {{< param "PRODUCT_NAME" >}} pods.
   - _`<POD_1>`_, _`<POD_2>`_: The names of your {{< param "PRODUCT_NAME" >}} pods.
   - _`<HOST_1>`_, _`<HOST_2>`_: The machines that run your {{< param "PRODUCT_NAME" >}} instances.

1. Start DuckDB on your computer, with two OTLP receivers: one for the spans, and one for the summaries and the tap's statistics.
   Keep the shell open while you capture:

   ```sql
   INSTALL otlp FROM community;
   LOAD otlp;
   ATTACH 'lake.duckdb' AS lake;
   ATTACH 'tap_meta.duckdb' AS tap_meta;
   SELECT * FROM otlp_serve('otlp:127.0.0.1:4318', catalog := 'lake', disable_auth := true);
   SELECT * FROM otlp_serve('otlp:127.0.0.1:4319', catalog := 'tap_meta', disable_auth := true);
   ```

1. Save the following configuration as `capture.yaml` on your computer:

   ```yaml
   receivers:
     tap:
       endpoints:
         - endpoint: localhost:4321
           tls: {insecure: true}
           headers: {authorization: "Bearer ${env:TAP_TOKEN}"}
         - endpoint: localhost:4322
           tls: {insecure: true}
           headers: {authorization: "Bearer ${env:TAP_TOKEN}"}
       processors:
         probabilistic_sampler:
           sampling_percentage: 1
           hash_seed: 22
       summaries: true

   exporters:
     otlphttp/lake:
       endpoint: http://127.0.0.1:4318
     otlphttp/meta:
       endpoint: http://127.0.0.1:4319

   service:
     pipelines:
       traces:
         receivers: [tap]
         exporters: [otlphttp/lake]
       logs:
         receivers: [tap]
         exporters: [otlphttp/meta]
       metrics:
         receivers: [tap]
         exporters: [otlphttp/meta]
   ```

   The `tap` receiver connects to each endpoint, and reconnects when a connection drops.
   Each endpoint takes the settings of a gRPC client, as the `otlp` exporter does.
   `processors` says what the taps record: here, 1 percent of the traces.
   `summaries` asks for a summary of every trace, before the sampling.

1. Run it:

   ```sh
   TAP_TOKEN=<TOKEN> alloy otel --config=capture.yaml
   ```

   Replace _`<TOKEN>`_ with the token of the `bearertokenauth/tap` extension of your instances.

The spans arrive in the `lake` catalog, and the summaries and statistics in the `tap_meta` catalog, so the tap's own records never mix with the telemetry you debug.

## Get an overview

The summaries describe every trace that passes through the taps, before the filter and the sampling.
Each record is one trace, as one instance saw it in one batch: an instance never knows when a trace ends, so a trace whose spans arrive in several batches, or on several instances, has several records.
Add them up by trace ID.

1. In the DuckDB shell, create a view with one row for each trace:

   ```sql
   CREATE VIEW traces AS
   SELECT
     trace_id,
     sum((log_attributes->>'spans')::BIGINT)::BIGINT  AS spans,
     sum((log_attributes->>'bytes')::BIGINT)::BIGINT  AS bytes,
     sum((log_attributes->>'errors')::BIGINT)::BIGINT AS errors,
     make_timestamp_ns(min((log_attributes->>'start_unix_nano')::BIGINT)) AS start_time,
     (max((log_attributes->>'end_unix_nano')::BIGINT) - min((log_attributes->>'start_unix_nano')::BIGINT)) / 1e6 AS duration_ms,
     any_value(log_attributes->>'root_service') AS root_service,
     any_value(log_attributes->>'root_span')    AS root_span
   FROM tap_meta.otlp_logs
   WHERE event_name = 'alloy.tap.trace_summary'
   GROUP BY trace_id;
   ```

   `bytes` is an estimate of the size of the spans.
   `root_service` and `root_span` are empty for a trace whose root span hasn't passed through a tap.

1. See which services start the most traffic:

   ```sql
   SELECT root_service, count(*) AS traces, sum(spans) AS spans,
          format_bytes(sum(bytes)::BIGINT) AS size, sum(errors) AS errors
   FROM traces GROUP BY ALL ORDER BY sum(bytes) DESC;
   ```

1. Find the biggest traces:

   ```sql
   SELECT trace_id, root_service, root_span, spans, format_bytes(bytes) AS size, duration_ms
   FROM traces ORDER BY bytes DESC LIMIT 10;
   ```

The query shows the totals so far, while the capture runs.

## Drill down

The spans the taps keep, after the filter and the sampling, are in the `lake.otlp_traces` table, one row for each span.
The columns come from the [DuckDB OTLP extension][duckdb-otlp].

1. Find the slowest operations:

   ```sql
   SELECT service_name, name, count(*) AS spans,
          round(avg(duration_time_unix_nano) / 1e6, 2) AS avg_ms,
          round(max(duration_time_unix_nano) / 1e6, 2) AS max_ms,
          count(*) FILTER (WHERE status_code = 2) AS errors
   FROM lake.otlp_traces GROUP BY ALL ORDER BY avg_ms DESC LIMIT 10;
   ```

1. Look at the spans of one trace:

   ```sql
   SELECT start_time_unix_nano, service_name, name,
          duration_time_unix_nano / 1e6 AS ms, span_attributes
   FROM lake.otlp_traces
   WHERE trace_id = '<TRACE_ID>'
   ORDER BY start_time_unix_nano;
   ```

   Replace _`<TRACE_ID>`_ with a trace ID from the overview or the previous query.
   A big trace from the overview is only in this table if the sampling kept it.

1. Check what the taps kept and dropped:

   ```sql
   SELECT service_instance_id, name, max(int_value) AS value
   FROM tap_meta.otlp_metrics_sum
   WHERE name LIKE 'alloy.tap.%'
   GROUP BY ALL ORDER BY ALL;
   ```

   Each tap reports its statistics for your connection when it starts, and every 15 seconds after.
   They count from the start of the connection:

   | Statistic                  | Description                                                                                   |
   | -------------------------- | --------------------------------------------------------------------------------------------- |
   | `alloy.tap.spans.seen`     | The spans that passed through the tap.                                                        |
   | `alloy.tap.spans.skipped`  | The spans the tap dropped because your connection fell behind. They're missing from both tables. |
   | `alloy.tap.spans.kept`     | The spans that the filter and the sampling kept.                                              |
   | `alloy.tap.spans.sent`     | The spans the tap sent to you.                                                                |
   | `alloy.tap.summaries.sent` | The summaries the tap sent to you.                                                            |

## Change what you record

The `processors` of the `tap` receiver are the settings of the OpenTelemetry Collector `filter` and `probabilistic_sampler` processors, applied on the instance, in that order:

- `filter` drops the spans that match a condition, so the condition describes what you don't want.
- `probabilistic_sampler` keeps or drops a whole trace, based on its trace ID, so the traces you record are complete.
  Every instance with the same `hash_seed` keeps the same traces.

The following example records 10 percent of the traces, without the spans of the `healthcheck` service:

```yaml
receivers:
  tap:
    processors:
      filter:
        traces:
          span: ['resource.attributes["service.name"] == "healthcheck"']
      probabilistic_sampler:
        sampling_percentage: 10
        hash_seed: 22
```

To change what you record, change the configuration and run `alloy otel` again.
The taps apply the change at once, to your connection only.

Without `processors`, the receiver records what the session file says.
The session file takes the same `processors` under each session, and without them, the taps record everything.

## Send the copy instead

A destination can also send the copy, with the OTLP/HTTP protocol, to a receiver that the instances can reach, such as a DuckDB in your cluster.
It takes the settings of the `otlphttp` exporter: `endpoint`, `tls`, `auth`, `headers`, and so on.

```yaml
extensions:
  tap:
    session: /etc/tap/session.yaml
    destinations:
      incluster:
        endpoint: http://duckdb.<NAMESPACE>.svc:4318
```

A session that names it sends the copy, with the session file's `processors`, until the file stops naming it.
Use this to capture for a long time, or from many instances, without a port-forward to each.
It doesn't send summaries.

## Security

The copy contains your production telemetry.
Keep the following in mind:

- **The session file can't say where to send.** It only names one of the destinations, which are in the configuration of your instances. Whoever can change the file can start and stop a session, but can't send your traces anywhere else.
- **Keep the listener on `localhost`.** Then only a port-forward, or a program on the same machine, can reach it, and a port-forward needs the permission to forward ports to the pod.
- **Set authentication.** Any program on the instance's machine can reach `localhost`. On your computer, any program, and any web page in your browser, can reach the local end of a port-forward.
- **Use TLS for a listener that isn't on `localhost`.** Through a plain port-forward, the receiver sends the token as a header, because the stock authentication extensions refuse to send credentials without TLS.
- **End the session when you finish.** Remove the destination from the session file. Every stream ends, and the taps go back to doing nothing.
- **Delete the DuckDB files when you finish.** They hold a copy of the spans.

## Limits

- Traces only. The tap doesn't copy logs, metrics, or profiles.
- One session at a time in the session file.
- One port-forward for each instance. At most 4 connections to each instance.
- Each connection has a buffer of 64 MB on the instance. When it's full, the tap drops spans for that connection, and counts them in its statistics.
- A summary is one trace, as one instance saw it in one batch. Add them up by trace ID, as the queries in [Get an overview][overview] do.

## Next steps

- [Debug {{< param "PRODUCT_NAME" >}}][debug]
- [The OpenTelemetry Collector engine][otel-engine]
- [The DuckDB OTLP extension][duckdb-otlp]

[DuckDB]: https://duckdb.org
[duckdb-otlp]: https://github.com/smithclay/duckdb-otlp
[otel-engine]: ../../set-up/otel_engine/
[debug]: ../debug/
[security]: #security
[overview]: #get-an-overview
