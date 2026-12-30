# Patterns machine output and notes

`patterns` offers two machine formats. In the table report, notes explain missing measurements and newer observations.

## Read the JSON answer

`-o json` prints the answer of `getPathPatterns` whole ([*JSON is the wire shape*](../output-formats.md#json-is-the-wire-shape)).
A Filesystem TARGET that is no folder is refused instead, with nothing on standard output and the failure on standard error ([*Refuse a TARGET that is no folder*](patterns-inventory.md#refuse-a-target-that-is-no-folder)).
It includes `rows` when `abstained` is true.
It includes every field of every row with its field details, which `--values` shows in the table.
Its patterns keep their numbered placeholders, `{1}` and `{2}`.
The report works out what to print in braces from the fields.

## Read TSV rows

`-o tsv` prints a header row of the names `pattern`, `display_pattern`, `file_count`, `size_bytes`, `example`, `unsized_files`, `allocated_bytes`, `abstained` and `coverage`, in that order ([*TSV*](../output-columns.md#tsv)).
`--no-header` leaves that header row out.

Print one row for each of the answer's `rows`, whatever `abstained` is, a row of a group among them as any other.
`pattern` is the row's `pattern`, with its numbered placeholders.
Both patterns write the names' own braces and backslashes with [escapes](../../api/schemas/PathPatterns.md#escaped-names); `example` is a file's own name.
`display_pattern` is the same pattern [as the table displays it](patterns-rows.md#display-a-field-in-a-pattern) at full width.
`abstained` and `coverage` are the answer's, the same on every row.
A TARGET with no pattern prints no data row.
For an `estimate`, whose `abstained` is null, print `\N` in every column but `pattern`, `display_pattern`, `example` and `coverage`.

## Print an estimate

For an answer with an `estimate`, the table report prints no figure of a row.
The source line and the notes of this page and of an incomplete listing apply to it as to any answer.
Print a line with the target, `subtree.file_count` files and `subtree.size_bytes` as a size, each after `at least ` when the answer is a lower bound (*Print figures for a truncated listing* in [patterns-inventory.md](patterns-inventory.md)), and the names sampled, `largest_file_count` and `uniform_sample_size` added up, saying that no file of a pattern was counted.
Then a `FILES` and `PATTERN` header and, for each row, its `estimated_file_share` as `~N%`, a whole percent, or `<1%` below one half percent, and its `pattern` as the answer has it, a path as [output names](../output-names.md) print one.
Then `Together about N% of the files`, from `covered_file_share`, or `Together under 1% of the files` below one half percent, and that whether these patterns describe the target is not decided, as no share of the bytes is estimated.
Then, except on a read-only server and for a public Bucket, the step `To count them exactly: varve inventory analyze STORAGE --pattern-counts fresh`, STORAGE the storage's slug, with the connection flags the command was given.

## Print the report at full width

`patterns` has no `wide`, and so does not take `--no-truncate`.
`--full` prints the report with no line cut.
`--no-header` leaves out its column heads, as it does without `--full`.

## Report missing sizes

With `table`, a size that leaves something out prints as the answer has it, with no mark for what it leaves out. See *A sum of what is known* in [`Measure`](../../api/schemas/Measure.md).

When the applicable count in the answer's `subtree` is above 0, print one note on standard error for the whole table report.

| Storage and subtree count N above 0 | Note | Wording for one |
|---|---|---|
| Bucket, `unsized_files` | `note: N files under slug:path have no recorded length and are not in the sizes` | `1 file`, `has` and `is` |
| Filesystem, `unmeasured_entries` | `note: N entries under slug:path have no recorded space on disk and are not in the sizes` | `1 entry` |

`tsv` and JSON print no such note.

## Report patterns of another release

When a `table` answer has `outdated_algorithm`, print `note: another release of Varve found these patterns; this one may find others` on standard error, with the step `to find them again: varve inventory analyze STORAGE --pattern-counts fresh`, STORAGE the storage's slug.
A read-only server gets no step.
The table prints the patterns with their exact files and sizes, and none of the gaps and combinations of that release, which the answer leaves out.
Its last line says so: `Gaps and combinations are left out: this answer was made by an older version of the pattern finder (sample-frozen-19, this one is sample-frozen-22).`
`tsv` and JSON print no such note.

## Report newer path measurements

For a `table` report from the inventory in use, count registered paths at or under TARGET whose stored observation meets both conditions for the note.
The observation's `current_through` is after the answer's.
It does not name the inventory in use (`Observation.inventory_id`).
Leave out a path that carries a tag of its own (`Path.tags`) whose key starts with `varve.`, a key only Varve writes ([*Varve's own paths*](../../api/wire-rules.md#varves-own-paths)).
A path below one of them that carries no such tag of its own counts, though it inherits one.

When such paths exist, the note of `du` (`note: N registered paths here were measured after this inventory (…)` with its two steps) follows on standard error.
`tsv` and JSON print no such note.

## The ALLOCATED column

The [last TSV column](#read-tsv-rows) gives `matched.allocated_bytes` for a Filesystem. A Bucket gives the [TSV null `\N`](../output-columns.md#encode-a-tsv-value).

## The TARGET argument

Send TARGET's storage and `path`.
