# tap

On-demand telemetry capture for Alloy's OpenTelemetry Collector engine (`alloy otel`): a **tap** built into
Alloy that sends a copy of the traces passing through to a session, without editing the collector configuration
while a session starts, changes, or ends. This is a proof of concept, for traces only.

The user-facing description is [docs/sources/troubleshoot/capture-telemetry.md](../../docs/sources/troubleshoot/capture-telemetry.md).
All of it is OTel Collector components, so any OCB distribution can list them in its builder config.

## How it works

| Package | Role |
|---|---|
| `tapextension` | The `tap` extension. It reads the session file and tells the server what to do. Listing it in `service.extensions` turns capture on. |
| `internal/tap` | The server (one session at a time), the recording (memory buffer, processors, metrics), and the stock OTLP exporters. |
| `processor` | The `tap` processor: a tap in a traces pipeline. It passes everything on unchanged, and calls `tap.Offer`, which costs one atomic load when no session is active. |
| `tapconverter` | A confmap converter, listed under `converters:` in the builder config, that adds a `tap` to every traces pipeline, in memory, when the `tap` extension is in `service.extensions`. The configuration file isn't changed. |

There is no network protocol between the session and the tap. One file says what to do, and the extension polls it
(like the `jaegerremotesampling` extension polls its file). It is **written by the session**, and the user can edit its
processors. YAML:

- `endpoint`: the OTLP/HTTP address to send to. Missing or empty file means no session, and the tap does nothing.
- `processors`: optional, the settings of the collector processors to apply to the copy, by name. Only `filter` and
  `probabilistic_sampler` are allowed, created from the real collector factories, applied in that order, with their own
  metrics collected. Without them everything is recorded.

```yaml
# session.yaml
endpoint: http://my-release-alloy-capture.alloy.svc:4318
processors:
  filter:
    traces:
      span: ['resource.attributes["service.name"] == "healthcheck"']
  probabilistic_sampler:
    sampling_percentage: 10
    hash_seed: 22
```

When the content of the file changes, the tap applies it: the same settings change nothing, other settings replace
the session, and an empty or missing session file ends it. A change that isn't valid is logged once, and the session
that runs keeps running. A session:

- copies each batch (never blocking the pipeline), and passes it through the processors;
- sends the result with the stock `otlphttp` exporter of the collector, whose sending queue and retries are the buffer
  while the receiver is away;
- sends its own counters, and the metrics of its processors and its exporter, every 15 seconds, as OTLP metrics to
  the same endpoint.

The receiver is meant to be the DuckDB `otlp` extension (`otlp_serve`), which writes what it receives into a DuckLake.

The tap sends only where the session file says, so whoever can write that file chooses the destination. On
Kubernetes the Helm chart's session creates the file as a ConfigMap owned by its Job, so Kubernetes deletes it with the
Job, and the taps stop.

## Configuration

| Setting           | Default | Meaning |
|---|---|---|
| `session`         |         | Required. The path of the session file. |
| `reload_interval` | `10s`   | How often the file is read. |
| `queue_directory` |         | Makes the queue of the traces a session hasn't sent persistent, in a directory the collector can write to. Empty keeps it in memory. |

```yaml
extensions:
  tap:
    session: /etc/tap/session.yaml
    queue_directory: /var/lib/tap
service:
  extensions: [tap]
```

With `queue_directory`, the stock `file_storage` extension holds the sending queue of the `otlphttp` exporter, in a
directory for each session (named after its settings). A collector that restarts during a session, and reads the same
file, sends what it hadn't sent. The queue is deleted when the session ends or its settings change, and the queue of
any other session is deleted when a session starts. It holds at most 256 MiB of traces.

## Known gaps, and TODO

- **A tap for the default engine** (a native Alloy component), so `alloy otel` isn't needed, and the Helm chart can
  tap what it deploys. It may become part of the live debugging functionality, and then `tap` may be renamed.
- **A health check:** the tap should stop sending when the session's DuckDB is down. There is no expiry of the session
  file, because the clocks of two machines can differ. Kubernetes removes the session's ConfigMap with its Job.
- **One session at a time.** The file could hold several sessions later, each with its own endpoint and processors.
- Several collectors must read the same file, in the namespace of the session, because a pod mounts only ConfigMaps
  of its own namespace.
- **The write-ahead log is optional.** Without `queue_directory`, unsent batches are in memory. The statistics the tap
  reports about itself are always in memory.
- Use the collector's own tracer for the exporters (they use its logger). Today
  they report metrics only.
- More processors (`transform`, `attributes`), and the contrib fork's detail levels (`sizes`, `keys`) to keep personal
  data out of a capture.
- Exact span size recorded by the tap. Today the dashboard estimates it.
- Logs and metrics; tapping the input of a pipeline, not only its output.
- A receiver that feeds several traces pipelines is tapped once for each, so the spans of each pipeline's output are
  recorded.
- The thresholds (buffer 64 MB) are constants.
