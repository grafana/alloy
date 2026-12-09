-- Did the processors the session asked for run, in order, and count the spans
-- that went through them?
SELECT (attrs->>'processor') AS processor, max("value") > 0 AS counted
FROM tap_metrics
WHERE name = 'otelcol_processor_incoming_items'
GROUP BY 1
ORDER BY 1;
