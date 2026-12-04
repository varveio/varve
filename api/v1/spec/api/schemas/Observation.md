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

## Related rules

- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
