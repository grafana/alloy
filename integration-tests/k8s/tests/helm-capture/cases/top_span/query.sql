-- The most common span of checkout, which sends the same spans over and over, and
-- whether its duration was recorded. Other senders may be running too. With
-- equal counts, the name that sorts first wins.
SELECT
    service_name,
    name AS span_name,
    count(*) > 0 AS seen,
    max(duration_time_unix_nano) > 0 AS has_duration
FROM traces()
WHERE service_name = 'checkout'
GROUP BY service_name, name
ORDER BY count(*) DESC, name
LIMIT 1;
