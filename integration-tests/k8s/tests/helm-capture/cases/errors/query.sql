-- Did the failing traces arrive with their errors? Every span of failing-service
-- fails, so its traces all have an error.
SELECT
    count(*) > 0 AS seen,
    bool_and(has_error) AS all_have_errors
FROM trace_summary
WHERE root_service = 'failing-service';
