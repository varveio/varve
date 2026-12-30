# Patterns report and view selection

The command reports path patterns using the [CLI source selection rules](../the-inventory-first-and-live-by-name.md#choose-the-source).

## Choose the output

The flags `--values`, `--full` and `--outside` change what `table` prints and nothing else.
They send nothing. The answer is the same with them and without.
With `-o json` or `-o tsv` each is a usage mistake, exit 2, refused before the record is opened: `--values applies to the table and cannot be used with -o json`.

With `table`, standard output is a report of lines and no table of columns.
One renderer prints every line from the answer and the width of the terminal alone.

## Print the source and header of the table report

1. For `table`, print the [source line](../output-terminal.md#source-lines) first, using `observed_at` and the source identified by `inventory_id` (null for a live answer).
2. Print the header second. Print TARGET as a TARGET (`archive:atlas/2026/`), two spaces, and `N files · SIZE`. N and SIZE come from the answer's `subtree` (`archive:atlas/2026/  310 files · 7.7 GiB`).

Indent every line after the header by two spaces or more.
Paths, patterns and names are relative to TARGET, as in the answer. Print them using the [hostile names rule](../output-names.md#hostile-names).

## Format figures in the table report

Print counts and sizes by the rule of [*Read a byte figure*](../output-human.md#read-a-byte-figure).
Separate thousands in a count with a comma (`66,002 files`).
Print sizes in powers of 1024 (`7.7 GiB`, `320 B`). Print `unknown` for a size that is not known.
For one file, `N files` is `1 file`.

A share is a whole percentage (`63%`).

| Share in the table report | What to print |
|---|---|
| It would round to `100%` and is not all of it | `>99%` |
| It would round to `0%` but is above zero | `<1%` |
| The total is zero, or the share is of bytes and either size is null | `n/a` |

The exact figures are what `-o json` and `-o tsv` print.

## Fit the report to a terminal

When standard output is a terminal of known width, fit the report to that width except with `--full`, a wide character taking two columns. Elsewhere, and in the full report, cut no line. See [fitting a terminal](../output-terminal.md#fitting-a-terminal).
The report aims at 24 lines whatever the height of the terminal. The rules below select what it shows, so one command prints the same report in every window.
The largest patterns above the folders and the requested `--values`, `--full` and `--outside` output add lines past that target.
`--outside` prints its paths at full width without cutting lines.

## Group and select the rows

Print groups from the largest by size to the smallest, or by files where `subtree.size_bytes` is null or 0. This is the answer's order.
A group is a row alone or a suffix group. A suffix group contains at most four rows whose displayed patterns differ only in an ending of the name (`.bam` and `.bam.bai`).

The files and size of a group are the sums for its rows. The sums are exact because no two rows hold one file.
For size, add the known sizes. The group's size is `unknown` when none is known.

The groups selected are those down to the last that holds at least 1% of `subtree.file_count` or, when `subtree.size_bytes` is known and above 0, at least 1% of it, so that every group left out is smaller than each one printed.

## Choose patterns or folders

An answer with an `estimate`, whose `abstained` is null, prints the estimate report of [patterns-formats](patterns-formats.md#print-an-estimate), whatever `--full` and `--outside` say; what follows chooses for every other answer.

The default shows patterns when all of the following hold.

- `abstained` is false.
- The selected groups together hold at least half of `subtree.file_count` less `outside_folder_marker_count`, which is above 0.
- If `subtree.size_bytes` is known and the files hold bytes, the selected groups together hold at least a quarter of it. The files hold bytes where `subtree` holds more bytes than `other_entries`, or more of unknown size (`unsized_files`, on a Filesystem `unmeasured_entries`); an absent `other_entries` holds none.

Otherwise show the folders, below at most three of the largest patterns ([*Print the largest patterns above the folders*](patterns-views.md#print-the-largest-patterns-above-the-folders)).
The full report (`--full`) shows the patterns, whatever the answer holds.

When `subtree.file_count` is 0 and TARGET is not refused ([*Refuse a TARGET that is no folder*](patterns-inventory.md#refuse-a-target-that-is-no-folder)), `No files here.` follows the header for full coverage.
With truncated coverage, print `No files observed.` instead.
With `--full`, `0 names sampled · 0 pattern groups shown` comes before it in that empty report.

Varve judges whether to show a pattern for the selected prefix as a whole, so changing the prefix can change which families appear as rows.
