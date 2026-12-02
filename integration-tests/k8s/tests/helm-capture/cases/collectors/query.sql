-- Did the production collector's tap report, and did spans reach it and get recorded?
SELECT
    count(DISTINCT instance) AS collectors,
    max(spans_seen) > 0 AS seen,
    max(spans_kept) > 0 AS kept,
    max(bytes_received) > 0 AS bytes
FROM tap_stats;
