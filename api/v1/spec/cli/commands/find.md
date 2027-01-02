# varve find: rules

With --group-by, find asks only for groups. The JSON answer has an empty `items` list.

See [Find sorting and result columns](find-columns.md) for individual fields.

## Identify the basis of grouped totals

A group with a `basis` of `subtree` gives overlapping registered-path totals.
A `mixed` group includes both those totals and the exclusive totals of storage read from an inventory.

With `table` and `wide`, print a basis line for each subtree or mixed key with at least one printed value.
Print `KEY: overlapping registered-path totals; exclusive totals come only from an inventory` once for the key, above the header row, in the order of `group_by`.
Print no such line for a key with no value to print, so that an answer with no value keeps standard output empty ([below](#print-an-empty-result)).
With `-o tsv` and `-o json`, omit the line. The answer carries the `basis`.

A group whose `overlaps` is true gets the note `the values of KEY overlap: a file may be counted under two of them`.
When the `basis` of any group is `mixed`, print this note once, after the notes of every key:
`for storage without an inventory in use, group totals use the last path observations`.

## Count paths and measurements in a group

With --group-by, count a never-refreshed path in a storage on the `subtree` rule in PATHS. It adds nothing to FILES or SIZE (see [`PathGroup`](../../api/schemas/PathGroup.md)).

On the `partition` rule, unless the inventory in use has no figure for the path, add what it lists even when the path has no stored observation.
When the inventory lists nothing for it, the path adds a real 0 unless the inventory has no figure for it ([`PathGroup`](../../api/schemas/PathGroup.md)).

| Grouped path for which the partition inventory has no figure | Contribution to its value |
|---|---|
| The path was measured after the inventory. | It adds nothing and counts in `truncated_count`. Its value prints `—` when no other path adds and `≥` before its figures when one does. |
| The path was registered, or relinked, after the inventory, was never refreshed, and the inventory lists nothing for it. | It adds nothing and counts in `unobserved_count`, with the [never-refreshed note](#report-never-refreshed-paths-in-a-group). |
| No inventory analysis stored the storage's figures for the inventory in use and the paths registered now. | No path of the storage adds; each counts in `without_stored_totals_count`, with the [note](#report-never-refreshed-paths-in-a-group). |
| The path's registration could not store its totals ([`analyzeInventory`](../../api/analyzeInventory.md#when-stored-totals-are-cleared)). | It adds nothing; its files count under the nearest registered path above it that has figures. Where that path adds in the answer, it counts in `totals_in_ancestor_count`, and otherwise in `without_stored_totals_count`, each with its [note](#report-never-refreshed-paths-in-a-group). A relink leaves its targets so. |

A grouped value to which no path adds a measurement [has no figure](../output-coverage.md#figures-nothing-measured).
One example is a value whose only path is in a subtree storage and was registered with `--no-refresh`.

| Format when no path adds a measurement to the grouped value | Missing figures |
|---|---|
| Table or wide | Where printed, FILES, SIZE and COST/MO show `—`, never 0, `0 B` or `$0`. |
| `wide` | ALLOCATED and MODIFIED also print the dash. |
| `-o json` | `file_count`, `size_bytes` and `estimated_storage_cost` are null. |
| `tsv` | The columns for file count, size and estimated cost contain `\N`. |

A value whose paths were measured and hold nothing prints its real 0 and `0 B`.

## Report never-refreshed paths in a group

For each key, sum `unobserved_count`, `without_stored_totals_count` and `totals_in_ancestor_count` over the values printed. With `table` and `wide`, print one note on standard error for each of the three with a positive sum, in that order.
They distinguish a missing measurement from a measured value that holds nothing, and say where the files of such paths are.
Print them after the overlap note and before the `mixed` basis note.
The notes give no step: the answer does not say which command would give such a path figures.
The notes of `without_stored_totals_count` and `totals_in_ancestor_count` end by saying where figures come from, on every server.
`find` asks nothing more to write them.

| Sum | Note, for N paths | For one path |
|---|---|---|
| `unobserved_count` | `note: KEY: N paths were never refreshed and are not in FILES or SIZE` | `1 path was never refreshed and is not` |
| `unobserved_count`, in place of the note above where every storage of the group is a Bucket on the `partition` rule | `note: KEY: N paths were registered after the inventory in use, which lists nothing there, and are not in FILES or SIZE` | `1 path was registered after the inventory in use, which lists nothing there, and is not` |
| `without_stored_totals_count` | `note: KEY: N paths have no stored totals yet and are not in FILES or SIZE; an inventory analysis stores them (varve inventory analyze --help)` | `1 path has no stored totals yet and is not` |
| `totals_in_ancestor_count` | `note: KEY: N paths have no stored totals of their own yet; their files are in FILES and SIZE under the registered paths above them; an inventory analysis stores them (varve inventory analyze --help)` | `1 path has no stored totals of its own yet; its files are in FILES and SIZE under the registered path above it` |

Write N as a count.

In wide output, UNREFRESHED gives the count for each value.
With `tsv` and JSON, omit the note. The answer carries `unobserved_count`.

## Report what grouped costs leave out

With --group-by, print no cost note when the COST/MO column is absent.
When no value of the key has an amount, `table` prints KEY, VALUE, PATHS, FILES and SIZE and nothing about a cost.

When grouped output prints COST/MO, give the following notes in this order.

1. For the [estimate note](../output-cost.md#cost-rendering), use the oldest `rates_as_of` among the `pricing` of the group's `storages` for DATE.
2. With `table` and `wide`, when a row's cost has a `price_basis` of `assumed`, print the [grouped mark note](../output-cost.md#cost-rendering) once, before the row notes.
3. With `table`, print a note for each row with an amount and `unpriced_objects` above 0. Follow row order:
   `note: KEY=VALUE: N file(s), SIZE have no price and are not in COST/MO`.
4. With `table` and `wide`, when a row has `cost_unknown_count` above 0, print one further note, once:
   `note: COST/MO leaves out the paths that have no known cost: those of a Filesystem, of a Bucket with no inventory in use, and those for which the inventory in use has no figure`.

In the per-row note, KEY and VALUE come from the row. Use `—` for paths with no value.
N is the row's `unpriced_objects`. Format its `unpriced_bytes` as a size for SIZE, using `—` when null.
The `wide` format puts this information in UNPRICED and prints no such note.

In `-o wide`, UNCOSTED counts the paths whose cost is unknown for each value.
UNPRICED shows files and bytes only where the value's `estimated_storage_cost` is not null and its `unpriced_objects` is above 0.
Leave UNPRICED empty for a value with no cost, such as one whose paths are all of a Filesystem, whatever files they hold.

## Report a cut list of group values

With --group-by, report a key with more values than were printed, as for a list cut by `--limit`.
With `table` and `wide`, print one note for each such key on standard error, in key order.
The `tsv` format keeps the note as for a [cut list](../output-terminal.md#notes-and-warnings).
A key whose values were all printed has no such note.

In `note: M of N values of KEY shown; --group-limit N for every value`, M counts the values printed for the key and N is its `total_values`.
Write M and the first N as counts. Write the N after the flag in digits alone so the words can be typed.
For example: `note: 2 of 5 values of owner shown; --group-limit 5 for every value`.
When N exceeds 1,000, the most `--group-limit` takes, the note ends at `shown`.

## Report grouped paths measured after an inventory

With --group-by in `table` or `wide`, consider the `storages` of groups with a printed value.
Select those read from the inventory in use: their `basis` is `partition`.
Count matching paths whose stored observation is newer than that inventory, by [`current_through`](../../api/schemas/InventoryResult.md#current_through), and does not name that inventory (`Observation.inventory_id`).
Leave out a path that carries a tag of its own (`Path.tags`) whose key starts with `varve.`, a key only Varve writes ([*Varve's own paths*](../../api/wire-rules.md#varves-own-paths)).
Where the query reaches the paths below them (a storage or path TARGET, or --include-varve), a path that carries no such tag of its own counts, though it inherits one.

Print one note for each storage with such paths, in storage ID order, after the table and after every other note.
Print `note: N registered paths here were measured after this inventory (P1, P2, P3, …); it does not have their newer figures`, with N as a count.
For one path, print `note: 1 registered path here was measured after this inventory (P1); it does not have its newer figure`.

Name at most three paths in path order. Print them relative to the asked folder when under it, and as a TARGET otherwise.
Append `…` when there are more. Give the steps `for the newer figure: varve show TARGET` (TARGET the first path) and `to list SLUG again: varve inventory create SLUG`.
With `tsv` and JSON, omit this note.

## Count the values of an attribute

`--facet @KEY` counts the matching paths by the values of the attribute KEY, in place of listing them.
The `@` is required, as in `--query`, `--sort` and every place that names an attribute. KEY alone is a tag there, and `--group-by KEY` counts a tag's values.

A `--facet` without `@` or without a key is a mistake of the command line: `--facet needs @KEY, got "WORD"`. It is found before any request is sent.
When WORD is a key, two steps come before the one that names the help:

| Step | Text |
|---|---|
| `to count the values of an attribute` | `--facet @WORD` |
| `to count the values of a tag` | `varve find TARGET FLAGS --group-by WORD`, which counts the same paths, as [below](#print-an-empty-result). For a TARGET printed with `[redacted]`, [no command](../errors.md#command-steps) |

## Print an empty result

No row is exit 0, in every format.

| Format for an answer with no row | Output |
|---|---|
| `table` or `wide` | Leave standard output empty. Print `no registered paths match` on standard error. |
| `tsv` | Print the header row alone, without the note. |
| JSON | Print the whole answer, without the note. |

The human-readable note distinguishes an empty result from a command that printed nothing, as `paths` does for a folder with no registered path.
In table and wide output, `search` with no row and `--group-by` with no value to print give the same note.

With `--facet @KEY`, paths can match while none has the attribute KEY. In table and wide output, print one note for each such key:

| KEY | Note |
|---|---|
| A tag key of a matching path | `no matching path has the attribute "KEY", which is a tag key`, with the step `to count its values: varve find TARGET FLAGS --group-by KEY` |
| Any other key | `no matching path has the attribute "KEY"` |

The step counts the same paths.
It has the TARGET of the command, `--in` for `search`, and each flag that says which paths match.
The words of a `search` are in its `--query`.

## Report hidden automatic registrations

Find, search and paths list no automatic registration unless --include-automatic is given or the query reads `registration_method` or `automatic`, whatever TARGET names ([`PathFilter`](../../api/schemas/PathFilter.md)).
With `table` and `wide`, when the answer's `omitted_automatic_count` N is above 0, print one note on standard error, after every other note, rows or none, grouped or not:
`note: N automatic registrations are hidden; --include-automatic lists them`.
For one, print `note: 1 automatic registration is hidden; --include-automatic lists it`.
With `tsv` and JSON, omit the note. The answer carries `omitted_automatic_count`.

## Match a measured size

Compare a size bound with the figure the refresh measured, whatever the coverage (the `size` and `file_size` fields of [`PathFilter.query`](../../api/schemas/PathFilter.md#query)).
A size flag writes its bound and nothing else, with no `refresh:` term.
For a path measured in part, match the figure so far. The row of any path measured in part shows that its figure is a [lower bound](../output-human.md#lower-bounds).

Suppose `varve refresh TARGET --max-entries 5` left a folder at `≥28 B`.

| Query for the folder the example refresh left at ≥28 B | Result |
|---|---|
| `varve find TARGET --min-file-size 28` | Finds it. |
| `varve find TARGET --max-file-size 100` | Finds it. |
| `varve find TARGET --min-file-size 29` | Does not find it. |

`--refresh-status` filters beside a size flag as it does alone.
`varve find TARGET --min-file-size 28 --refresh-status full` does not find that folder.
With the same bound and `--refresh-status truncated`, find returns the folder.

## Choose the size to filter or sort by

`--min-size`, `--max-size` and `--sort size` use the figure the row shows (the field `size` of [`PathFilter.query`](../../api/schemas/PathFilter.md#query) and [`PathSort`](../../api/schemas/PathSort.md)).
For a path of a machine's Filesystem that figure is space on disk. For a path of any other storage it is size.

`--sort on_disk` is the space on disk alone, so a Bucket's paths, which have none, come last.
`--min-file-size`, `--max-file-size` and `--sort file_size` use the length (`file_size`) on every storage.

`varve find --min-size 1GiB --sort size` prints the paths that take at least 1 GiB on disk and the objects and key prefixes of at least 1 GiB.
It prints the smallest first.

A path of a machine's Filesystem whose space on disk is not known is found by no size flag, and `--sort size` puts it last, either way round.

## Write the filter flags as a query

Each filter flag writes a term of [`PathFilter.query`](../../api/schemas/PathFilter.md#query), and the server reads the terms as it reads any query.
The terms go in the order of the flags, with a space between them; `--query` follows them, in parentheses when its top level is joined by `OR`.
Values are written in double quotes, so they are read to the letter.

| Flag | Term |
|---|---|
| `--tag KEY=VALUE` | `KEY:"VALUE"`, the values given for one key in one term, as `KEY:"V1","V2"` |
| `--direct-tag KEY=VALUE` | `direct:KEY:"VALUE"` |
| `--missing-tag KEY` | `-KEY:*` |
| `--refresh-status STATUS` | `refresh:STATUS`, several in one term, as `refresh:never,absent` |
| `--min-size SIZE`, `--max-size SIZE` | `size:>=BYTES`, `size:<=BYTES`, BYTES with its unit, as `1024B` |
| `--min-file-size SIZE`, `--max-file-size SIZE` | `file_size:>=BYTES`, `file_size:<=BYTES` |
| `--registered-since TIME`, `--registered-before TIME` | `registered:>=TIME`, `registered:<TIME`, TIME as an RFC 3339 instant, a date as the [start of its day](../../quantities.md#times), a minute as its start |
| `--refreshed-since TIME`, `--refreshed-before TIME` | `refreshed:>=TIME`, `refreshed:<TIME` |
| `--modified-since TIME`, `--modified-before TIME` | `modified:>=TIME`, `modified:<TIME` |
| `search` TERM | the TERM in double quotes, as free text, before the flags' terms |

A key that is a reserved word is quoted, as `"size":"big"`.
Before any text is written, a key of `--tag`, `--direct-tag` or `--missing-tag` the record does not read, an empty value and a status not one of the four are refused as usage errors.
`--query` is read alone first: a query that cannot be read is refused as the server refuses `filter.query`, with the position in the text typed.
A query that starts with `-` is read as the flag's value: `-q -area:work` and `-q=-area:work` both work.

`varve tag` sets a tag directly; `find --tag` matches wherever it applies; `find --direct-tag` matches only where it was set.

## The TARGET argument

| TARGET after resolution | Fields sent to the operation |
|---|---|
| Storage path, such as `work:atlas`, `ID:path`, or an `s3://`, `gs://`, `az://` or `vercel://` URI | Send `filter.storage_ids` with that one storage and `filter.under_path` with the path. |
| `machine:/path`, or a local path or `file://` URI that a path map entry fits or that is read without `--endpoint` | Send `filter.machine` with the machine ID and the absolute path. |
| `machine:` alone | Send the machine ID without a path. |
| Unmapped local path through a server | Send `filter.storage_ids` and `filter.under_path` only after [placement by the disk marker](../targets-scope.md#place-an-unmapped-local-path-through-a-server) succeeds. |

[Machine scope](../targets-scope.md#search-under-a-machine-path) governs searches across Filesystems, including an empty result with exit 0.
A local path on a record with no machine yet fails with `STORAGE_NOT_FOUND`. An unmapped local path through a server also fails this way if placement fails.

## The size column

For a file or object, take the figure from the entry. For other kinds, take it from the subtree.

| Format | Column selection |
|---|---|
| Table | Apply the [single-figure headings and mixed-storage note](../output-human.md#read-a-byte-figure). |
| Wide | Apply the [two-figure headings, order and mixed-storage rule](../output-human.md#read-both-byte-figures). |
| TSV | `size_bytes` always gives the size. |

## The grouped cost column

Omit a cost column with no amounts under the [cost column rule](../output-cost.md#include-the-cost-column).
When the column prints, show `—` only for a value with a null cost or null `monthly_usd`.

Apply the [grouped lower-bound rule](../output-cost.md#recognize-a-lower-bound) to `unpriced_objects`, `cost_unknown_count` and `truncated_count`.
For example, a value with both a priced Bucket path and a Filesystem path shows the Bucket's cost with `≥` before it.
A group's cells have no [`†` mark](../output-cost.md#mark-intelligent-tiering-priced-at-frequent-access) because groups have no classes.
