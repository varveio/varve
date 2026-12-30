# Observation: rules

| `kind` | `entry` | `subtree` | `exclusions` |
|---|---|---|---|
| `absent` | null | null | null |
| `file`, `object` | set | null | null |
| `directory`, `prefix` | null | set | set |
| `object_and_prefix` | set | set | set |
| `symlink`, `other` | null | null | null |

`absent` is only reported with `full` coverage, and only by a read
that began after the path was registered. A read that left
something out cannot say a path is gone; and no read reports gone
a path that was registered after it began, which an inventory's
listing may well have been. A read that finds nothing at the path
and may not say `absent` leaves the path's observation as it was.
`refreshPath` states both rules in full (*What a read publishes* in
spec/api/refreshPath-publication.md).

## Observation window

`observed_from` and `observed_at` bound the storage reads that
produced the observation: `observed_from` is the earliest read start,
and `observed_at` is the latest read end.

- For a live read, `observed_from` is when the walk or first provider
  request began (the plan's `started_at` for a client's read), and
  `observed_at` is when the read ended.
- For an observation read from an inventory, `observed_from` is the
  earliest start time among the surviving listing ranges covering the
  path, and `observed_at` is the latest end time among them (for an
  unpatched listing, `result.listing_started_at` and
  `result.listing_finished_at`).
- For an observation read from a store's own report, `observed_from`
  and `current_through` are `result.current_through`, and `observed_at`
  is `result.report.reported_at`.
- `observed_from` is null or omitted when a covering range has no
  recorded start time, or for an observation recorded without one.
  In freshness comparisons an unknown start sorts oldest
  ([*Publication rules*](../refreshPath-publication.md#publication-rules)).

## Related rules

- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
