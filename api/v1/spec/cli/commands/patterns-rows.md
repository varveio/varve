# Pattern rows

A pattern describes the names it counted. Use it as a description, not as a glob to select with.

## Print pattern coverage

Start the patterns view with `G patterns hold N files (P) · SIZE (Q)`.
G counts every group in the answer, including those on the smaller-patterns line.
For one group, use `1 pattern holds`.
N and SIZE are the files and size of `covered`. P and Q are their shares of `subtree`.
Omit Q and its brackets when the size of `covered` is not known; when `subtree` has more unsized files than `covered`, print `(known bytes; N unsized files)` (using `1 unsized file` for one) in place of `(Q)`.
Append ` · from N sampled names`, using `sampled_file_count` for this N.
For example, `  9 patterns hold 6,624 files (99%) · 49.2 TiB (>99%) · from 6,659 sampled names`.

With `--full`, a zero byte total is shown as `0 B of 0 B` and an unknown share is named, and a report that prints a range explains it.
When the answer abstained, print `Patterns do not sum this prefix up.` after the line for what the patterns hold.

## Print the pattern rows

Then print the column heads. Start with two spaces and `FILES` right-aligned in 9 columns.
Follow with two spaces and `SIZE` right-aligned in 10 columns, then two spaces and `PATTERN`.
Where the answer has more than one group, `PATTERN` names their order: ` (largest first)`, or ` (most files first)` where `subtree.size_bytes` is null or 0.
`--no-header` leaves out the column heads, here and above the folders, and nothing else.

Print one line for each selected group, or for every group with `--full`.
Under the heads print two spaces, its files, two spaces, its size, two spaces and its displayed pattern.
For example, `     24,192     5.5 GiB  logs/{2024,2025,2026}/{01..12}/{01..28}/app-{00..23}.log.gz`.
A row that counts one file and has one example shows that path in place of a pattern. One name makes no pattern.

Start a suffix group's pattern with `per suffix: ` and the pattern its rows share.
Put the endings in braces where the endings stand, joined by `,` in row order (`per suffix: data/ERR{#}/{HG,NA}{#}.final{.cram,.cram.crai}`).
Each row has the counts its braces show.

Under the suffix group, indent 16 spaces. For each row print its ending, a space, its files, ` · ` and its size.
Join these entries with ` | ` (`                .cram 2,504 files · 37.6 TiB | .cram.crai 2,504 files · 3.2 GiB`).
If an ending does not fit, start a line for it after the same 16 spaces.
These lines come before those of `--values`.

## Print missing combinations

A pattern of two fields or more can look as if every value of one came with every value of the other.
Where the row's `combination_count` is less than its `possible_combination_count`, say so under the group: `1,203 of 1,240 possible combinations`, at the start of the `PATTERN` column.
Print it where at least half of the possible combinations are there, or where the pattern shows every value of each field.
Of a sparser row, such as one of dates and serial numbers, it would say only that the numbers are unrelated: print it only with `--values` or `--full`.

Where `combination_count` is null beside a `possible_combination_count`, the combinations were too many to count, and are no more than the files.
Then print `at most N of M possible combinations` where the row has N files, fewer than M, and `M possible combinations, too many to check` otherwise or of a lower bound.
The first count of a lower bound is marked as a cell is (`≥1,203 of 1,240`).

In a suffix group, each ending says it after its files: `.cram 95 files of 100 possible · 1.0 GiB`, or `.cram 96 files (95 of 100 possible) · 1.0 GiB` where the listing has a name twice.
Where every ending lacks as many, one line under them says it for all: `95 of 100 possible combinations for each ending`, after 16 spaces.

## Print the example

Under the last line of the first group printed, when its first row has an `examples` entry, indent to the start of the `PATTERN` column (25 spaces).
Print `e.g. ` and the first of the `examples` of that row, shortened to the width and whole with `--full`, which cuts no line (`                         e.g. logs/2024/01/01/app-00.log.gz`).
No other group has an example line.

## Display a field in a pattern

In the row's `pattern`, replace each placeholder with what its field details prove, in braces.
Never leave a placeholder as its number. The report prints no bare `{1}`.
Print the pattern's own text as the answer has it, with its [escapes](../../api/schemas/PathPatterns.md#escaped-names), so that a brace with no backslash before it is always a field's, and escape a value printed in braces in the same way.
The one part printed without braces is the value of a component `key=value` that has one value alone, which prints as that value (`day=2026-11-24`).

A field that has a `same_as_field` prints `{=A}` and nothing else.
The earlier field it names prints its letter and `=` before its usual display, in any of the forms below (`{A=0003..0052 · 8 values}`).
Assign the letters `A`, `B` and so on in the order of the fields named.
Print no letter for two fields unless they were proven the same on every file of the row.

A field of whole numbers or dates (`counter`, `year`, `date_iso`, `date_compact`) prints one of three things.

- Its [two ends](#read-a-range), `{MIN..MAX}`, including leading zeros (`{001..030}`). Unless its `range_status` is `complete`, print the count of its values, which is `distinct`, after the ends (`{0003..0052 · 8 values}`). Where it has `distinct_numbers`, print `· 8 spellings` instead, whatever its status.
- When its values are few, the values themselves, joined by `,` in their order (`{11,20,22}`, `{01,02,03}`).
- A label, as every other field does.

A `short_code` with `values` prints them (`{HG,NA}`).
Every other field prints a label that names what was seen, counts it, or both (`{20 values}`, `{name · 20 values}`, `{code · 26 values}`).
A count in a label is `distinct`.
Such a field may print the values themselves when they are few and all of them are in `top_values`.
A field of type `relative_path`, the rest of the names below a row's repeated folders, is the exception: it always prints how many there are and never what they are, however few. It prints `{N paths}`, N being its `distinct` (`{1 path}` for one), or `{>D paths}` where `distinct_more_than` is D (`{A=name · 11 values}/bamQC/{=A}/{52 paths}`).
The words of a label, how many values are few, and how a date, a time or a number of many digits is spelled, belong to the build.

## Read a range

A range gives the smallest and the largest value seen.
Two bare ends say that every number or date between them was seen, each spelled one way: only a field whose `range_status` is `complete` prints them.
The ends of a time (`iso_timestamp`, `local_timestamp`) say nothing of what is between them.
Every other range of numbers or dates has its count after the ends, or `>256 values` where `distinct` is null.
A name with letters in place of a number of a range, such as chrX among chr1 to chr22, is in another row or outside the rows.

## Fit the displayed patterns

No pattern is cut. One that is wider than the room beside its figures goes on in the next line, two columns further in, broken after a `/` where it can be, then beside a field or after a separator.

Shorten the long braces of a pattern that would take more than two lines, except with `--values`, whose lines name them, and where another pattern would then print the same.
Set aside a leading letter and `=` in each brace. Shorten a brace if the remaining words exceed 12 characters or contain ` · `.
Print `{date}` if those words begin with a date, `{#}` if they begin with a digit or `>` or contain `..`, and `{*}` otherwise.
Keep other braces (`{HG,NA}`, `{1..22}`), letters (`{A=#}`, `{=A}`) and the endings of a suffix group.

## Explain the notation

After the patterns view, before `Next:`, or after the patterns above the folders, print one `Key:` line that explains the notation the printed patterns use, and nothing they do not use, joined by `; `.

| Used in a printed pattern | Text |
|---|---|
| A suffix group | `per suffix = files that differ only in their ending, counted together` |
| `{A=…}` and `{=A}` | `{A=…} and {=A} = the same text in both places` |
| `{hex}` | `{hex} = a hexadecimal ID` |
| `{id}` | `{id} = a UUID` |
| `{name · 20 values}` | `{name · N values} = N different names` |
| `{code · 26 values}` | `{code · N values} = N different short codes` |
| `{52 paths}` | `{N paths} = N different paths inside those folders` |
| `\{` or `\}` | `\{ and \} = braces in the names themselves` |
| `\\` | `\\ = a backslash in the names themselves` |
| `{#}` or `{*}` | `{#} = a number`, `{*} = a name`, and `--values shows ranges and counts` |

## Fit the report lines

Never cut a line of figures, a command or the `Key:` line: one that is wider than the terminal goes on in the next, further in, at a ` · ` or a word.
An outside line that does not fit names no folder.

Shorten a line that names an example file, and the file names of the largest files and of the files outside, by putting `…` in place of whole components from the middle of the path, the first and the last kept.
Then cut it at its end with `…`, and never within a number or before the file's size.
