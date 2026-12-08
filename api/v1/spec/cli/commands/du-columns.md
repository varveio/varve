# Du table columns and grouping

These rules specify the fields in the fixed folder and storage class tables. The [du rules](du.md) select the view.

## The sort flag

Apply the [fixed table ordering](du.md#print-the-fixed-folder-table). Send the following sort value.

| Sort word | Filesystem | Bucket |
|---|---|---|
| size | allocated_bytes | size_bytes |
| file_size | size_bytes | size_bytes |
| cost | monthly_usd | monthly_usd |
| files | file_count | file_count |
| name | name | name |
| Flag omitted | allocated_bytes | Omit the sort parameter and keep the answer's order. |

## The class flag

For class grouping send `depth: 0`. Take the rows from the answer's `classes`, in [class order](du.md#group-by-storage-class).

## The FILES column

Read `subtree.file_count`. Apply the [`≥` rule for `coverage` of `truncated` without `unread_entries_only`](du.md#print-figures-from-an-incomplete-listing).

## The SIZE column

Apply the [single-figure headings](../output-human.md#read-a-byte-figure): ON DISK for a Filesystem's `subtree.allocated_bytes`, SIZE for a Bucket's `subtree.size_bytes`.
For a known size, apply the [`≥` rule for `truncated` coverage without `unread_entries_only`](du.md#print-figures-from-an-incomplete-listing).
A null size uses the [unknown-size form `—` whatever the coverage](../output-coverage.md#unknown-and-incomplete-sizes).
In TSV, `size_bytes` gives `subtree.size_bytes`.

## The COST/MO column

Format the row's `estimated_storage_cost` under the [cost rules](../output-cost.md#round-the-amount-for-display).
If the column [qualifies for display](../output-cost.md#include-the-cost-column), print `—` for a Filesystem or a row where nothing could be priced.

## The OBSERVED column

Use `row_observed_at` for TARGET and the child's `observed_at` for each child at any depth.
If that member is absent, use the answer's `observed_at`.
In `table` and `wide`, print the age for every row only when a row's time differs from the answer's `observed_at`.
In TSV, always print the time itself.

## The ALLOCATED column

In wide output use the [two-figure headings](../output-human.md#read-both-byte-figures). For a Filesystem, SIZE shows `subtree.size_bytes` with the same marks as ON DISK.
For a Bucket, ALLOCATED shows `—`.
In TSV, `allocated_bytes` gives `subtree.allocated_bytes`.

## The UNPRICED column

In wide output, combine the count and size, as in `12 files, 3.5 MiB`. Leave the cell empty for a Filesystem or a row with no unpriced files.
TSV gives two separate columns.

## The PRICE BASIS column

Use the [TSV cost encoding](../output-cost.md#include-the-cost-column) for the row's `price_basis`: `provider`, `assumed`, or `\N` where the row has no amount.

## The UNSIZED column

Read `subtree.unsized_files`, the count excluded from `size_bytes`.

## The UNMEASURED column

The final TSV column gives `subtree.unmeasured_entries`, the count left out of `allocated_bytes`.

## The CLASS column

Use `—` for objects whose class the listing does not record.

## The class SIZE column

Use `subtree.size_bytes` with the [same marks as the folder SIZE column](#the-size-column).

## The class FILES column

Use the same count and formatting as [folder FILES](#the-files-column).

## The class COST/MO column

Use the same cost and display rules as [folder COST/MO](#the-costmo-column).

## The class UNPRICED column

Use the same count, size and formats as [folder UNPRICED](#the-unpriced-column).

## The class PRICE BASIS column

Use the same price basis and encoding as [folder PRICE BASIS](#the-price-basis-column).

## The class UNSIZED column

Use [folder UNSIZED](#the-unsized-column) for this last TSV column.

## The COVERAGE column

Use the answer's `coverage` for every row.

## The TARGET argument

Send TARGET's storage and `path` for recorded storage. For a one-shot read send the provider URI. In the folder TSV, the first column is then `uri` and holds the Bucket root. The `path` column remains relative to that root.
