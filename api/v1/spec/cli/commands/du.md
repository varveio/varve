# varve du: rules

The command totals a folder or key prefix using the [CLI source selection rules](../the-inventory-first-and-live-by-name.md#choose-the-source).

## Select the read

Without `--live`, an unreadable inventory in use gives `INVENTORY_NOT_USABLE` with the steps of a read.

## Stop a live walk

When `du` selects a live read, `--max-duration` bounds the listing.
If the deadline stops the live listing, return the figures counted so far and exit 0.
For a deadline-stopped live listing in `table` or `wide`, mark lower bounds with `≥` and warn `the listing is not complete`.
Ctrl-C during a live read produces no rows and exits 130.

## Count an empty folder

For an empty folder in the answering listing, the folder table prints one row with 0 files.
A Filesystem folder still counts its own blocks. An empty Bucket has `0 B`.

See [Du table columns and grouping](du-columns.md) for individual fields.

## Filter the files

`--tag KEY=VALUE` and `--query QUERY` count only the files that meet a query, sent as `getUsage`'s `query` ([its rules](../../api/schemas/UsageQueryParam.md)).
Every row and total is of those files alone.
`--tag` writes the term `KEY:"VALUE"`, the values given for one key in one term, before the text of `--query`, as `find` does.
A key the record does not read, an empty value or a query the server would refuse is refused before any request, at its place in the text.
With an unrecorded Bucket URI, either flag is refused: `getPublicBucketUsage` takes no query.

## Refresh before reading

`--refresh` refreshes the target and reads from the updated
inventory in use. See [Refresh before an inventory read](../one-command-one-operation.md#refresh-before-an-inventory-read).

At the root, offer `varve inventory create STORAGE`. With
`--live`, `--max-duration`, no inventory in use, an inventory that is not `refreshable`
or a refresh that leaves something out or cannot update the inventory,
refuse and offer the same read with `--live` where that read is supported.
With live listing off, offer `varve storage edit STORAGE --live-listing`.
For a disk on another machine, direct the live read to that machine.

## Read an imported prefix

Without `--live`, the position of TARGET determines coverage when the selected inventory is an imported listing of one prefix. See [`commitInventory`, *What is read while it is in use*](../../api/commitInventory-prefix.md#what-is-read-while-it-is-in-use).

A TARGET at or under its prefix is added up as from any inventory.

For a TARGET above the prefix, the root included, the answer has `coverage` `truncated` without `unread_entries_only`.
Its row prints the listing's figures as lower bounds. With `--depth` above 0, so does the row of the one child that leads to the prefix.
In those rows, show a count above 0 and a size above 0 as lower bounds, for example `≥1` and `≥12 B`.
In those rows, a null `file_count` prints `—` in FILES as a null size does in SIZE, never `0` or `≥0`.
In those rows, a size to which the listing adds nothing above 0 is null too.
With `--depth 0` there is the one row of TARGET.
Print the warning `the listing is not complete` for a TARGET above the prefix.

Any TARGET neither above nor at or under the imported prefix fails with `INVENTORY_NOT_USABLE` with the reason `outside_prefix`, exit 1, with nothing on standard output ([`errors`](../../../cli/errors/INVENTORY_NOT_USABLE.yaml)).
For an `outside_prefix` refusal on a Filesystem of the server's machine with live listing enabled, offer the same command with `--live` in the error text.
For `outside_prefix`, print no row and do not report `no such path in this inventory`.

## The note of `kind`

The answer's `kind` identifies TARGET itself. Decide whether to add it up before choosing a view.

A TARGET whose `kind` is `file` or `object` is not added up. The exit code is 1 and no row is printed.
On standard error, report `error: slug:path is a file (SIZE), not a folder`.
SIZE is `entry.size_bytes` as a size or `—` when null. For a Filesystem, use `entry.allocated_bytes` with ` on disk` after it (`4.0 KiB on disk`, `— on disk`).
Give the step `to see it in its folder: varve ls ` and the folder above it as a TARGET.
Remove the last path component. For a one-component path, use `slug:` alone.
For a `symlink` the sentence is `slug:path is a symbolic link, and Varve does not follow links`, and for `other` it is `slug:path is not a folder`, each with the same step.
A `file` or `object` has the same kind whatever the coverage: the listing has the entry itself.

A TARGET whose `issue` is `nested_mount`, a folder on another disk, is not added up either: exit 1, with the sentence and step of [*Other disks*](../output-coverage.md#other-disks).

When `kind` is null and `coverage` is `full`, exit 1 with no row.

| Missing TARGET in a full answer | Error text |
|---|---|
| Inventory answer | `error: no such path in this inventory: slug:path` |
| Live answer of a Filesystem | `error: no such path on disk: slug:path` |
| Live answer of a Bucket | `error: no such path in this Bucket: slug:path` |

For a missing TARGET in a full answer, give the step `to see what is there: varve ls ` and the folder above.
With `--live`, that step has `--live`. With `--anonymous`, it has `--anonymous` and the `--s3-region` given.
A live read takes a Bucket path [as typed](../targets-forms.md#a-bucket-path-without-its-final-slash).
Where such a path has no final slash, first give [its step](../targets-forms.md#a-bucket-path-without-its-final-slash).
For a key prefix of a Bucket, the parent prefix ends before the last component (`plain:` for `plain:nothing/`).
The missing-path rule holds for a Bucket as for a Filesystem. A key prefix that no key begins with is a path the inventory does not have.

In these refusal cases the operation answered. Its output depends on the format.

| Format for an answered target refusal above | Output |
|---|---|
| `table` or `wide` | For a missing path on a live Filesystem, leave standard output empty. For other refusals above, print the source line alone. |
| `tsv` | Print its header row and no row. |
| `-o json` | Print the answer whole, with standard error empty. Its `kind`, `entry` and `coverage` describe the failure. See [*A failure in JSON*](../output-formats.md#a-failure-in-json). |

When `kind` is null and the `coverage` is `truncated`, the listing cannot tell a path that is not there from one it left out.
The exit code is 0. Print the row as every row of such an answer is printed, subject to [the class view](#group-by-storage-class).
Print one warning more than such an answer has.

Without `unread_entries_only` the row is `≥0` and `≥0 B`, and that warning comes after the warning `the listing is not complete`.
With `unread_entries_only` the row is `0` and `0 B`, bare.
Print the [unread-entries note](../output-coverage.md#unread-entries) in place of the warning `the listing is not complete` in that case.
In every case of a missing path in an incomplete inventory, with `unread_entries_only` and without it, print the path warning:
`warning: slug:path is not in this inventory, which is incomplete: it may be missing, or in what the listing left out`.

## Two forms

On a terminal, with `table` or `wide` and none of `--depth`, `--by` and `--sort` given, `du` draws the adaptive view for a folder or prefix.
For a request that may draw the view, `du` sends `view=largest` with `depth=0` and draws from that answer.
`getUsage` returns the largest items. Varve draws the adaptive view from that list and uses the fixed table when the list is empty.
Where `getUsage` refuses that request with `USAGE_READ_LIMIT` and the reason `detail_not_stored`, `du` asks again with `depth=1` and no view, prints the fixed table of that answer, and then the note `note: the largest items under TARGET need each file, and it holds more than N; these are its folders`, TARGET the path the answer names and N `details.limit_files`.
With the reason `many_folders` it does the same, and the note is `note: the largest items under TARGET need more folders than a read holds, N; these are its folders`, N `details.limit_folders`.
Where the server answers no largest view, as a read-only server does (`INVALID_REQUEST` with `details.field` `view`), it does the same, and the note is `note: this server does not give the largest items under TARGET; these are its folders`.
Where the request at depth 1 is refused, `du` prints that refusal.

The adaptive view shows the largest items by space on disk on a machine's Filesystem and by size on any other storage ([`getUsage`](../../api/getUsage.md), `largest`), each under its parent.
Each row shows its size and share of TARGET with a bar where known, its cost where priced, and a mark on a registered path.
The asterisk is reserved for an assumed cost ([cost rendering](../output-cost.md#cost-rendering)).
On a machine's Filesystem the size and share use space on disk.
A fold names the remaining entries and leaves empty each size, file count or share that cannot be computed from the listing.
An unknown share has no bar.

Every other output has the form requested. What a pipe or a file receives never depends on a terminal.

| Requested output outside the adaptive view, subject to the [target](#the-note-of-kind) and [class rules](#group-by-storage-class) | Form |
|---|---|
| Folder rows | One row for each folder, the fixed table of [`columns`](../../../cli/commands/du.yaml). |
| `--by class` | One row for each class. |
| `-o tsv` | Folder or class rows, as requested. |
| `-o json` | The answer of `getUsage` whole. |

A build without that view prints the rows on a terminal too: one level by default, and --depth N for the folders farther down.

## Date the displayed rows

With `table` and `wide`, begin standard output with the [source line](../output-terminal.md#source-lines) for the answer's `inventory_id` and `observed_at`.
For an inventory answer, use `Inventory as of ` and the answer’s `observed_at` as a time followed by its age.
It comes before the header row of the fixed table, the table of `--by class` and the adaptive view alike.
When a displayed inventory row dates from a newer read, the inventory line ends ` (some rows are newer)`.
A folder, prefix or object row takes the date of its oldest read.
A fold or class row dates from the listing.

## Print the fixed folder table

The first row is TARGET itself. Use the answer's `subtree` and `estimated_storage_cost` for everything at or under it.
Files directly inside it count toward that total and have no row of their own.
Then print one row for each of `children`, in the order of the answer.
After each row, print the rows of its own `children`. This puts a folder before everything under it.
In PATH, each row under TARGET gives its path relative to TARGET.
In tsv and JSON use the whole `path`. With `-o wide`, TYPE AS gives the form to type for a path that needs it.
A folder on another disk has `(on another disk)` after its path and `—` in FILES and ON DISK ([other disks](../output-coverage.md#other-disks)).

`--depth 0` prints the first row alone.
`--sort` orders the rows under each folder and never moves the first row.
Without it, the order is the answer's own, by the displayed figure, as `--sort size` orders in every format: ON DISK for a machine's Filesystem and SIZE for any other storage.
`--sort on_disk` is space on disk alone: a Bucket's rows have none and keep the order of `name`.
In tsv the columns are the wire fields, unchanged.
In tsv and JSON nothing is rounded. `monthly_usd` is the six-place string.

## Group by storage class

With `--by class` the rows are the answer's `classes`, one for each storage class the objects at or under TARGET have, in the order of the answer.
There is no row for TARGET or for a folder: the rows add up to TARGET.
The [target rules above](#the-note-of-kind) apply with `--by class` as without it.
A file or a path missing from a complete inventory still fails, and no row of a class is printed.

For a TARGET absent from an incomplete inventory (`kind` is null and `coverage` is `truncated`), print no class row. The exit code is 0.
Print the two warnings of the target rule. With `unread_entries_only`, the [unread-entries note](../output-coverage.md#unread-entries) replaces the first, `the listing is not complete`.
Print the second warning, that the path is not in the inventory, all the same.

A Filesystem has no storage class. With class grouping, a Filesystem answer with `kind` equal to `directory` has no row, and the exit code is 0.

| Format for class grouping of a folder present in a Filesystem listing | Output |
|---|---|
| `table` or `wide` | Standard output is the source line alone. Print the note `SLUG is a Filesystem: its files have no storage class` for such a folder and for no other TARGET. |
| `tsv` or `json` | There is no source line. Apply the usual [TSV](../output-columns.md#tsv) and [JSON](../output-formats.md#json-is-the-wire-shape) rules to the answer of `getUsage` with an empty `classes`. |

## Print figures from an incomplete listing

When the answer's `coverage` is `truncated` without `unread_entries_only`, every count, every known size and every amount is a lower bound and has `≥` before it.
Print the warning `the listing is not complete`, as `ls` prints it.
With `unread_entries_only` and truncated coverage, print those figures bare. An amount keeps the marks of its pricing. Print the [unread-entries note](../output-coverage.md#unread-entries) in place of the warning.

## Report what a printed size leaves out

With `table` and `wide`, print a size that leaves something out as the answer has it, with no mark for what it leaves out.
See [`Measure`, *A sum of what is known*](../../api/schemas/Measure.md).
One note on standard error covers every row, from the answer's `subtree`, which holds them all.

| Storage, format and omission count in the subtree | Wording of that one note |
|---|---|
| Machine's Filesystem, table or wide, `unmeasured_entries` is N above 0 | `note: N entries under slug:path have no recorded space on disk and are not in ON DISK`. For one, use `1 entry`, `has` and `is`. |
| Any other storage, table or wide, `unsized_files` is N above 0 | `note: N files under slug:path have no recorded length and are not in SIZE`. For one, use `1 file`, `has` and `is`. |
| Machine's Filesystem, `wide`, `unsized_files` is M above 0 | When the first row's note is printed, append to it a comma and `and M files have no recorded length and are not in SIZE`. Otherwise, use the second row's note alone, with M. |

`tsv` and JSON print no such note.

## Report folder markers counted as files

FILES counts every object of a Bucket, a folder marker among them ([`folder_markers`](../../../openapi/components/schemas/PathUsageFields.yaml)).
With `table` and `wide`, when the answer's `folder_markers` is N above 0, print the note `note: N folder markers under slug:path are counted in FILES`.
For one, use `1 folder marker` and `is`. One note covers every row, the adaptive view's and the class rows included.
`tsv` and JSON print no such note.

## Report folders left out

An answer from stored totals lists 256 child folders at most ([`children_left_out`](../../../openapi/components/schemas/PathUsage.yaml)).
With `table` and `wide`, when it leaves N out that hold F files of size S, print the note `note: N more folders hold F files, S`.
For one folder, use `1 more folder holds`; for one file, `1 file`.
When the answer's `coverage` is `truncated` for another reason than unread entries alone, write `at least F`.
JSON gives `children_left_out`.

With `-o tsv`, which a script reads, `du` asks `getUsage` with `all_children=true`, so that the answer lists every child folder wherever a read can.
Where it still leaves N out, print the rows it lists, then exit 1 with `error: TARGET has N more folders that this answer does not list: its stored totals name the largest`, as a TSV walk whose page fails ends ([*Rows as they arrive*](../output-formats.md#rows-as-they-arrive)), and the step `to list every folder by name: varve ls --all -o tsv TARGET`.

## Report a path counted whole

When the answer has [`totals_only`](../../../openapi/components/schemas/PathUsage.yaml), print with `table` and `wide` the note `note: slug:path is counted whole, from the stored totals of the registered path above it: its folders and the files directly in it are not listed`, with the step `to list them: varve inventory analyze slug` where `coverage` is `full`, as an analysis registers every folder that large, and `to list them: varve register slug:path` where it is not, as an analysis of a truncated inventory registers no folder by its objects; no step on a read-only server.
`tsv` and JSON print no such note.

## Report unpriced Bucket objects

For a Bucket, use the cost of TARGET, the answer's own `estimated_storage_cost`. Use the table below when its `unpriced_objects` is above 0.

| Bucket cost for TARGET with unpriced objects | Note |
|---|---|
| Default note for unpriced objects | `N file(s), SIZE under slug:path have no price and are not in COST/MO`. For SIZE use `unpriced_bytes` as a size. With `table`, when printing the fixed table, give the step `to see them by row: -o wide`. |
| Nothing could be priced (`monthly_usd` is null and there is no COST/MO column) | Use this note instead. When `pricing` is null, print `nothing under slug:path could be priced: SLUG has no list price`, and otherwise `nothing under slug:path could be priced`. |

The browser's overview page, which reads `getUsage` too ([*One command, one operation*](../one-command-one-operation.md)), says the same of the path it shows when that cost has `unpriced_objects` above 0 and a null `monthly_usd`, in the words of this note written as a sentence and with `here` in place of `under slug:path`, which is its only difference, the page not naming the path in it: `Nothing here could be priced: SLUG has no list price.` when `pricing` is null, and otherwise `Nothing here could be priced.`.
Neither is printed for a Filesystem, which has no cost to miss.
The [note of the estimate](../output-cost.md#cost-rendering) is printed whenever the column is, and the note of the mark after it whenever a cell has one.

## Report newer stored observations

With `table` and `wide`, consider registered paths in the scope of an answer read from the inventory in use.
Count paths whose stored observation is newer than that inventory, by [`current_through`](../../api/schemas/InventoryResult.md#current_through).
Exclude a path if that observation names the inventory (`Observation.inventory_id`).
Leave out a path that carries a tag of its own (`Path.tags`) whose key starts with `varve.`, a key only Varve writes ([*Varve's own paths*](../../api/wire-rules.md#varves-own-paths)).
A path below one of them that carries no such tag of its own counts, though it inherits one.
When the count is positive, print one note after the table and after every other note.

| Count of qualifying registered paths for this inventory note | Note |
|---|---|
| One | `note: 1 registered path here was measured after this inventory (P1); it does not have its newer figure` |
| More than one | `note: N registered paths here were measured after this inventory (P1, P2, P3, …); it does not have their newer figures` |

N is the count. Name at most three paths, in path order.
Print paths relative to the asked folder when they are under it and as a TARGET otherwise. Append `…` when more than three paths qualify.
Give these steps with the note, in order:

1. `for the newer figure: varve show TARGET`, where TARGET is the first path.
2. `to list SLUG again: varve inventory create SLUG`.

`tsv` and JSON print no such note.

## Command name and depth flag

`du` is the word Unix has for what it does. The command changes nothing in the record or in a storage.
It falls outside the [words kept for commands that change what a storage holds](../words-and-letters-kept-for-later.md) (`reserved`).
`-d` is `--depth` here, as in that `du`. Commands that take `-d` for `--description` have no `--depth`.

## The PATH column

The [fixed folder table](#print-the-fixed-folder-table) shows relative child paths such as `2026/` and `a/sub`.
TSV gives the storage ID and the whole path in separate columns.

When a child's `path` is null because its bytes are invalid UTF-8 ([`UsageAddress`](../../../openapi/components/schemas/UsageAddress.yaml)), use these forms.

| Format for a child with an invalid UTF-8 path | Value |
|---|---|
| Table or wide | Show the bytes with U+FFFD for each byte that cannot represent text. This display cannot be typed back as the path. |
| TSV | Print `\N` for the path. |
| `-o json` | Keep the original bytes in `raw_key`. |
