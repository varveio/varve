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

With `--all`, a zero byte total is shown as `0 B of 0 B` and an unknown share is named.
Nonempty full reports that show patterns explain ranges and, when two fields share a letter, what the link means.
For an abstaining answer, `--patterns` also explains these when it shows patterns.
When the answer abstained, print `Patterns do not sum this prefix up.` after the line for what the patterns hold.

## Print the pattern rows

Then print the column heads. Start with two spaces and `FILES` right-aligned in 9 columns.
Follow with two spaces and `SIZE` right-aligned in 10 columns, then two spaces and `PATTERN`.

Print one line for each selected group, or for every group with `--all`.
Under the heads print two spaces, its files, two spaces, its size, two spaces and its displayed pattern.
For example, `     24,192     5.5 GiB  logs/{2024,2025,2026}/{01..12}/{01..28}/app-{00..23}.log.gz`.
A row that counts one file and has one example shows that path in place of a pattern. One name makes no pattern.

Start a suffix group's pattern with `per suffix: ` and the pattern its rows share.
Put the endings in braces where the endings stand, joined by `,` in row order (`per suffix: data/ERR{#}/{HG,NA}{#}.final{.cram,.cram.crai}`).
Each row has the counts its braces show.

Under the suffix group, indent 16 spaces. For each row print its ending, a space, its files, ` · ` and its size.
Join these entries with ` | ` (`                .cram 2,504 files · 37.6 TiB | .cram.crai 2,504 files · 3.2 GiB`).
If an ending does not fit, start a line for it after the same 16 spaces.
These lines come before those of `--fields`.

Under the last line of the first group printed, when its first row has an `examples` entry, indent to the start of the `PATTERN` column (25 spaces).
Print `e.g. ` and the first of the `examples` of that row, cut to the width as any line is and whole with `--all`, which cuts no line (`                         e.g. logs/2024/01/01/app-00.log.gz`).
No other group has an example line.

## Display a field in a pattern

In the row's `pattern`, replace each placeholder with what its field details prove, in braces.
Never leave a placeholder as its number. The report prints no bare `{1}`.
The one part printed without braces is the value of a component `key=value` that has one value alone, which prints as that value (`day=2026-11-24`).

A field that has a `same_as_field` prints `{=A}` and nothing else.
The earlier field it names prints its letter and `=` before its usual display, in any of the forms below (`{A=0003..0052 · 8 values}`).
Assign the letters `A`, `B` and so on in the order of the fields named.
Print no letter for two fields unless they were proven the same on every file of the row.

A field of whole numbers, which is one whose `range_status` is not null, prints one of three things.

- Its [two ends](#read-a-range), `{MIN..MAX}`, including leading zeros (`{001..030}`). Where the build gives it, print the count of its values, which is `distinct`, after the ends (`{0003..0052 · 8 values}`).
- When its values are few, the values themselves, joined by `,` in their order, whether its `range_status` is `incomplete` (`{11,20,22}`) or `complete` (`{01,02,03}`).
- A label, as every other field does.

A `short_code` with `values` prints them (`{HG,NA}`).
Every other field prints a label that names what was seen, counts it, or both (`{20 values}`, `{name · 20 values}`, `{code · 26 values}`).
A count in a label is `distinct`.
Such a field may print the values themselves when they are few and all of them are in `top_values`.
A field of type `relative_path`, the rest of the names below a row's repeated folders, is the exception: it always prints how many there are and never what they are, however few. It prints `{N paths}`, N being its `distinct` (`{1 path}` for one), or `{>D paths}` where `distinct_more_than` is D (`{A=name · 11 values}/bamQC/{=A}/{52 paths}`).
The words of a label, how many values are few, and how a date, a time or a number of many digits is spelled, belong to the build.

## Read a range

A range gives the smallest and the largest value seen. An unknown range means the listing does not establish whether every value in the range occurs.
The description determines what two bare ends mean. They never say more than the answer establishes.
Where the description says a bare span contains every number, a field whose `range_status` is not `complete` cannot print its ends bare.
When printing ends in that case, put its count after them, or `>256 values` where `distinct` is null.
A name with letters in place of a number of a range, such as chrX among chr1 to chr22, is in another row or outside the rows.

## Fit the displayed patterns

1. If a printed group's pattern would exceed the terminal width less 24, first shorten the patterns of every group printed.
   When shortening those patterns, set aside a leading letter and `=` in each brace. Shorten a brace if the remaining words exceed 12 characters or contain ` · `.
   For a brace that needs shortening, print `{#}` if those words begin with a digit or `>` or contain `..`. Print `{*}` otherwise.
   Keep other braces (`{HG,NA}`, `{1..22}`), letters (`{A=#}`, `{=A}`) and the endings of a suffix group.
   Then print `{#} a number · {*} a name · --fields shows ranges and counts` as the last line of the patterns view, before `Next:`.

2. Then fit a pattern still wider than the width less 24. Keep its first and last components and replace whole components from its middle with one `…`.
   Remove the middle component of those left first, then another until it fits (`phase3/data/…/{ERR,SRR}{#}_{1,2}.filt.fastq.gz`).

## Fit the report lines

Never cut the header or the lines for what patterns hold, smaller patterns, what is outside or `{#}`.
Join their phrases with ` · `.
If a phrase would make one of these lines wider than the terminal, start a new line with four spaces and the phrase.
An outside line that does not fit names no folder.

Fit any other line still wider than the terminal by the same component-removal step, treating its parts between one `/` and the next as components.
Then cut it at its end with `…`.
If the cut would fall inside a number, cut before the number. Its digits and the `,` and `.` between them stay together.
