-- Every stored span has the IDs that make it part of a trace.
SELECT
    count(*) FILTER (WHERE trace_id IS NULL OR trace_id = '') AS spans_without_trace_id,
    count(*) FILTER (WHERE span_id IS NULL OR span_id = '') AS spans_without_span_id
FROM traces();
