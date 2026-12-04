# Summary machine output and notes

Summary offers two machine formats. In the table report, notes explain missing measurements and newer observations.

## Read the JSON answer

`-o json` prints the answer of `getFilePatterns` whole ([*JSON is the wire shape*](../output-formats.md#json-is-the-wire-shape)).
It includes `rows` when `abstained` is true.
It includes every field of every row with its whole profile, with `--fields` and without it.
Its templates keep their numbered placeholders, `{1}` and `{2}`.
The report works out what to print in braces from the fields.

## Read TSV rows

`-o tsv` prints a header row of the names `template`, `file_count`, `size_bytes`, `example`, `unsized_files` and `allocated_bytes`, in that order ([*TSV*](../output-columns.md#tsv)).
`--no-header` leaves that header row out.

When `abstained` is false, print one row for each of the answer's `rows`, a row of a group among them as any other.
When it is true, print no data rows.

## Print the report at full width

`summary` has no `wide`, and so does not take `--no-truncate`.
`--all` prints the report with no line cut.

## Report missing sizes

With `table`, a size that leaves something out prints as the answer has it, with no mark for what it leaves out. See *A sum of what is known* in [`Measure`](../../api/schemas/Measure.md).

When the applicable count in the answer's `subtree` is above 0, print one note on standard error for the whole table report.

| Storage and subtree count N above 0 | Note | Wording for one |
|---|---|---|
| Bucket, `unsized_files` | `note: N files under slug:path have no recorded length and are not in the sizes` | `1 file`, `has` and `is` |
| Filesystem, `unmeasured_entries` | `note: N entries under slug:path have no recorded space on disk and are not in the sizes` | `1 entry` |

`tsv` and JSON print no such note.

## Report newer path measurements

For a `table` report from the inventory in use, count registered paths at or under TARGET whose stored observation meets both conditions for the note.
The observation is newer than the answer's `observed_at`.
It does not name the inventory in use (`Observation.inventory_id`).

When such paths exist, the note of `du` (`note: N registered paths here were measured after this inventory (…)` with its two steps) follows on standard error.
`tsv` and JSON print no such note.

## The ALLOCATED column

The [last TSV column](#read-tsv-rows) gives `matched.allocated_bytes` for a Filesystem. A Bucket gives the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The TARGET argument

Send TARGET's storage and `path`.
