# Where a displayed figure comes from

Before changing a size column, trace the figure to its read. A registration, an
inventory and a live walk can each describe the same folder at a different time.
Filling an empty cell from another source can silently combine all three.
[CLI read-source contract](../../api/v1/spec/cli/the-inventory-first-and-live-by-name.md)

| Reader | Source of the figures | Where to look |
|---|---|---|
| `show`, `paths`, ungrouped `find` | The path's stored observation supplies the file count and sizes. It can predate or postdate the selected inventory. Cost on `show` has its own inventory source. | [Show](../../internal/cli/show.go) · [Registered row columns](../../internal/cli/pathcolumns.go) |
| `ls` | One level of contents. From an inventory, a folder can have a measured subtree. A live page has only the entry facts it read. | [Contents request and columns](../../internal/cli/ls.go) · [Name page](../../internal/explore/entries_names.go) · [Bounded sums](../../internal/listingread/bucket_prefix_sizes.go) |
| `du` | A usage report. Live disk usage feeds one walk to the tally. Its listing budget can expire while the tally finishes processing delivered entries. | [LiveUsage](../../internal/listingread/live_read.go) · [TestLiveUsageBudgetKeepsDeliveredRows](../../internal/listingread/live_read_test.go) · [Summarized report](../../internal/usage/summarized.go) |
| `patterns` | The file-pattern reader needs two passes over the same names. A live disk read lists the held folder once into a temporary file. It removes the temporary directory before answering. | [Temporary listing](../../internal/listingread/temporary_inventory.go) · [Pattern inference](file-patterns.md) |
| Grouped `find` | The inventory's exclusive shares or the contributing paths' own observations, per storage. | [Grouped figures](grouped-figures.md) |

What a Bucket level reads from its inventory depends on its order:

- In name order, `ls` reads its page alone. It sums a key prefix only when neither a registered
  path's stored totals nor the level's stored profile give them, and only when the prefix has
  few enough rows to sum within the page's time. Its rows are counted from where its keys lie.
- In any other order, `ls` reads the level's names once and refuses a level too large to sum
  whole before it sums anything. It then sums the key prefixes those stored totals do not give.
  It holds the level, with its last order, for the pages that follow. Each of those pages checks
  the inventory again and reads nothing else of it.

A usage report of a Bucket inventory reads as follows:

- A report of the summary alone, with no panel, filter or deeper level, first counts the scope's
  objects from the key index, which reads no sizes. The scope must hold at least 2,048 objects
  for itself and for each child and registered path below it. One Summarize then sums them all
  instead of the walk, and a second counts folder markers under the children that hold an object
  of 0 bytes.
- That summary does not refuse a key that holds a NUL byte below the path's own level, as the
  walk does. A time outside the years 1 to 9999 behind a later one leaves its folder dated,
  where the walk does not.
- An imported listing of one prefix is always walked, so each of its keys and times is checked.
- A report whose panels look from the sole child the path leads down to finds that child from
  the names of each level, unless it has a filter. One walk then counts both scopes. It walks
  again for each level that the names do not settle, or for each scope when the two together
  hold more folders than the report's limit.

The CLI selects a live read for `ls`, `du` and `patterns` when no inventory is in use
or the caller requests `--live`. Live listing must be enabled. A disk must be
reachable on the server's machine, and a Bucket must support the requested read.
An unreadable selected inventory is a refusal. Live reads publish no path observation.
[Source rules](../../api/v1/spec/cli/the-inventory-first-and-live-by-name.md) ·
[Live and saved disk comparison](../../internal/service/live_parity_linux_test.go)

## Which time to compare

Use the producing read's timestamp. A registration carries `observation.observed_at`.
Inventory contents carry `listing.observed_at`, and a usage report carries
`observed_at`.

The inventory result records `listing_finished_at`. A version can also date individual
rows.

A group's oldest and newest times describe figures that actually contributed. Both can
be null. [Entry pages](../../internal/server/entries_wire.go) ·
[Usage reports](../../internal/server/usage.go) ·
[Inventory results](../../internal/server/inventories_wire.go)

The CLI's inventory-table note checks for independent measurements newer than the
answer. For example, a live folder observation written *into* the selected inventory
can be newer than the original listing end. Counting that observation in the note would
tell readers to disregard a figure the inventory already holds.

`measuredAfter` keeps the query scope, narrows the lower time bound to one nanosecond
after the listing, and pages by path in batches of 1,000. It excludes observations
belonging to the selected inventory. It reports the count and names up to three.

Grouped queries check each partition storage's selection. JSON and TSV skip the extra
query. [Note implementation](../../internal/cli/measured_after.go) ·
[TestNoteMeasuredAfter, TestSummaryNoteMeasuredAfter and TestFindGroupsNoteKeepsScope](../../internal/cli/measured_after_test.go)

## Missing, zero and incomplete

| Evidence | What the renderer must preserve |
|---|---|
| No contributing measurement | Keep the figure null. A path observed absent has no subtree. |
| Empty measured folder or listed registration owning no files | Keep its measured zero. |
| Some known lengths or allocations | Show the known sum with its omission count. A count can be known even when no length is known. |
| Truncated coverage | Qualify known figures. Never place a lower-bound mark on an unknown size. |
| Explicit `unread_entries_only` | Use the count for the qualifying read. Do not infer it from exclusions or multiply it across overlapping rows. |

Browse distinguishes an exact entry size from an incomplete subtree. The usage report
and stored observation detail carry the explicit unread count through to presentation.
The registered-row CLI renderers check the same unread-only qualification.

A grouped tag value has its own truncation count. The tag picker uses that count when
displaying a size.

See [Browse](../../ui/src/explorer/StorageExplorer.tsx),
[usage report](../../ui/src/overview/StorageOverview.tsx),
[observation detail](../../ui/src/paths/Observation.tsx) and the
[tag picker](../../ui/src/record/FilterPicker.tsx). The
[coverage contract](../../api/v1/spec/cli/output-coverage.md) owns the marks and notes
for each output format.
