# What is read while it is in use

While an imported listing of one prefix is in use, every operation that reads the inventory in use ([`Storage.inventory_id`](schemas/Storage.md#inventory_id)) reads this listing and nothing else.
For `listEntries` and `getUsage`, the answer depends on the position of the requested path.

## List entries or read usage at or under the prefix

At or under the prefix, `listEntries` returns the level as listed: its entries and figures, with the `total`, `listing.coverage`, `unread_entries_only` and warnings of any inventory page.
At or under the prefix, `getUsage` returns the listing's figures with its `result.coverage` and `unread_entries_only`.

## List entries above the prefix

Above means the root, or a folder or key prefix that contains the listed prefix.
Return the one folder or key prefix that leads to the listed prefix and no other.

| Entry returned for a level above the prefix | Value of its `subtree` |
|---|---|
| Entry at the prefix itself | The listing's figures |
| Entry above the prefix | Null |

Above the prefix, `total` and `next_cursor` are null.
The page has `listing.coverage` of `truncated` without `unread_entries_only`, whatever the listing's own coverage.
The listing cannot tell what else the level holds. Make up no entry for it. Being above the prefix adds no warning.

## Read usage above the prefix

Above the prefix, `kind` is `directory` or `prefix`.
The answer has `coverage` of `truncated` without `unread_entries_only`, whatever the listing's own coverage.
Every `Measure` counts the files of the listing that are in its set, and nothing else.

| What the listing contributes to the set in a usage above the prefix | Result |
|---|---|
| A `file_count` above 0 | The count is a lower bound. |
| A size above 0 | The size is a lower bound. |
| Nothing above 0 for a size, as for one file of length 0 | The size is null, as an unknown size is, because it bounds nothing. |
| No file counted in a `Measure` | Its `file_count` and sizes are null, never 0 ([`Measure.file_count`](../../openapi/components/schemas/Measure.yaml)). |

For usage above the prefix, `children` is empty when `depth` is 0, as in any usage ([`UsageFigures.children`](../../openapi/components/schemas/UsageFigures.yaml)).
Otherwise it contains the one folder or key prefix that leads to the prefix.

## Refuse other paths for entries and usage

For either operation, refuse a path that is neither above nor at nor under the prefix.
Return `INVENTORY_NOT_USABLE`, status 409, with the `reason` `outside_prefix`.
Include `storage_id`, `inventory_id`, `scope_prefix` and `path` in `details`, as for a refresh from a listing named ([`refreshPath`, check 4](refreshPath-named-listing.md#a-listing-named)).
Never answer such a path with an empty page, a zero count or size, or a missing inventory path (`not_in_inventory`, a null `kind`).
The listing says nothing of it. Read nothing live in its place.

## Refresh a path or summarize its files

For refresh from the inventory in use with no listing named, apply [the named-listing check](refreshPath-named-listing.md#a-listing-named) (`refreshPath`, check 4).
For a root refresh from `inventory`, [the earlier source check](refreshPath-checks.md#the-order-of-the-checks) refuses the request (check 4).
For the unnamed inventory refresh, read a path at or under the prefix from the listing. Refuse any other nonroot path, including one above the prefix, with `outside_prefix`.

For `getPathPatterns`, the prefix check follows the earlier checks in [the operation's own order](getPathPatterns.md), for a Filesystem and for a Bucket alike (check 3).
For a Filesystem these include refusing a listing of names alone (`NOT_IMPLEMENTED`).
After those checks, summarize a path at or under the prefix from the listing as from any inventory. Refuse any other path, including one above the prefix, with `outside_prefix`.
A summary covers every file under its path. Above the prefix the listing has only part of them, so a summary never gives the null count usage can give there ([`Measure.file_count`](../../openapi/components/schemas/Measure.yaml)).

## Observe registered paths

Putting the prefix listing in use publishes observations of registered paths at and under the prefix and of no other ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id), step 3).
For a path being registered at or under the prefix, use the ordinary first-observation table with this listing as the inventory in use ([`Storage.live_listing`](schemas/Storage.md#live_listing)).
The listing gives the observation only where it has something at the path. Where it has nothing, the live read is the next source, or the read is skipped.
A path registered anywhere else gets its first observation as in a storage with no inventory in use ([`registerPath`](registerPath.md)).

## Count registered paths in partition totals

An inventory analysis stores no figures from a listing of one prefix ([`analyzeInventory`](analyzeInventory.md), step 5).
While such a listing of a Bucket is in use, no path of the Bucket adds to the `partition` totals of `queryPaths` ([`PathGroup`](schemas/PathGroup.md)): each adds nothing and is counted in `without_stored_totals_count`, `cost_unknown_count`, `size_unknown_count` and `allocation_unknown_count`, as when the stored totals are not counted.

For a Filesystem on the `partition` rule, the two exceptions of time that rule states come first, wherever the path lies: a path whose stored observation is newer than the end of the listing adds nothing and is counted in `truncated_count`, and a path registered after that end, never refreshed, of which the listing lists nothing, adds nothing and is counted in `unobserved_count`.

| Path of a Filesystem when neither time exception applies | Contribution to the partition |
|---|---|
| At or under the prefix | Add as from any inventory. |
| Above the prefix | Add what the listing lists of the path's own. Count the path in `truncated_count`. |
| Anywhere else | The inventory has no figure for the path. Add nothing and count it in `truncated_count`. |

## Count one folder of a machine

In `getMachineUsage`, a Filesystem with a prefix listing in use contributes only what that listing lists at or under the machine folder asked for.
This can be part of the listing or none of it.
The answer then has `coverage` of `truncated` without `unread_entries_only`, even where the listing's own coverage is `full`.
