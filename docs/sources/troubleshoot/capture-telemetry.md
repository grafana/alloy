---
canonical: https://grafana.com/docs/alloy/latest/troubleshoot/capture-telemetry/
description: Learn how to record a copy of your traces on Kubernetes, and explore it with SQL and Grafana dashboards
menuTitle: Capture telemetry
title: Capture telemetry on Kubernetes
weight: 400
---

# Capture telemetry on Kubernetes

Telemetry capture records a copy of the traces that pass through your {{< param "PRODUCT_NAME" >}} instances into a temporary _capture session_ inside your Kubernetes cluster.
You explore the copy with SQL queries and a Grafana dashboard, so you can troubleshoot a problem, or check the quality and volume of your telemetry, without sending it anywhere.

Use telemetry capture to:

- Find out why a service produces slow or failing traces.
- Check which services send the most telemetry, and where the volume comes from.
- Try a filter or a sampling rate on real traffic, and see what it would keep.
- Check that your telemetry doesn't contain personal data before you send it to a vendor.

You add one extension to your {{< param "PRODUCT_NAME" >}} instances.
The extension adds a tap processor to each of their traces pipelines, which passes the data on unchanged.
The data stays in your cluster, and only the results of the queries you run reach your computer.

{{< admonition type="warning" >}}
A capture session stores a copy of your production telemetry, including any personal data or secrets that it contains.
The session requires an access token for everything, and listens only behind its gateway, but the connections between your instances and the session aren't encrypted.
Whoever can read the token's Secret, or run `kubectl exec` in the session's pod, can read the spans.
Reach the session only with port-forwarding, limit who can use `kubectl` in the namespace, and delete the session when you finish.
{{< /admonition >}}

{{< admonition type="note" >}}
Telemetry capture is experimental.
The Helm values, the component, the protocol, and the dashboard can change.
It records traces only.
{{< /admonition >}}

## Before you begin

Before you begin, ensure you have the following:

- {{< param "PRODUCT_NAME" >}} instances that run the OpenTelemetry Collector engine with `alloy otel`. The tap is a component of that engine.
<!-- TODO: The Helm chart runs `alloy run`, so a chart-deployed {{< param "PRODUCT_NAME" >}} can't be tapped yet. Add a tap for the default engine, then replace this requirement. -->
- To use the Helm chart: a Kubernetes cluster, [Helm][] and [kubectl][] with your context pointing at the cluster, and access from the cluster to the internet when you start a session. The session downloads a Grafana plugin from GitHub, and DuckDB extensions from the DuckDB community.
- To not use it, on bare metal, in Docker, or in a custom Kubernetes setup: a place to run DuckDB. Refer to [Capture without the Helm chart][manual].

## How capture works

Every {{< param "PRODUCT_NAME" >}} instance that runs the OpenTelemetry Collector engine can have a _tap_: the last processor of each of its traces pipelines, so it sees the traces as the exporters receive them.
The tap passes everything on unchanged.
While a session exists, it also sends a copy of the traces to the session, through the processors you chose.
Without a session, it does nothing.

The tap and the session talk in two separate ways:

1. **The tap polls a session file.** The file says whether a session runs, which destination it sends to, and what to record. The tap reads it every few seconds, so a session starts, changes, and ends without a restart of your instances.
2. **The tap sends the copy over the network.** It sends OTLP/HTTP to a _destination_, which is a DuckDB that stores the traces and answers SQL queries. The destinations are defined in the tap extension's settings, in your collector's configuration. The session file can only name one of them, not give an address.

The copy goes through the same kind of components as a collector pipeline, built from the standard ones: the `filter` and `probabilistic_sampler` processors, then the `otlphttp` exporter, with its sending queue and retries.
You configure the processors in the session file. You can't choose other components: the tap is always the source, and a destination you defined is always where it goes.

```text
  your applications
         │
         ▼
  Alloy instance ──────────────────────────────► your backends
    └─ tap ─► filter ─► probabilistic_sampler ─► otlphttp exporter
       ▲                                                 │
       │                      2. sends a copy over OTLP/HTTP
       │                                                 ▼
       │         ┌─ capture session ─────────────────────────┐
       │         │  DuckDB (lake) ──► Grafana                │
       │         │  start                                    │
       │         └───────────┬───────────────────────────────┘
       │ 1. polls            │ writes
       │ the file            ▼
       └──────── session file (a ConfigMap of the release, or any file)
```

The session file is YAML with a list of sessions. Each names one of the destinations of the `tap` extension, and optionally has the settings of the processors:

```yaml
sessions:
  - destination: capture
    processors:
      probabilistic_sampler:
        sampling_percentage: 10
```

The file can't say where to send. Whoever can write it can start and stop a session, and choose what it records, but can't make the tap send to another place. To add or change a destination, change the configuration of the collector.

With the Helm chart, a session is a Kubernetes Job that runs one pod with these containers:

- **gateway** is the only container that listens on the pod's address. It requires an access token for everything below, and passes the request on. The other containers listen on `127.0.0.1` only and have no login of their own.
- **DuckDB** receives the traces that the taps send, and stores them in a _lake_ of Parquet files. It also answers SQL queries over the Model Context Protocol (MCP).
- **Grafana** shows a dashboard of the same data.
- **export** downloads one trace as OTLP/JSON.
- **start** is a small container that starts DuckDB's OTLP receiver and waits until it listens. It never receives any telemetry itself, and the session's pod has no Kubernetes credentials: the session file belongs to the release, not to the session, so nothing in the session can change where your traces go.

The chart installs a template for the session, and a Service in front of it, but it starts nothing.
By default the lake is in memory, so nothing the session records is written to a disk, and it's gone with the pod. To keep a recording, put the lake on a volume, ideally an encrypted one. Refer to [Keep a recording][keep].
A session stops by itself after its deadline, 8 hours by default, so a forgotten session doesn't run forever. You can delete it sooner.

The access token is in the Secret `<CAPTURE_SERVICE>-auth`, which the chart creates with a random value, or in the Secret that `capture.security.existingSecret` names. Whoever can read it can read the spans of a session.

## Capture with the Helm chart

The chart takes care of the session. You change your instances once, and then each session is three commands.

1. Install the session template, by upgrading your {{< param "PRODUCT_NAME" >}} Helm release:

   ```sh
   helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values --set capture.enabled=true
   ```

   Replace _`<RELEASE_NAME>`_ with the name of your release, and _`<NAMESPACE>`_ with its namespace.
   The session template and its Service are named _`<CAPTURE_SERVICE>`_: your release name followed by `-capture`. If the release name doesn't contain `alloy`, the chart adds it: a release named `prod` gives `prod-alloy-capture`.

1. Tap your instances, once. Add the `tap` extension to each instance's configuration, with the destination that sends to the session's Service, and mount the session file, the ConfigMap that the chart creates, in its pod:

   ```yaml
   extensions:
     tap:
       session: /etc/tap/session.yaml
       destinations:
         capture:
           endpoint: http://<CAPTURE_SERVICE>.<NAMESPACE>.svc:4318
           headers:
             Authorization: "Bearer ${env:TAP_TOKEN}"
   service:
     extensions: [tap]
   ```

   A destination takes the settings of an OTLP/HTTP client, as the `otlphttp` exporter does: `endpoint`, `tls`, `auth`, `headers`, `timeout`, and so on. It is in your configuration, not in the session file, on purpose: the people who can change the session file can't make the tap send somewhere else.

   ```yaml
   containers:
     - name: alloy
       env:
         # The access token of the session's gateway.
         - name: TAP_TOKEN
           valueFrom:
             secretKeyRef:
               name: <CAPTURE_SERVICE>-auth
               key: token
       volumeMounts:
         - name: tap
           mountPath: /etc/tap
           readOnly: true
   volumes:
     - name: tap
       configMap:
         name: <CAPTURE_SERVICE>-tap
         optional: true
   ```

   <!-- TODO: Add chart values, such as `tap.enabled`, that render both snippets, once the chart can run the engine that has the tap. Today you edit your own manifests, and keep the names in both snippets in sync by hand. -->

   The instances must be in the namespace of the release, because a pod can mount only ConfigMaps of its own namespace. Restart them after the change.

1. Start a session. Create the Job, and then turn the session on, which is a change to your release, with the permissions that changing your collector's configuration needs:

   ```sh
   kubectl create job my-session --namespace <NAMESPACE> --from=cronjob/<CAPTURE_SERVICE>
   kubectl wait --namespace <NAMESPACE> --for=condition=Ready pod --selector job-name=my-session --timeout=10m
   helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values --set capture.session.enabled=true
   ```

   The session takes about a minute to become ready the first time, and your instances start to send within about a minute after you turn the session on.
   You can turn the session on before the pod is ready: the taps queue what they can't send, and retry. The dashboard shows how many spans they sent and how many reached the lake.
   Only one session of a release can run at a time, because the Service routes to the pod of one.

1. Read the access token, and open Grafana. Look at the [dashboard][dashboard]. The browser asks for a user and a password: the user is `capture`, and the password is the token.

   ```sh
   kubectl get secret --namespace <NAMESPACE> <CAPTURE_SERVICE>-auth --output jsonpath='{.data.token}' | base64 --decode
   kubectl port-forward --namespace <NAMESPACE> service/<CAPTURE_SERVICE> 3000:3000 8000:8000 8765:8765
   ```

1. Finish when you are done. Turn the session off first, so the taps stop sending, and then delete the Job. The telemetry the session stored goes with it:

   ```sh
   helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values --set capture.session.enabled=false
   kubectl delete job my-session --namespace <NAMESPACE>
   ```

   The taps stop within about a minute of the change. If you delete the Job and leave the session on, the taps keep trying to send to a Service that has no pods, and queue what they can't send, up to their buffer.

The chart has the following optional values. A change applies to the next session you start:

| Value                       | Default  | Description                                                                                                                                    |
| --------------------------- | -------- | ---------------------------------------------------------------------------------------------------------------------------------------------- |
| `capture.deadlineSeconds`   | `28800`  | How long a session can run before it stops by itself. The default is 8 hours.                                                                  |
| `capture.session.processors` | 0.001% of traces | What the taps record: the settings of the `filter` and `probabilistic_sampler` processors. The default records a few traces, to show something in DuckDB without sending much. Refer to [Choose what to record][choose]. |
| `capture.ingestBuffer.size` | `1Gi`    | The size of the lake that a session fills. A session that fills it fails.                                                                     |
| `capture.ingestBuffer.medium` | `Memory` | Where the lake lives when it isn't on a volume. `Memory` writes nothing to a disk, and the lake counts against the memory limit of `capture.duckdb` (3Gi by default). Empty uses the disk of the node. |
| `capture.security.existingSecret` | empty | A Secret you manage, with the access token in its `token` key (letters, digits, and `-._~+`). Use it when you render the chart without a cluster, for example with `helm template` or Argo CD, because the chart can't read a token that it generated back there. |
| `capture.duckdb.lockdown`   | `true`   | Locks down the DuckDB of the MCP server: SQL can read and write the lake only, not other files, and can't load extensions or change settings. |
| `capture.networkPolicy.enabled` | `false` | Creates a NetworkPolicy that only lets the pods that match `capture.networkPolicy.collectorSelector` reach the session's OTLP port. Needs a network plugin that enforces it. |
| `capture.ingestBuffer.persistence.enabled` | `false` | Put the lake on a volume that Kubernetes creates for the session, instead of the disk of the pod. Refer to [Keep a recording][keep]. |
| `capture.ingestBuffer.persistence.storageClass` | `""` | The StorageClass of that volume. Empty is the default class of the cluster. It must be block storage that one node mounts, such as a cloud disk. |
| `capture.ingestBuffer.persistence.accessModes` | `[ReadWriteOnce]` | The access modes of that volume. |
| `capture.queryBuffer.size`  | `1Gi`    | How much disk the DuckDB of the SQL endpoint and the DuckDB of the Grafana data source can use for big queries. A query that needs more fails. |

The containers of a session each have resources you can set. Each container takes a `resources` block with `requests` and `limits`, as a Kubernetes container does. The `duckdb`, `grafana` and `export` containers also take a `memoryLimit`, which is the memory limit of the DuckDB inside them, such as `1GB`. Keep it below the container's memory limit:

| Value                              | Default                                 | Description                                                                                  |
| ---------------------------------- | --------------------------------------- | -------------------------------------------------------------------------------------------- |
| `capture.duckdb.resources`         | 512Mi requested, 1536Mi limit           | The container that receives what the taps send and answers SQL over MCP.                    |
| `capture.duckdb.memoryLimit`       | `1GB`                                   | The memory limit of its DuckDB.                                                              |
| `capture.grafana.resources`        | 512Mi requested, 1536Mi limit           | The Grafana container.                                                                       |
| `capture.grafana.memoryLimit`      | `600MB`                                 | The memory limit of the DuckDB in Grafana's data source, which runs the dashboards' queries. |
| `capture.export.resources`         | 64Mi requested, 768Mi limit             | The container that downloads a trace as OTLP/JSON.                                           |
| `capture.export.memoryLimit`       | `600MB`                                 | The memory limit of its DuckDB.                                                              |
| `capture.start.resources`          | 32Mi requested, 128Mi limit             | The container that starts DuckDB's OTLP receiver.                                            |

A trace of several hundred megabytes needs a bigger `duckdb` container, or the container is killed for running out of memory (`OOMKilled`, exit code 137). As a rule of thumb, set the memory limit of the container to about twice its `memoryLimit`. For example:

```yaml
capture:
  duckdb:
    resources:
      requests: {cpu: 200m, memory: 1Gi}
      limits: {memory: 4Gi}
    memoryLimit: 3GB
```

To record more or less, refer to [Choose what to record][choose].
To turn capture off completely, upgrade your release with `capture.enabled=false`, and remove the `tap` extension and the mounted ConfigMap from your instances.

The chart can also limit who may change the session file. With `capture.admission.enabled=true` and `capture.admission.allowedGroups`, a `ValidatingAdmissionPolicy` only lets members of those groups create, change, or delete the ConfigMap. Use the groups that may change your collector's configuration, and whatever applies your release, such as the service account of Flux. It needs Kubernetes 1.30 or later.

## Capture without the Helm chart

Use this on bare metal, in Docker, or in a Kubernetes setup that you manage yourself. You do what the chart does for a session.

1. Run a DuckDB that receives the copy and stores it in a lake. For example, in a `duckdb` shell that stays open while the session lasts:

   ```sql
   INSTALL otlp FROM community; INSTALL ducklake; INSTALL sqlite;
   LOAD otlp; LOAD ducklake; LOAD sqlite;
   ATTACH 'ducklake:sqlite:/data/lake.sqlite' AS lake (DATA_PATH '/data/lake/');
   SELECT * FROM otlp_serve('otlp:0.0.0.0:4318', catalog := 'lake', disable_auth := true);
   ```

   <!-- TODO: Ship the session as a container image, or a Compose file, with the SQL views (`spans`, `trace_summary`, `tap_stats`) and the Grafana dashboard, so this step is one command. Today you get the raw `otlp_*` tables only. -->

   The tap sends stock OTLP/HTTP, so another OTLP receiver also works, but the dashboard and the views below need this DuckDB.

1. Tap your instances, once. Add the `tap` extension to each instance's configuration, as in the Helm steps, with a path that you choose.
   Make the directory of that file readable by the instance: a bind mount in Docker, a ConfigMap you create yourself on Kubernetes, or a plain directory on a machine.

1. Define the destination in the `tap` extension's settings, with `endpoint: http://<DUCKDB_HOST>:4318`, and start the session by writing the session file. End it by deleting the file:

   ```sh
   printf 'sessions:\n  - destination: capture\n' > /etc/tap/session.yaml
   ```

   Your instances start to send within `reload_interval`, which is 10 seconds by default. Add a `processors` block to the session to record less than everything.
   <!-- TODO: A file that nobody removes keeps the taps sending to an address that may be gone. Add a health check so a tap stops when the session's DuckDB is down. -->

## The tap extension

The `tap` extension has the following settings:

| Setting           | Default | Description                                                                                                                         |
| ----------------- | ------- | ----------------------------------------------------------------------------------------------------------------------------------- |
| `session`         |         | Required. The path of the session file. While the file is missing or empty, the tap does nothing.                                   |
| `reload_interval` | `10s`   | How often the tap reads the file.                                                                                                   |
| `destinations`    |         | Required. The places a session may send to, by name. Each takes the settings of an OTLP/HTTP client, as the `otlphttp` exporter does: a required `endpoint`, and optionally `tls`, `auth`, `headers`, `timeout`, and so on. Names use lowercase letters, digits, dashes, and underscores. An unknown setting is an error. |
| `queue_directory` |         | A directory the instance can write to. The traces a session hasn't sent yet are kept there, so a restart of the instance doesn't lose them. Without it, they are kept in memory. |

The session file has the following keys:

| Key                            | Description                                                                                                    |
| ------------------------------ | -------------------------------------------------------------------------------------------------------------- |
| `sessions`                     | A list of sessions. Empty or missing means no session. Only one session at a time is supported.               |
| `sessions[].destination`       | Required. The name of one of the extension's `destinations`.                                                   |
| `sessions[].processors`        | The settings of the processors the tap applies, by name, in the order `filter`, then `probabilistic_sampler`. Without it, everything is recorded. |

The file can't say where to send: a file with an `endpoint`, or with a destination that the extension doesn't define, is refused and logged, and the session that runs keeps running. A file of an earlier format, with a top-level `endpoint`, fails with a message that says so.

The tap sends only to the `destinations` of its settings, which are part of your collector's configuration. So changing where your traces go needs the permissions that change that configuration, and not only the permissions that change the session file.
{{< param "PRODUCT_NAME" >}} adds a tap as the last processor of every traces pipeline, in memory, when the `tap` extension is in `service.extensions`.
You don't edit your pipelines, and your configuration file isn't changed by it.

## Choose what to record

A session records what its `processors` say.
With the Helm chart, a session starts with `capture.session.processors`, which records 0.001 percent of the traces by default, to show something in DuckDB without sending much.
The following example records 10 percent of the traces, without the spans of the `healthcheck` service:

```yaml
capture:
  processors:
    filter:
      traces:
        span: ['resource.attributes["service.name"] == "healthcheck"']
    probabilistic_sampler:
      sampling_percentage: 10
      hash_seed: 22
```

Set `capture.session.processors` to `{}` to record everything.

To change what a running session records, change `capture.session.processors` and upgrade your release, or, for a quick experiment, edit the session file's ConfigMap, which needs the same permissions:

```sh
kubectl edit configmap <CAPTURE_SERVICE>-tap --namespace <NAMESPACE>
```

Without the chart, edit the session file.
The taps read the change, and start a new recording with the new processors. The old one stays in the lake.
On Kubernetes, a change to a mounted ConfigMap takes about a minute to reach the instances.
An edit with `kubectl` lasts until the next `helm upgrade`, which renders `capture.session.processors` again.

- The `filter` setting is the OpenTelemetry Collector `filter` processor's: it drops the spans that match a condition, so the condition describes what you don't want.
- The `probabilistic_sampler` setting keeps or drops a whole trace, based on its trace ID, so the traces you record are complete, and every instance with the same `hash_seed` keeps the same traces.

Both run on your instances, so only the traces that you want cross the network.
A file that isn't valid is ignored, with a message in the log of the instance, and the session that runs keeps running.

## Explore the data

You can look at the data in a Grafana dashboard, or query it with SQL.

### Open the dashboard

When the session's pod is ready, forward Grafana, the SQL endpoint, and the trace download to your computer:

```sh
kubectl port-forward --namespace <NAMESPACE> service/<CAPTURE_SERVICE> 3000:3000 8000:8000 8765:8765
```

If the command says there is no pod yet, wait a moment and run it again.
Open `http://localhost:3000/d/capture-overview` in a browser, and sign in as `capture` with the token.
Grafana has one folder, **Telemetry capture**. It holds the **Overview** dashboard and the **Trace Breakdown** dashboard.

The **Overview** dashboard has the following sections.
Every chart uses the same time range and the same one-minute steps, and the cursor shows the same moment on all of them, so you can follow what happened across charts.

The **Root service** variable at the top of the dashboard filters the Telemetry quality charts, and the Size, Duration, and Span count sections, to the traces of the root services you select, and the chart of spans per second to the spans of those services. It doesn't filter Collectors, Sampling and filtering, or Capture session, which have no service.

- **Collectors**: What reaches your taps and what is lost, as rate and errors. How many collectors report, the megabytes that reach each tap, the spans that reach each tap, and how big each tap's send queue is. Then the spans that were lost, by cause: the tap's buffer was full, the exporter's queue was full, or sending to the session failed after retries. Each chart has a tooltip that says what to look for. For example, each collector should carry about the same volume, so the load is spread evenly, and the lost spans should stay at zero.
- **Sampling and filtering**: What the processors in the session file drop on purpose: the spans the filter removed, and the spans the sampler didn't sample. These are the volume you chose to leave out, not failures.
- **Capture session (DuckDB)**: How the session itself is doing. The size the lake takes on disk over time, by table, so you can tell if the session's volume is filling up, and the spans the taps sent next to the spans stored in the lake. The two lines should lie on top of each other. A gap means the session accepted spans and didn't keep them, or is falling behind.
- **Telemetry quality**: The share of traces with an error, and the volume by service: the bytes per second and the spans per second, so you can see where the volume comes from.
- **Size**, **Duration**, and **Span count**: How big, how long, and how wide your traces are. Refer to [Look at the sizes, durations, and spans of your traces][sizes].

### Look at the sizes, durations, and spans of your traces

The **Overview** dashboard has a section for each of **Size**, **Duration**, and **Span count**, under Telemetry quality. Each has a chart of how many traces have each size, duration, or number of spans, with each bar split by the root service of the trace (the services with the most traces, and the rest as other), so you can see which services own the largest, longest, and widest traces. The total of each bucket is in brackets in its label, and hovering a bar shows the count of each service. Under it is a table of the traces with the most of it: the largest, the longest, or the ones with the most spans. The table shows the number of spans, duration, root service and span, errors, size, and start time. Select a trace ID to open the trace.

The **Root service** variable filters the charts and the tables to the traces of the root services you select. The **Traces to list** variable sets how many traces each table lists: any number, 10 by default, at most 10,000. A table shows as many rows at once as fit its height and pages the rest, so drag a panel taller to see more at once. The **Services per chart** variable sets how many root services each chart splits its bars by: any number from 1 to 50, 10 by default.

The bars are logarithmic: each is about three times the previous, so a one-minute and a one-hour trace land in different bars. A chart counts a trace once, if its first captured span started inside the dashboard's time range, with every span captured for it so far, and under the service of its root span. A trace is never known to be complete, so a trace that is still running shows its duration, spans, and size to date, and a trace that started before the capture began shows only the part that was captured. The bars can change when you refresh, and the newest traces are the least complete.

For open-ended questions, such as every trace of one service over a size, query the lake with SQL, through the session's MCP server or with DuckDB.

### Look at one trace

The **Trace Breakdown** dashboard shows one trace: its size, number of spans, duration, and services, when each service's spans started, and two flame graphs of its span tree, by size and by number of spans.
Spans whose parent isn't in the capture, for example because a processor dropped it, hang under a `<missing parent>` frame.
A third flame graph shows where the bytes go by attribute, so you can find the one attribute that makes your spans big.

To download a trace, select **Download trace** at the top of the dashboard, or request it yourself:

```sh
curl --user capture:<TOKEN> --output trace.jsonl.gz http://localhost:8765/trace/<TRACE_ID>.jsonl.gz
```

The file has one line for each span, and each line is a complete OTLP/JSON `ExportTraceServiceRequest` with that span, the format that the file exporter of the OpenTelemetry Collector writes.
The `otlpjsonfile` receiver and the DuckDB OTLP extension (`read_otlp_traces`) read it back.
The session streams the file as it reads it from the lake, so a trace of any size downloads without running the session out of memory.
Use `.jsonl` instead of `.jsonl.gz` for the file without compression.
Attributes keep their types, but times have microsecond precision, and the schema URLs of the resource and scope aren't kept.

Grafana has no login of its own: the gateway, which requires the token, is the only way in, and everyone who passes it can make changes.
That's why you reach it only through port-forwarding.

### Query with SQL

The session's DuckDB answers SQL over MCP at `http://localhost:8000/mcp`, with the token as a bearer token.
Your AI coding assistant can use that address. With Claude Code, for example:

```sh
claude mcp add --transport http capture http://localhost:8000/mcp --header "Authorization: Bearer <TOKEN>"
```

Giving an assistant the token lets it read every span of the session.

To run a query yourself, use any MCP client.
The tool is `execute_query`, and its argument is `sql`.

The data is available through the following views and macros:

| Name                  | Contents                                                                                                                                                                                                              |
| --------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `spans`               | One row per span, with `start_time`, `duration_ms`, `trace_id`, `span_id`, `parent_span_id`, `service_name`, `span_name`, `kind`, `status_code`, `is_error`, `status_message`, `span_attributes`, `resource_attributes`, and `size_bytes`, which is an estimate. |
| `trace_summary`       | One row per trace, with `start_time`, `duration_ms`, `spans`, `errors`, `has_error`, `root_service`, `root_span`, and `size_bytes`.                                                                                  |
| `traces()`            | The raw trace data, with every column of the `otlp_traces` table that the DuckDB OTLP extension writes.                                                                                                              |
| `tap_stats`           | What each tap reports every 15 seconds: `instance`, `time`, and the counters `spans_seen`, `spans_kept`, `spans_skipped`, `bytes_received`, `spans_sent`, `bytes_sent`, `spans_enqueue_failed`, `spans_send_failed`, and `spans_failed`, which is the sum of the last two, which add up from the start of a session, and `buffer_bytes` and `queue_size`. |
| `tap_rates`           | The same, as a rate per second between two reports.                                                                                                                                                                   |
| `tap_processor_rates` | The metrics of the processors, as a rate per second: the items in and out of each processor, and the spans the filter dropped.                                                                                        |
| `tap_metrics`         | Everything that the taps report, as one row for each metric and report, with its `name`, `value`, and `attrs`. The taps send it as OTLP metrics, and it also lands in the `otlp_metrics_sum` and `otlp_metrics_gauge` tables. |

For example, the following query shows which spans take the longest on average:

```sql
SELECT service_name, span_name, count(*) AS spans, round(avg(duration_ms), 1) AS avg_ms
FROM spans GROUP BY ALL ORDER BY avg_ms DESC LIMIT 5
```

The columns of `traces()` come from the [DuckDB OTLP extension][duckdb-otlp].

{{< admonition type="note" >}}
Grafana's DuckDB data source can't show list columns.
In dashboard queries, join values into one string with `string_agg` instead of returning a list.
{{< /admonition >}}

## Keep a recording

By default, the lake of a session lives on the disk of its pod, and it goes away with the session.
To keep a recording, put the lake on a volume that you can keep.

1. Turn on a volume for the lake, and upgrade the release:

   ```sh
   helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values \
     --set capture.ingestBuffer.persistence.enabled=true \
     --set capture.ingestBuffer.size=5Gi
   ```

   Use block storage that one node mounts, such as a cloud disk.
   Don't use NFS-like storage: SQLite, which holds the catalog of the lake, doesn't work on it.

1. Start a session.
   Kubernetes creates a PersistentVolumeClaim for the session pod, named `<POD_NAME>-data`, and deletes it with the pod.
   Find the name of the claim:

   ```sh
   kubectl get pvc --namespace <NAMESPACE>
   ```

1. To keep the recording, remove the owner of the claim while the session is running:

   ```sh
   kubectl patch pvc <POD_NAME>-data --namespace <NAMESPACE> --type=json \
     -p '[{"op":"remove","path":"/metadata/ownerReferences"}]'
   ```

   Kubernetes no longer deletes the claim with the session.
   Do this before the session ends.
   A session that reaches `capture.deadlineSeconds` is stopped, its pod is deleted, and so is a claim that has an owner.

1. Optional: name the recording, so you can find it later.

   ```sh
   kubectl label pvc <POD_NAME>-data --namespace <NAMESPACE> alloy.grafana.com/capture-recording=<NAME>
   kubectl annotate pvc <POD_NAME>-data --namespace <NAMESPACE> description="<WHAT IT HOLDS>"
   ```

   List the recordings you kept:

   ```sh
   kubectl get pvc --namespace <NAMESPACE> --selector alloy.grafana.com/capture-recording
   ```

1. Delete a recording you no longer need:

   ```sh
   kubectl delete pvc <POD_NAME>-data --namespace <NAMESPACE>
   ```

Deleting the Job of a session deletes a claim that you didn't keep.
A claim that you kept stays after the cluster is gone only if its disk is external to the cluster and its StorageClass keeps the disk.
The recording contains a copy of your telemetry, which may contain personal data or secrets, so give the claim the same access care as the session.

### Stop recording and keep looking

The taps send only while the session file lists a session.
To stop the recording and keep DuckDB and Grafana running, turn the session off:

```sh
helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values --set capture.session.enabled=false
```

The taps stop within about a minute.
Wait until the two lines of "Spans sent by the taps vs stored in the lake" on the Overview dashboard are flat before you trust the totals.

## Finish

With the Helm chart, turn the session off, and delete the Job to delete the session and the telemetry it stored:

```sh
helm upgrade <RELEASE_NAME> grafana/alloy --namespace <NAMESPACE> --reuse-values --set capture.session.enabled=false
kubectl delete job my-session --namespace <NAMESPACE>
```

The session file belongs to the release, so deleting the Job doesn't turn the session off. The taps stop sending within about a minute of turning it off.

Without the chart, delete the session file, then stop your DuckDB.

## Limits and known issues

Keep the following in mind when you use telemetry capture:

- **Traces only:** Logs and metrics aren't recorded.
- **Access token, no encryption in the cluster:** Everything in the session needs the access token, but the taps send to the session in clear text inside the cluster. The taps can send only to the destinations in your collector's configuration, and the session file, which belongs to the release, only names one. Whoever can write the session file can start and stop a session and choose what it records, so limit who can edit ConfigMaps in the namespace, or use `capture.admission`. Use a network policy to limit access to the session.
- **Instances need `alloy otel`:** The tap is a component of the OpenTelemetry Collector engine. The Helm chart runs the default engine, so it can't be tapped.
- **Memory or disk use:** The lake of a session grows with the telemetry it receives, up to `capture.ingestBuffer.size`. By default it's in memory, and counts against the memory limit of the `duckdb` container.
- **Load on your instances:** The tap copies each batch, runs the processors on the copy, and sends the result. The cost grows with your traffic, and the filter conditions run for every span. The tap skips a batch when its buffer is full, and counts the spans it skipped, which you see in the dashboard.
- **Unsent traces are in memory by default:** Unless you set `queue_directory` on the `tap` extension, an instance that restarts, or a session that is away for longer than the tap's retries and queue allow, leaves a gap in the data, which the dashboard shows as spans that weren't recorded or couldn't be sent.
- **Data on a restart:** The DuckDB of a session writes what it received to the lake every 5 seconds, so a hard stop of the session can lose the last few seconds.
- **The token reads everything:** Anyone with the access token can download any trace the session stored, run SQL on it, and change the dashboards. Share it as you would the spans.
- **Estimated sizes:** The recorded spans carry no size, so `size_bytes` is an estimate from the text of the span.
- **Live data:** Panels read the lake when they refresh, so two numbers on the dashboard can differ by a few spans while data is arriving.
- **Startup downloads:** The first start of a session needs internet access, and fails without it. The session downloads DuckDB extensions, including the lake format, and the Grafana plugin.

## Troubleshoot

If a session doesn't become ready, describe its pod and check the init containers' logs:

```sh
kubectl describe pod --namespace <NAMESPACE> --selector app.kubernetes.io/component=capture
kubectl logs --namespace <NAMESPACE> <POD> --container fetch-grafana-plugin
```

Replace _`<POD>`_ with the name of the session's pod.

If the dashboard stays empty, check the following:

- Check that the session is on: `kubectl get configmap --namespace <NAMESPACE> <CAPTURE_SERVICE>-tap --output jsonpath='{.data}'` lists a session, and the logs of the `start` container say that the receiver listens.
- Check the logs of the session's DuckDB: `kubectl logs --namespace <NAMESPACE> <POD> --container duckdb`. A tap can't send when its OTLP receiver didn't start.
- Check that your instances list the `tap` extension in `service.extensions`, define a destination that sends to the session's Service, and mount the ConfigMap at the `session` path. Their logs say `telemetry capture is on` when the tap starts, and `the tap sends a copy of the traces to the session` when it reads the session file. A session file that the tap refuses is logged too, for example when it names a destination that your configuration doesn't define.
- Check that your instances have a traces pipeline. The tap sits in every traces pipeline.

## Next steps

- [Run {{< param "PRODUCT_NAME" >}} with the OpenTelemetry Collector engine][otel-engine]
- [Deploy {{< param "PRODUCT_NAME" >}} on Kubernetes][kubernetes]
- [Debug {{< param "PRODUCT_NAME" >}}][debug]
- [Generate a support bundle][support-bundle]

[Helm]: https://helm.sh
[kubectl]: https://kubernetes.io/docs/tasks/tools/#kubectl
[duckdb-otlp]: https://github.com/smithclay/duckdb-otlp
[manual]: #capture-without-the-helm-chart
[choose]: #choose-what-to-record
[dashboard]: #open-the-dashboard
[otel-engine]: ../../set-up/otel_engine/
[kubernetes]: ../../set-up/install/kubernetes/
[debug]: ../debug/
[support-bundle]: ../support_bundle/
[keep]: #keep-a-recording
[sizes]: #look-at-the-sizes-durations-and-spans-of-your-traces
