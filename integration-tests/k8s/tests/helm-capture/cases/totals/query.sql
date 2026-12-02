-- Did spans arrive, in traces, from checkout? Other senders may be running too, so
-- this only looks at checkout.
SELECT
    count(*) > 0 AS has_spans,
    count(DISTINCT trace_id) > 0 AS has_traces,
    string_agg(DISTINCT service_name, ', ' ORDER BY service_name) AS services
FROM traces()
WHERE service_name = 'checkout';
