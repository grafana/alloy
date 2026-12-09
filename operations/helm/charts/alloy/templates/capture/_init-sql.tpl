{{/*
The views that every DuckDB in a capture session shares: the MCP server's and
Grafana's data source. They read the DuckLake that the DuckDB of the MCP server
fills through otlp_serve. The SQL must not contain a dollar sign, which Grafana
expands in provisioning files.
*/}}
{{- define "alloy.capture.views" -}}
-- Table macros over what DuckDB received, for queries that name them.
CREATE OR REPLACE MACRO traces() AS TABLE SELECT * FROM lake.main.otlp_traces;
CREATE OR REPLACE MACRO logs() AS TABLE SELECT * FROM lake.main.otlp_logs;
CREATE OR REPLACE MACRO metrics_sum() AS TABLE SELECT * FROM lake.main.otlp_metrics_sum;
CREATE OR REPLACE MACRO metrics_gauge() AS TABLE SELECT * FROM lake.main.otlp_metrics_gauge;

-- The recorded spans, as the collectors sent them.
CREATE OR REPLACE VIEW spans AS
SELECT
    start_time_unix_nano AS start_time,
    duration_time_unix_nano / 1e6 AS duration_ms,
    trace_id,
    span_id,
    nullif(parent_span_id, '') AS parent_span_id,
    service_name,
    name AS span_name,
    kind,
    status_code,
    status_code = 2 AS is_error,
    status_status_message AS status_message,
    span_attributes,
    resource_attributes,
    -- An estimate: the recorded spans carry no size, so this adds up the text of the span.
    length(coalesce(span_attributes, '')) + length(coalesce(resource_attributes, ''))
        + length(coalesce(name, '')) + length(coalesce(status_status_message, '')) + 60 AS size_bytes
FROM traces();

-- One row per trace.
CREATE OR REPLACE VIEW trace_summary AS
SELECT
    trace_id,
    min(start_time) AS start_time,
    round((max(epoch_ns(start_time) + duration_ms * 1e6) - min(epoch_ns(start_time))) / 1e6, 2) AS duration_ms,
    count(*) AS spans,
    count(*) FILTER (WHERE is_error) AS errors,
    count(*) FILTER (WHERE is_error) > 0 AS has_error,
    arg_min(service_name, struct_pack(has_parent := parent_span_id IS NOT NULL, started := start_time)) AS root_service,
    arg_min(span_name, struct_pack(has_parent := parent_span_id IS NOT NULL, started := start_time)) AS root_span,
    sum(size_bytes) AS size_bytes
FROM spans
GROUP BY trace_id;

-- The Parquet files the lake holds now, one row each: the table, the size of
-- the file, and when its newest data starts (the latest of the start and time
-- columns of the file). The catalog keeps no history of the size, so the size over time is
-- the size of the files by the time of their data.
CREATE OR REPLACE MACRO lake_files() AS TABLE
SELECT t.table_name, f.data_file_id, any_value(f.file_size_bytes) AS bytes,
       max(s.max_value::TIMESTAMP_NS) AS time
FROM __ducklake_metadata_lake.ducklake_data_file AS f
JOIN __ducklake_metadata_lake.ducklake_table AS t ON t.table_id = f.table_id AND t.end_snapshot IS NULL
JOIN __ducklake_metadata_lake.ducklake_column AS c ON c.table_id = f.table_id AND c.end_snapshot IS NULL
    AND c.column_name IN ('start_time_unix_nano', 'time_unix_nano')
JOIN __ducklake_metadata_lake.ducklake_file_column_stats AS s ON s.data_file_id = f.data_file_id AND s.column_id = c.column_id
WHERE f.end_snapshot IS NULL
GROUP BY t.table_name, f.data_file_id;

-- The spans of one trace, for the trace dashboard. span_bytes is the size
-- estimate of the span, start_ns its start in nanoseconds. parent_missing is
-- true when a span has a parent_span_id, but that parent isn't in the capture,
-- for example because a processor dropped it.
CREATE OR REPLACE MACRO trace_spans(tid) AS TABLE
WITH w AS (SELECT * FROM spans WHERE trace_id = tid)
SELECT w.*, w.size_bytes AS span_bytes, epoch_ns(w.start_time) AS start_ns,
       w.parent_span_id IS NOT NULL AND p.span_id IS NULL AS parent_missing
FROM w
LEFT JOIN (SELECT DISTINCT span_id FROM w) AS p ON p.span_id = w.parent_span_id;

-- The span tree of one trace, as paths: one row per path from the root to a
-- frame, with the frame's own value. Each frame is "service: span name".
-- metric is 'bytes' or 'spans'. Spans whose parent isn't in the capture hang
-- under a "<missing parent>" frame. A "trace" frame is the root only when
-- there is more than one top-level frame, because Grafana's flame graph
-- collapses a frame with a single, almost as big child into one.
CREATE OR REPLACE MACRO trace_flame_paths(tid, metric) AS TABLE
WITH RECURSIVE t AS (
    SELECT span_id, parent_span_id, parent_missing,
           service_name || ': ' || span_name AS frame,
           CASE WHEN metric = 'spans' THEN 1 ELSE span_bytes END AS v
    FROM trace_spans(tid)
),
paths(span_id, path) AS (
    SELECT span_id, CASE WHEN parent_missing THEN ['<missing parent>', frame] ELSE [frame] END
    FROM t
    WHERE parent_span_id IS NULL OR parent_missing
    UNION ALL
    SELECT c.span_id, list_append(p.path, c.frame)
    FROM t AS c
    JOIN paths AS p ON c.parent_span_id = p.span_id
    WHERE NOT c.parent_missing AND len(p.path) < 200
),
leaves AS (
    SELECT p.path, sum(t.v)::BIGINT AS self
    FROM paths AS p JOIN t USING (span_id)
    GROUP BY p.path
)
SELECT
    CASE WHEN (SELECT count(DISTINCT path[1]) FROM leaves) > 1 THEN list_prepend('trace', path) ELSE path END AS path,
    self
FROM leaves;

-- The same, as the rows of a Grafana flame graph: level, value, self, label.
-- Each path is split into its prefixes, and a frame is one prefix. Its value
-- adds up every path under it, and its self the paths that end there.
CREATE OR REPLACE MACRO trace_flame(tid, metric) AS TABLE
WITH leaves AS (FROM trace_flame_paths(tid, metric))
FROM (
    SELECT
        path[1:i] AS node,
        i - 1 AS level,
        CAST(sum(self) AS BIGINT) AS value,
        coalesce(CAST(sum(self) FILTER (WHERE i = len(path)) AS BIGINT), 0) AS self,
        path[i] AS label
    FROM leaves, range(1, len(path) + 1) AS r(i)
    GROUP BY ALL
    -- Grafana's flame graph fails on no rows, so an empty one says why.
    UNION ALL
    SELECT ['<no spans for this trace id>'], 0, 0, 0, '<no spans for this trace id>'
    WHERE NOT EXISTS (FROM leaves)
)
SELECT level, value, self, label
ORDER BY node;

-- Where the bytes of one trace go, as paths: service, span name, then
-- 'span attributes' and the attribute key. 'other' is the rest of each span:
-- keys, ids, timestamps, names. Sizes are of the text of the values.
CREATE OR REPLACE MACRO attribute_flame_paths(tid) AS TABLE
WITH attrs AS (
    SELECT service_name, span_name, a.key AS attr, sum(length(a.value::VARCHAR))::BIGINT AS bytes
    FROM (
        SELECT service_name, span_name,
               unnest(map_entries(json_transform(span_attributes, '"MAP(VARCHAR, JSON)"'))) AS a
        FROM trace_spans(tid)
        WHERE span_attributes IS NOT NULL
    )
    GROUP BY ALL
),
totals AS (
    SELECT service_name, span_name, sum(span_bytes)::BIGINT AS bytes
    FROM trace_spans(tid)
    GROUP BY ALL
),
attr_totals AS (
    SELECT service_name, span_name, sum(bytes) AS bytes FROM attrs GROUP BY ALL
),
leaves AS (
    SELECT [service_name, span_name, 'span attributes', attr] AS path, bytes AS self FROM attrs
    UNION ALL
    SELECT [t.service_name, t.span_name, 'other'], greatest(t.bytes - coalesce(a.bytes, 0), 0)
    FROM totals AS t
    LEFT JOIN attr_totals AS a USING (service_name, span_name)
)
SELECT
    CASE WHEN (SELECT count(DISTINCT path[1]) FROM leaves) > 1 THEN list_prepend('all', path) ELSE path END AS path,
    self
FROM leaves;

-- The same, as the rows of a Grafana flame graph.
CREATE OR REPLACE MACRO attribute_flame(tid) AS TABLE
WITH leaves AS (FROM attribute_flame_paths(tid))
FROM (
    SELECT
        path[1:i] AS node,
        i - 1 AS level,
        CAST(sum(self) AS BIGINT) AS value,
        coalesce(CAST(sum(self) FILTER (WHERE i = len(path)) AS BIGINT), 0) AS self,
        path[i] AS label
    FROM leaves, range(1, len(path) + 1) AS r(i)
    GROUP BY ALL
    UNION ALL
    SELECT ['<no spans for this trace id>'], 0, 0, 0, '<no spans for this trace id>'
    WHERE NOT EXISTS (FROM leaves)
)
SELECT level, value, self, label
ORDER BY node;

-- When each service's spans in one trace started: spans per service in steps
-- from the trace's first span to its end. A step is a round number of
-- milliseconds wide (1, 2 or 5 times a power of ten, at least 1 ms), the
-- smallest that gives about 150 steps or fewer, and there are at least 20 steps.
-- Round widths keep the ticks of the chart's time axis short, like 0, 200, 400.
-- Every service has every step, with 0 spans where it started none, so a short
-- trace still has a time axis. ms_since_start is the start of the step, in whole
-- milliseconds.
CREATE OR REPLACE MACRO trace_timeline(tid) AS TABLE
WITH s AS (SELECT service_name, start_ns, start_ns + duration_ms * 1e6 AS end_ns FROM trace_spans(tid)),
r AS (
    SELECT min(start_ns) AS t0,
           greatest((max(end_ns) - min(start_ns)) / 1e6, 0) AS span_ms,
           greatest(greatest((max(end_ns) - min(start_ns)) / 1e6, 0) / 150, 1) AS raw_ms
    FROM s
),
b AS (
    SELECT t0, span_ms,
           power(10, floor(log10(raw_ms))) * CASE
               WHEN raw_ms / power(10, floor(log10(raw_ms))) <= 1 THEN 1
               WHEN raw_ms / power(10, floor(log10(raw_ms))) <= 2 THEN 2
               WHEN raw_ms / power(10, floor(log10(raw_ms))) <= 5 THEN 5
               ELSE 10
           END AS width_ms
    FROM r
),
c AS (
    SELECT service_name, floor((start_ns - b.t0) / (b.width_ms * 1e6))::BIGINT AS step, count(*) AS spans
    FROM s, b
    GROUP BY ALL
)
SELECT (g.step * b.width_ms)::BIGINT AS ms_since_start,
       v.service_name,
       coalesce(c.spans, 0) AS spans
FROM b
CROSS JOIN range(greatest(floor(b.span_ms / b.width_ms) + 1, 20)::BIGINT) AS g(step)
CROSS JOIN (SELECT DISTINCT service_name FROM s) AS v
LEFT JOIN c ON c.service_name = v.service_name AND c.step = g.step
ORDER BY ms_since_start;

-- An attribute value of any JSON type, as an OTLP AnyValue. Nesting is followed
-- three levels down; deeper values are written as a string.
CREATE OR REPLACE MACRO otlp_any3(v) AS
CASE json_type(v)
    WHEN 'VARCHAR' THEN json_object('stringValue', from_json(v, '"VARCHAR"'))
    WHEN 'BIGINT' THEN json_object('intValue', from_json(v, '"BIGINT"')::VARCHAR)
    WHEN 'UBIGINT' THEN json_object('intValue', from_json(v, '"UBIGINT"')::VARCHAR)
    WHEN 'DOUBLE' THEN json_object('doubleValue', from_json(v, '"DOUBLE"'))
    WHEN 'BOOLEAN' THEN json_object('boolValue', from_json(v, '"BOOLEAN"'))
    WHEN 'NULL' THEN json_object()
    ELSE json_object('stringValue', v::VARCHAR)
END;
CREATE OR REPLACE MACRO otlp_any2(v) AS
CASE json_type(v)
    WHEN 'ARRAY' THEN json_object('arrayValue', json_object('values', list_transform(from_json(v, '["JSON"]'), lambda x: otlp_any3(x))))
    WHEN 'OBJECT' THEN json_object('kvlistValue', json_object('values',
        list_transform(map_entries(from_json(v, '"MAP(VARCHAR, JSON)"')), lambda e: json_object('key', e.key, 'value', otlp_any3(e.value)))))
    ELSE otlp_any3(v)
END;
CREATE OR REPLACE MACRO otlp_any1(v) AS
CASE json_type(v)
    WHEN 'ARRAY' THEN json_object('arrayValue', json_object('values', list_transform(from_json(v, '["JSON"]'), lambda x: otlp_any2(x))))
    WHEN 'OBJECT' THEN json_object('kvlistValue', json_object('values',
        list_transform(map_entries(from_json(v, '"MAP(VARCHAR, JSON)"')), lambda e: json_object('key', e.key, 'value', otlp_any2(e.value)))))
    ELSE otlp_any3(v)
END;
-- A JSON object of attributes, as an OTLP list of key and value.
CREATE OR REPLACE MACRO otlp_attributes(j) AS
coalesce(
    list_transform(map_entries(from_json(j::JSON, '"MAP(VARCHAR, JSON)"')), lambda e: json_object('key', e.key, 'value', otlp_any1(e.value))),
    []::JSON[]);

-- One trace, as OTLP/JSON for a file: one line per span, each a complete
-- ExportTraceServiceRequest with a single span, as the file exporter of the
-- collector writes them, so that the otlpjsonfile receiver and read_otlp_traces
-- read it back. A span at a time keeps memory flat for a trace of any size.
CREATE OR REPLACE MACRO otlp_trace_jsonl(tid) AS TABLE
SELECT to_json({
    'resourceSpans': [{
        'resource': {'attributes': otlp_attributes(resource_attributes)},
        'scopeSpans': [{
            'scope': {'name': coalesce(scope_name, ''), 'version': coalesce(scope_version, ''), 'attributes': otlp_attributes(scope_attributes)},
            'spans': [{
                'traceId': trace_id,
                'spanId': span_id,
                'parentSpanId': coalesce(parent_span_id, ''),
                'traceState': coalesce(trace_state, ''),
                'flags': coalesce(flags, 0),
                'name': name,
                'kind': kind,
                'startTimeUnixNano': epoch_ns(start_time_unix_nano)::VARCHAR,
                'endTimeUnixNano': (epoch_ns(start_time_unix_nano) + duration_time_unix_nano)::VARCHAR,
                'attributes': otlp_attributes(span_attributes),
                'droppedAttributesCount': coalesce(dropped_attributes_count, 0),
                'events': coalesce(list_transform(from_json(events_json::JSON, '["JSON"]'), lambda e: json_object(
                    'timeUnixNano', from_json(e->'time_unix_nano', '"UBIGINT"')::VARCHAR,
                    'name', coalesce(from_json(e->'name', '"VARCHAR"'), ''),
                    'attributes', otlp_attributes(e->'attributes'))), []::JSON[]),
                'droppedEventsCount': coalesce(dropped_events_count, 0),
                'links': coalesce(list_transform(from_json(links_json::JSON, '["JSON"]'), lambda l: json_object(
                    'traceId', coalesce(from_json(l->'trace_id', '"VARCHAR"'), ''),
                    'spanId', coalesce(from_json(l->'span_id', '"VARCHAR"'), ''),
                    'traceState', coalesce(from_json(l->'trace_state', '"VARCHAR"'), ''),
                    'attributes', otlp_attributes(l->'attributes'))), []::JSON[]),
                'droppedLinksCount': coalesce(dropped_links_count, 0),
                'status': {'code': coalesce(status_code, 0), 'message': coalesce(status_status_message, '')}
            }]
        }]
    }]
}) AS line
FROM lake.main.otlp_traces
WHERE trace_id = tid;

-- What each collector's tap reports every 15 seconds, as metrics: its own
-- counters, and the metrics of its processors and its exporter.
CREATE OR REPLACE VIEW tap_metrics AS
SELECT service_instance_id AS instance, time_unix_nano AS time, name,
       coalesce(double_value, int_value::DOUBLE) AS "value", metric_attributes::JSON AS attrs
FROM lake.main.otlp_metrics_sum
WHERE service_name = 'alloy-tap'
UNION ALL
SELECT service_instance_id, time_unix_nano, name,
       coalesce(double_value, int_value::DOUBLE), metric_attributes::JSON
FROM lake.main.otlp_metrics_gauge
WHERE service_name = 'alloy-tap';

-- One row per collector and report. The counters add up from the start of a
-- session.
CREATE OR REPLACE VIEW tap_stats AS
SELECT
    instance,
    time,
    max("value") FILTER (WHERE name = 'alloy.tap.spans.seen') AS spans_seen,
    max("value") FILTER (WHERE name = 'alloy.tap.spans.skipped') AS spans_skipped,
    max("value") FILTER (WHERE name = 'alloy.tap.spans.kept') AS spans_kept,
    max("value") FILTER (WHERE name = 'alloy.tap.bytes.received') AS bytes_received,
    max("value") FILTER (WHERE name = 'alloy.tap.buffer.bytes') AS buffer_bytes,
    max("value") FILTER (WHERE name = 'otelcol_exporter_sent_spans') AS spans_sent,
    max("value") FILTER (WHERE name = 'otelcol_exporter_enqueue_size_bytes_sum' AND (attrs->>'exporter') = 'otlp_http') AS bytes_sent,
    coalesce(sum("value") FILTER (WHERE name = 'otelcol_exporter_enqueue_failed_spans'), 0) AS spans_enqueue_failed,
    coalesce(sum("value") FILTER (WHERE name = 'otelcol_exporter_send_failed_spans'), 0) AS spans_send_failed,
    coalesce(sum("value") FILTER (WHERE name IN ('otelcol_exporter_send_failed_spans', 'otelcol_exporter_enqueue_failed_spans')), 0) AS spans_failed,
    max("value") FILTER (WHERE name = 'otelcol_exporter_queue_size' AND (attrs->>'data_type') = 'traces') AS queue_size
FROM tap_metrics
GROUP BY instance, time;

-- The same, as a rate per second between two reports.
CREATE OR REPLACE VIEW tap_rates AS
WITH d AS (
    SELECT
        instance, time, buffer_bytes, queue_size,
        epoch(time) - epoch(lag(time) OVER w) AS seconds,
        greatest(spans_seen - lag(spans_seen) OVER w, 0) AS d_seen,
        greatest(spans_skipped - lag(spans_skipped) OVER w, 0) AS d_skipped,
        greatest(spans_kept - lag(spans_kept) OVER w, 0) AS d_kept,
        greatest(bytes_received - lag(bytes_received) OVER w, 0) AS d_received,
        greatest(spans_sent - lag(spans_sent) OVER w, 0) AS d_sent,
        greatest(bytes_sent - lag(bytes_sent) OVER w, 0) AS d_bytes_sent,
        greatest(spans_enqueue_failed - lag(spans_enqueue_failed) OVER w, 0) AS d_enqueue_failed,
        greatest(spans_send_failed - lag(spans_send_failed) OVER w, 0) AS d_send_failed,
        greatest(spans_failed - lag(spans_failed) OVER w, 0) AS d_failed
    FROM tap_stats
    WINDOW w AS (PARTITION BY instance ORDER BY time)
)
SELECT
    instance, time, buffer_bytes, queue_size,
    d_seen / seconds AS spans_seen_per_s,
    d_skipped / seconds AS spans_skipped_per_s,
    d_kept / seconds AS spans_kept_per_s,
    d_received / seconds AS bytes_received_per_s,
    d_sent / seconds AS spans_sent_per_s,
    d_bytes_sent / seconds AS bytes_sent_per_s,
    d_enqueue_failed / seconds AS spans_enqueue_failed_per_s,
    d_send_failed / seconds AS spans_send_failed_per_s,
    d_failed / seconds AS spans_failed_per_s
FROM d
WHERE seconds > 0;

-- What the processors the collectors ran report about themselves, as a rate per
-- second: items in and out, and spans filtered out.
CREATE OR REPLACE VIEW tap_processor_rates AS
WITH p AS (
    SELECT
        instance, time,
        coalesce((attrs->>'processor'), (attrs->>'filter'), 'sampler') AS processor,
        name AS metric,
        (attrs->>'sampled') AS sampled,
        attrs::VARCHAR AS a,
        "value"
    FROM tap_metrics
    WHERE name LIKE 'otelcol_processor_%'
)
SELECT
    instance, time, processor, metric, sampled,
    greatest("value" - lag("value") OVER w, 0) / nullif(epoch(time) - epoch(lag(time) OVER w), 0) AS per_s
FROM p
WINDOW w AS (PARTITION BY instance, processor, metric, a ORDER BY time);

-- What this lake holds, in one row, from its own data: when its spans start
-- and end, how many there are, and how many collectors reported. A recording
-- that you kept and open later says here what it is and from when.
CREATE OR REPLACE VIEW recording_info AS
SELECT
    (SELECT min(start_time) FROM trace_summary) AS first_span,
    (SELECT max(start_time) FROM trace_summary) AS last_span,
    (SELECT count(*) FROM trace_summary) AS traces,
    (SELECT sum(spans) FROM trace_summary) AS spans,
    (SELECT count(DISTINCT root_service) FROM trace_summary) AS root_services,
    (SELECT count(DISTINCT instance) FROM tap_stats) AS collectors;
{{- end -}}

{{/*
The SQL that the DuckDB of the MCP server starts with. It fills the DuckLake:
otlp_serve receives what the taps send, over OTLP/HTTP, and writes it into
Parquet files. The tables exist already, created by the init container.
*/}}
{{- define "alloy.capture.initSql" -}}
INSTALL otlp FROM community;
INSTALL ducklake;
INSTALL sqlite;
LOAD otlp;
LOAD ducklake;
LOAD sqlite;
ATTACH 'ducklake:sqlite:/data/lake.sqlite' AS lake (DATA_PATH '/data/lake/');
-- It listens on loopback only. The taps reach it through the gateway, which
-- requires the access token, so it has no authentication of its own.
SELECT * FROM otlp_serve('otlp:127.0.0.1:14318', catalog := 'lake', allow_other_hostname := true, disable_auth := true);

{{ include "alloy.capture.views" . }}
{{- if .Values.capture.duckdb.lockdown }}

-- From here on, SQL that comes in through the MCP server can only read and write
-- the lake and the spill directory: no other files, no new extensions, no
-- settings changes. The lake keeps working: otlp_serve writes it through the
-- same DuckDB, inside the allowed directories.
SET allowed_directories = ['/data/lake/', '/duckdb-tmp/'];
SET enable_external_access = false;
SET allow_community_extensions = false;
SET lock_configuration = true;
{{- end }}
{{- end -}}

{{/*
The SQL of the DuckDB inside Grafana's data source. It only reads the DuckLake,
which another process fills.
*/}}
{{- define "alloy.capture.grafanaInitSql" -}}
INSTALL ducklake;
INSTALL sqlite;
INSTALL otlp FROM community;
LOAD otlp;
LOAD ducklake;
LOAD sqlite;
ATTACH 'ducklake:sqlite:/data/lake.sqlite' AS lake (DATA_PATH '/data/lake/', READ_ONLY);

{{ include "alloy.capture.views" . }}
{{- end -}}

{{/*
Settings for the DuckDB that the MCP server runs, so that a big query spills
into its own volume, and fails with an error, instead of filling the pod's disk
or memory. Grafana's data source runs its own DuckDB without these.
*/}}
{{- define "alloy.capture.duckdbSettings" -}}
SET temp_directory = '/duckdb-tmp';
SET max_temp_directory_size = '{{ .Values.capture.queryBuffer.size }}B';
SET memory_limit = '{{ .Values.capture.duckdb.memoryLimit }}';
SET threads = 2;
SET preserve_insertion_order = false;
{{- end -}}

{{/*
Settings for the DuckDB inside Grafana's data source. Panels run their queries
at the same time, and DuckDB reads with one thread per core, each with buffers
of its own, so without a limit on threads the queries run out of memory. A big
query spills into the same volume as the MCP server's, which is shared and
writable by both, instead of failing because the working directory of Grafana
can't be written.
*/}}
{{- define "alloy.capture.grafanaSettings" -}}
SET threads = 1;
SET memory_limit = '{{ .Values.capture.grafana.memoryLimit }}';
SET preserve_insertion_order = false;
SET temp_directory = '/duckdb-tmp';
SET max_temp_directory_size = '{{ .Values.capture.queryBuffer.size }}B';
{{- end -}}

{{/*
Settings for the DuckDB of the export container, which reads a trace out of the
lake. It has its own memory limit, because its container has its own.
*/}}
{{- define "alloy.capture.exportSettings" -}}
SET threads = 1;
SET memory_limit = '{{ .Values.capture.export.memoryLimit }}';
SET preserve_insertion_order = false;
SET temp_directory = '/duckdb-tmp';
SET max_temp_directory_size = '{{ .Values.capture.queryBuffer.size }}B';
{{- end -}}
