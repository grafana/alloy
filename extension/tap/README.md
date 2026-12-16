# tap

On-demand telemetry capture for Alloy's OpenTelemetry Collector engine (`alloy otel`): a **tap** built into
Alloy that copies the traces passing through, without a change to the collector's pipelines, and without a restart
when a session starts, changes, or ends. This is a proof of concept, for traces only.

The user-facing description is [docs/sources/troubleshoot/capture-telemetry.md](../../docs/sources/troubleshoot/capture-telemetry.md).
All of it is OTel Collector components, so any OCB distribution can list them in its builder config.

## How it works

| Package | Role |
|---|---|
| `tapextension` | The `tap` extension. It reads the session file, starts the listeners of the pull destinations, and tells the server what to do. Listing it in `service.extensions` turns capture on. |
| `internal/tap` | The server (the push session and the pull listeners), the recordings (memory buffer, processors, metrics), the summaries, and the wire format of the pull protocol. |
| `processor` | The `tap` processor: a tap in a traces pipeline. It passes everything on unchanged, and calls `tap.Offer`, which costs one atomic load when nothing records. |
| `tapconverter` | A confmap converter, listed under `converters:` in the builder config, that adds a `tap` to every traces pipeline, in memory, when the `tap` extension is in `service.extensions`. The configuration file isn't changed. |
| `tapreceiver` | The `tap` receiver: the client of the pull destinations. It connects to each tap, says what to record, and passes the spans to traces pipelines, the trace summaries to logs pipelines, and the tap's statistics to metrics pipelines. |

```
instance (alloy otel)                                           your computer (alloy otel)
  pipeline ─► tap ─┬─► summaries (100%, if asked) ──┐            tap receiver
                   └─► filter ─► sampler ───────────┴─► pull ◄══ gRPC stream ══► traces / logs / metrics pipelines
                                                    └─► push ──► an OTLP/HTTP receiver
```

### Destinations

Where a session may send is the extension's `destinations`, in the collector's configuration. A destination is:

- **push:** the settings of an OTLP/HTTP client, as the `otlphttp` exporter takes them (`endpoint`, `tls`, `auth`,
  `headers`...). The tap sends with the stock `otlphttp` exporter, whose sending queue and retries are the buffer
  while the receiver is away.
- **pull:** `listen`, the settings of a gRPC server (`endpoint`, `localhost:4320` by default, `tls`, `auth`...). The tap
  sends nothing by itself: clients connect, and receive the copy on the same connection. This is what works through
  `kubectl port-forward` and `ssh -L`, which only carry connections that start on the client's side.

### The session file

One file says whether a session runs, and the extension polls it (like the `jaegerremotesampling` extension polls
its file). The file belongs to **whoever configures the collector**, not to the session. It **can't say where to
send**: it names one of the destinations. YAML:

- `sessions`: a list. An empty or missing list, or an empty or missing file, means no session, and the tap does nothing.
  Only one session at a time is accepted today.
  - `destination`: required, the name of one of the extension's `destinations`.
  - `processors`: optional, the settings of the collector processors to apply to the copy, by name. Only `filter` and
    `probabilistic_sampler` are allowed, created from the real collector factories, applied in that order, with their
    own metrics collected. Without them everything is recorded. For a pull destination, these are the defaults of the
    clients that don't send their own.

```yaml
# session.yaml
sessions:
  - destination: laptop
    processors:
      probabilistic_sampler:
        sampling_percentage: 10
        hash_seed: 22
```

Unknown keys are errors. A file that is not valid, or names a destination that doesn't exist, is logged once and
ignored, and the session that runs keeps running.

### The pull protocol

One bidirectional gRPC call, `/alloy.tap.v1.Tap/Session`, described by hand in `internal/tap/wire.go`, with no `.proto`
file. Each message is a frame: a tag byte, and a payload. Both sides force the frame codec.

| Tag | From | Payload |
|---|---|---|
| `1` | tap | An OTLP `ExportTraceServiceRequest`: the spans of the copy, after the processors. |
| `2` | tap | An OTLP `ExportLogsServiceRequest`: trace summaries, one record per trace per batch. |
| `3` | tap | An OTLP `ExportMetricsServiceRequest`: the tap's statistics, at the start and every 15 seconds. |
| `10` | client | JSON: `{"processors": {...}, "summaries": true}`. Sent first, and at any time to change what the stream records. |

- Each client has its own recording: its own processors, and its own buffer (64 MB). gRPC's flow control holds up a
  client that is behind; then its buffer fills, and its recording drops, and counts, what doesn't fit. The pipeline never
  waits, and the other clients aren't affected. At most 4 clients per destination.
- A client's stream ends when it disconnects, and when the session file stops naming the destination.
- A client without processors of its own follows the session file's.
- Compression is gRPC's, per message: the receiver asks for zstd unless set otherwise.
- The stock auth extensions check the client on the server's side (`listen.auth`). Their gRPC clients refuse to send
  a credential without TLS, so through a plain port-forward, the receiver sends it as a header.

### Summaries

With `summaries`, the recording summarizes every batch before the processors, so the summaries describe all the
traffic, not only the sample. A record is one trace as seen in one batch, on one instance: the instance never knows
when a trace ends, and keeps no state. A reader adds the records of a trace up by trace ID: `sum` of `spans`, `bytes`
and `errors`, `min` of `start_unix_nano`, `max` of `end_unix_nano`, and the `root_service` and `root_span` of the record
that has them. `bytes` is an estimate.

The records are OTLP log records of the resource `service.name=alloy-tap`, scope `alloy.tap.summary`, with the trace's ID
as their trace ID. They come on their own frames, so a client keeps them away from the telemetry being debugged.

## Configuration

| Setting           | Default | Meaning |
|---|---|---|
| `session`         |         | Required. The path of the session file. |
| `destinations`    |         | Required. The places a session may send to, by name: push or pull, see above. |
| `reload_interval` | `10s`   | How often the file is read. |
| `queue_directory` |         | Makes the queue of a push session persistent, in a directory the collector can write to. Empty keeps it in memory. |

```yaml
extensions:
  tap:
    session: /etc/tap/session.yaml
    destinations:
      laptop:
        listen:
          endpoint: localhost:4320
service:
  extensions: [tap]
```

## Known gaps, and TODO

- **A tap for the default engine** (a native Alloy component), so `alloy otel` isn't needed, and Alloy deployed by the
  Helm charts can be tapped.
- **One session at a time** in the session file.
- **A relay**, so one connection reaches the taps of many pods, instead of a port-forward to each.
- **Breakdowns of the volume** (by service, by attribute key) before sampling. Today the summaries are per trace.
- The statistics a tap reports are always in memory, and the thresholds (buffer 64 MB, 4 clients) are constants.
- More processors (`transform`, `attributes`). Logs and metrics; tapping the input of a pipeline, not only its output.
- A receiver that feeds several traces pipelines is tapped once for each.
