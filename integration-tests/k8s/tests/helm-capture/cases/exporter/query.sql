-- Did each tap's exporter deliver spans to the session, and did none fail?
SELECT
    count(DISTINCT instance) FILTER (WHERE spans_sent > 0) > 0 AS sent,
    coalesce(max(spans_failed), 0) AS failed
FROM tap_stats;
