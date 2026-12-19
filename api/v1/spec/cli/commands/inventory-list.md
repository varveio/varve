# varve inventory list: rules

- When the list has no row, exit 0. With `table` and `wide`: the note `no inventories` with the steps `to request one: varve inventory create STORAGE` and `to import one: varve inventory import STORAGE LOCATION`, STORAGE being the slug the command was given when it was given one. The note and its steps are on standard error, and standard output stays empty. `tsv` prints its header row, and nothing with `--no-header`; JSON prints the answer whole; with either the note is not printed.

## The size columns

Use `result.allocated_bytes` for Filesystem space on disk and `result.size_bytes` for Bucket size in a one-figure table.
Apply [the single-figure headings and mixed-list note](../output-human.md#read-a-byte-figure).

In `wide`, follow [the two-figure headings, order and note rule](../output-human.md#read-both-byte-figures).
For Filesystems alone, SIZE adds `result.size_bytes`; for Buckets alone, ON DISK adds `result.allocated_bytes`.
For both kinds together, SIZE gives every row's `result.size_bytes`, and ON DISK gives `—` for Bucket rows.

| Inventory result | Cell |
|---|---|
| Size known, coverage `truncated` without `result.unread_entries_only` | Prefix the figure with [the lower-bound mark `≥`](../output-human.md#lower-bounds). |
| Size null, whatever the coverage, or no result | Print `—` alone. |

In TSV, `result.size_bytes` gives the size.

## The PREFIX column

For a listing of one prefix, print the folder or key prefix as a path inside the storage.
Leave the cell empty for a listing of the whole storage.

## The FILES column

Print `≥` before the count when `result.coverage` is `truncated` without `result.unread_entries_only`; with that member print it bare.
Without a result, use [the missing figure `—`](../output-coverage.md#figures-nothing-measured).

## The LOCATION column

A read-only server sends `location` null ([`Server`](../../api/schemas/Server.md#a-read-only-server)).
In `wide`, leave the cell empty for a null `location`. In TSV, print [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The UNSIZED column

Without a result, or where `result.unsized_files` is null, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The UNMEASURED column

Without a result, use [the TSV null value `\N`](../output-columns.md#encode-a-tsv-value).

## The ENDED column

Show the end time as an age. Leave the cell empty while the listing is active.
