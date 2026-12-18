# PathGroup: rules

Group matching paths by the effective value of one tag key and total their sizes for each value.
Registered paths nest. A plain sum would count a file once for every registered path above it.

## Choose a rule for each storage

Use `partition` when the storage has an inventory in use and `subtree` when it has none.
Adding a storage to a query never changes what another storage adds.

## Partition files among registered paths

Under `partition`, count every file once, under its nearest registered path.
A path adds what it holds less what the registered paths below it hold (its `own`).
For a file with several names (hard links), choose the most deeply nested registered path that holds one of its names.
If equally deep registered paths tie for that file, choose the one holding the first name in listing key order.

Take every figure from the inventory in use and none from the paths' observations.
For a Bucket, take the own figures an inventory count stored from it (`buildFigures`); no request reads a Bucket's inventory.
For a Filesystem, read its inventory in use for the request.
Counts, sizes and modification times describe the files the inventory lists.
The observation time is the end of its listing.
Count a path as truncated when the inventory could not read everything it holds.
A Bucket's stored figures may not be counted for the inventory in use and the paths registered now, or may have been counted at a class minimum other than the one the Bucket's price line has now.
Then no path of the storage adds: each adds nothing and is counted in `uncounted_count`, `cost_unknown_count`, `size_unknown_count` and `allocation_unknown_count`.
Registering, unregistering or relinking a path, and a refresh of the keys under a folder, leave them not counted until an inventory count ([`buildFigures`](../buildFigures.md#when-stored-figures-are-cleared)).
A path that has no stored figures of its own while the storage's are counted adds nothing.
It is counted in `cost_unknown_count`, `size_unknown_count` and `allocation_unknown_count`.
Its files are the own files of the nearest registered path above it that has figures, which adds them, so that the storage's total stays whole.
Such a path is counted in `counted_above_count` where the path holding its files adds in the answer, its files in the value of that path.
It is counted in `uncounted_count` where the path holding its files does not add, as when the scope leaves it out: no figure of the answer then has its files.
An inventory count gives either its figures, unless it leaves the path one that the next paragraph counts in `unobserved_count` or `truncated_count`.

A path adds its own
files whether or not it was ever refreshed, and zero when the
inventory lists none for it, except where the inventory has no
figure for it: a path whose stored observation is newer than the
end of the inventory's listing and does not name that inventory
(`Observation.inventory_id`) adds nothing and is counted in
`truncated_count`, and a path registered after that end, never
refreshed, of which the inventory lists nothing, at the path or below
it, adds nothing and is counted in `unobserved_count`. Nothing says
what such a path holds, and a zero is shown only where it is known. A relink
registers the path anew. On a Bucket, a refresh of such a folder reads
its keys into the inventory in use, and an inventory count after it
gives it its figures; a count alone does not, as it counts the same
listing. A path
registered before that end, of which the inventory lists nothing,
adds a real zero.

Count each of these two cases in `cost_unknown_count`, `size_unknown_count` and `allocation_unknown_count`.

## Count everything inside a match once

Under `partition`, a registered path the filter does not match adds its own files to the nearest path above it that the filter matches.
It stays out when one of the filter's tag conditions fails on it.
Read each tag condition with that path's tags, its effective value of a key, and for a `direct:` condition the value set nearest it, from it up to the matching path.
Read every other condition as the matching path meets it, so no condition on attributes, the path, text, sizes, files or dates, negated or not, leaves a path out.
A path under no matching path adds nothing, and the storages and scope of the filter bound every path.
Each file still counts once: a path adds its own files to itself when it matches, and otherwise to the nearest matching path alone.
In a group, a path that adds this way adds under its own effective value of the key.
`path_count` counts the matching paths alone.
The counts of paths whose figures are unknown, truncated or not priced count a path that adds this way only where its own figures are such: a path of a Bucket that adds whole figures counts in no count of the paths of a value it does not match in.

The path `atlas/` has the attribute `kind: product` and holds 100 bytes, 95 of them under the registered path `atlas/zarr/`, which has `kind: asset`.
The filter `@kind:product` totals 100 on either rule.
With `owner: dana` set on `atlas/` and `owner: lee` on `atlas/zarr/`, the filter `@kind:product owner:dana` totals 5, as `owner:dana` alone does.

## Use the last refresh of a subtree

Under `subtree`, a path adds the subtree its last refresh measured only when no path above it in the same value has a measurement.
Subtract nothing because the two refreshes measure at different times.
A registered file or object adds itself under the same ancestor test.

A path has a measurement when its observation has an `entry` or a `subtree`, whether or not the length in it is known.
A path with none was never refreshed, or its last refresh found nothing it measures there (`absent`, `symlink`, `other`).
Such a path adds nothing and does not itself keep the paths below it from adding.

## Sizes

First settle which paths add, by the rule of each storage.
Sum the sizes and their counts for what those paths add, as for a `Measure` ([*A sum of what is known*](Measure.md)).

On `subtree`, set aside a path whose measurement does not add because a path above it adds, or whose refresh found nothing to measure.
In a Bucket as on a Filesystem, such a path leaves nothing out and is in neither count of paths with unknown size or allocation.
On `partition`, set no path aside this way. Use the partition rule whatever the path's refresh found.

Of the paths not set aside, count missing figures by path, as `cost_unknown_count` counts paths of no known cost.

| Path not set aside | Where it counts |
|---|---|
| It has no figure to add because it was never refreshed (`unobserved_count`) or the inventory has no figure for it (`partition`). | Both `size_unknown_count` and `allocation_unknown_count`. |
| It is in a Bucket and adds its lengths. A Bucket has no space on disk. | `allocation_unknown_count` alone. |

When no path adds to a value, `file_count`, `size_bytes` and `allocated_bytes` are null, never 0.
So are `last_modified_at`, `oldest_observed_at` and `newest_observed_at`.
None of its paths has a known cost, so `estimated_storage_cost` is null too.
A value has no contributing path exactly when each of its paths falls into one of these cases.

- Its storage uses `subtree` and the path has no measurement, as when it was registered and never refreshed.
- Its storage uses `partition` and the inventory has no figure for the path.

Such a value keeps its nulls until at least one of its paths adds.
A path with a measurement that holds nothing adds a real 0.
So does a path on `partition` whose inventory lists no file for it, unless the inventory has no figure for it (`partition`).
Never fill a null from another reading. A path on `subtree` never adds the inventory's figures, nor a path on `partition` its observation.

## Cost

A value's `estimated_storage_cost` is what keeping its files stored costs a month ([*Estimated cost*](../wire-rules.md#estimated-cost)).
Sum what could be priced and count what could not as unpriced.
A value with a Bucket path and a Filesystem path states the Bucket's cost.

### Paths with a known cost

A path in a Bucket on the `partition` rule has a known cost, unless the inventory has no figure for it (`partition`).
Use the cost of the path's own files from the inventory in use, as a usage report of that Bucket gives it.
Add its `monthly_usd` to the amount when it has one.
Add its `billable_bytes`, `unpriced_objects` and `unpriced_bytes` each to the sum of that member.
A path that nothing could be priced in, whose `monthly_usd` is null, adds no amount, and adds both of its unpriced members all the same.

### Paths with no known cost

No other path has a known cost. A Filesystem has no price, and the record keeps no storage class for a path whose Bucket has no inventory in use.
`cost_unknown_count` counts those paths.
Such a path is unpriced whole. Add the files it contributes to the value's `file_count` to `unpriced_objects`, and the bytes it contributes to `size_bytes` to `unpriced_bytes`.
A path that adds nothing to the sizes, as one that was never refreshed, adds nothing here.

### Read the cost of the value

`unpriced_bytes` sums the known parts: a path's `unpriced_bytes` in the known-cost case and its `size_bytes` in the unknown-cost case. It is null when none is known.
`monthly_usd` is null when no path of the value added an amount. The cost then counts what is unpriced and states no amount.
The cost itself is null only when no path of the value that adds, matched or not, has a known cost ([*Count everything inside a match once*](#count-everything-inside-a-match-once)).

The amount is a lower bound whenever `unpriced_objects`, `cost_unknown_count` or `truncated_count` is above 0, and no client shows it as the whole.
A path with no known cost is not in the amount, also when it was never refreshed and so counts no file as unpriced.
Each storage's `pricing`, in `storages`, says by which prices.

## Read the group's basis and overlaps

`basis` is `partition` or `subtree` when every storage with a matching path used that rule, and `mixed` when some used each.
`storages` names the rule of each.
When no path matches, no storage used either rule, and the group is `basis: subtree`, `storages: []`, `overlaps: false`, `total_values: 0` and `values: []`.

Under `subtree` a file can count in two values, and `overlaps` says that this may have happened.
It is true when a contributing path in a `subtree` storage lies above another contributing path in that storage and the paths add to different values of this key.
Under this rule, a path that was never refreshed adds to none.
The test looks at the registered paths and which were refreshed, not at their files. The record keeps counts and not file names, so it cannot say whether the path below held any file when the path above was measured.

## Example with nested paths

The parent `atlas` holds 100 bytes and its child `atlas/runs/42` holds 40.
When both have the same tag value, either rule gives 100.

| Storage rule for parent `keep` and child `scratch` | Result |
|---|---|
| `partition` | 60 for keep and 40 for scratch. |
| `subtree` | 100 for keep and 40 for scratch, with `overlaps: true`. |

When both are `keep` and the parent was never refreshed, `subtree` gives keep 40, with `unobserved_count: 1`.
When both are `keep` and the parent last found `absent`, `subtree` gives keep 40, with `unobserved_count: 0`.
