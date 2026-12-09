# Test cases

Each folder is one test case, run against the data a capture session stored:

- `query.sql` is a DuckDB query. It reads the data through the views and the
  macro that the session defines: `traces()` and `spans` for the recorded spans,
  `trace_summary` for one row per trace, `recording_info` for what the lake holds in one row, and `tap_metrics`, `tap_stats`,
  `tap_rates` and `tap_processor_rates` for what each collector's tap reports.
- `expected.yaml` lists the rows the result must start with.

To add a case, add a folder with both files. The test picks it up by itself.

The cases check what the taps sent to the session, and what they said about it.

## How results are checked

- Expected rows are compared with the first rows of the result, in order. Extra
  rows at the end of the result are ignored.
- Only the fields listed in an expected row are compared. Values are compared
  as text, so `5` matches `"5"`. Don't return lists: Grafana's DuckDB data source can't
  show them. Join them into one string instead.
- The baseline (`checkout`, `cart`, `payment`) keeps sending while the test runs, so row counts change. Have the
  query turn them into a condition, such as `count(*) > 0`, and expect `true`.
- A case is retried until it matches, because the session needs a few seconds
  to store the first data.
