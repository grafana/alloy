-- Did the trace of thousands of spans arrive whole? many-spans sends one trace
-- of 2000 spans.
SELECT max(spans) = 2000 AS whole
FROM trace_summary
WHERE root_service = 'many-spans';
