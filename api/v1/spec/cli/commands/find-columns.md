# Find sorting and result columns

The sort and grouping flags determine the order and contents of [find](find.md) results.

## The sort flag

Send the word as typed in `sort`, a field as [`PathSort`](../../api/schemas/PathSort.md) names it: path, size, file_size, on_disk, files, modified, registered, refreshed, a tag `KEY` or an attribute `@KEY`.
The server refuses any other word, and the command shows its error.
`--sort on_disk` is the space on disk alone, so a Bucket's rows, which have none, come last; `--sort size` orders by the figure each row shows.

## The group-by flag

Send the requested keys in group_by and request `include: [groups]`.

## The group-sort flag

Send the word as typed in `group_sort` ([`PathQuery`](../../api/schemas/PathQuery.md#group_sort)).

## The path ON DISK column

Use the [two-figure headings and column order](../output-human.md#read-both-byte-figures).
When every row is a Filesystem's, this column shows size under SIZE. Otherwise show each row's space on disk under ON DISK, with `—` for a Bucket.
In TSV, `allocated_bytes` gives space on disk.

## The grouped KEY column

Use the key in `group_by` that names the row's group in `groups`.

## The grouped VALUE column

For paths without a value, print `—`.

## The grouped FILES column

Use the [grouped bound `≥` for positive `truncated_count`](../output-coverage.md#unread-entries).
If no path for the value adds a measurement, the count is null. Print [`—` alone](find.md#count-paths-and-measurements-in-a-group).

## The grouped SIZE column

For a known size, use the [grouped bound `≥` for positive `truncated_count`](../output-coverage.md#unread-entries).
For a null size print [`—` alone](../output-coverage.md#unknown-and-incomplete-sizes), whatever `truncated_count` is.

## The grouped ALLOCATED column

A Bucket path has no allocation figure and adds none (`allocation_unknown_count`).
When the cell has a figure, follow the [rule for reporting what the total leaves out](../output-coverage.md#report-what-a-printed-size-leaves-out).

## The grouped UNCOSTED column

Use the count from [`PathGroup`](../../api/schemas/PathGroup.md). The [unknown-cost categories](find.md#report-what-grouped-costs-leave-out) also govern the note.

## The grouped UNPRICED column

Include the unpriced files from paths of unknown cost. COST/MO excludes them.
In wide output, apply [the rules for unpriced files and empty cells](find.md#report-what-grouped-costs-leave-out).
Print the count and size as in `12 files, 3.5 MiB`, or `12 files, —` when their size is unknown.
TSV gives two columns.

## The grouped PRICE BASIS column

Apply the [TSV cost encoding](../output-cost.md#include-the-cost-column) to the value's `price_basis`: `provider`, `assumed`, or `\N` when it has no amount.

## The path KIND column

Use observation.kind, with `—` for a path never refreshed, as in [nearest KIND](paths.md#the-nearest-kind-column).

## The path PATH column

Use the [path address and TSV columns](paths.md#the-nearest-path-column): `slug:path` in the table, and the storage ID and path in separate TSV columns.

## The path REFRESHED column

Show the age of the measurement, or `never` for an unmeasured path, as in [nearest REFRESHED](paths.md#the-nearest-refreshed-column).

## The path UNSIZED column

Use the count and missing-value rule of [`ls` UNSIZED](ls.md#the-unsized-column).

## The path UNMEASURED column

Use the count and missing-value rule of [`ls` UNMEASURED](ls.md#the-unmeasured-column).
