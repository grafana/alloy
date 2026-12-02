-- What the lake says about itself: it has traces, its spans have a start and an
-- end, and at least the three collectors reported. The baseline keeps sending,
-- so only conditions, not counts.
SELECT
    traces > 0 AS has_traces,
    spans >= traces AS spans_cover_traces,
    last_span >= first_span AS times_in_order,
    root_services >= 3 AS has_root_services,
    collectors >= 1 AS collectors_reported
FROM recording_info;
