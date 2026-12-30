# Human-readable output

In human-readable output, the CLI uses tables for lists, labeled lines for individual items and receipts for writes.

## Text for people.

These rules describe `table` and `wide` output.

For a list, the CLI prints a table with a header row naming the entry's `columns` in capitals.
It separates columns by at least two spaces.
It prints one row for each item, in the order of the answer.

Except for a source line, an empty list prints nothing on standard output, not even the header.
For an empty list, `ls` and `du` print their [source line](output-terminal.md#source-lines) alone.
For an empty list, `paths`, `find` and `search` leave standard output empty and say in a note that there is none, as their entries specify.

For one item, the CLI prints `Label:  value` lines in the order of the entry's `lines`.
It omits a line whose value is null unless the entry gives the word to print.

For a write, the CLI prints one line that begins with a past participle and names what it wrote, as in `Registered work:atlas`.
It includes what the entry adds.

Tags and attributes print as `key=value`.
The CLI prints the value as it is, a string without quotes.

## Read a byte figure

In human output, the CLI prints a size from `size_bytes` in powers of 1024, choosing the largest unit that gives at least 1.
It rounds to one decimal as in `512 B`, `4.0 KiB` and `1.2 TiB`.
No flag adds precision to a table or line.
For the exact figure in bytes, use `-o json`, or `-o tsv` where the command takes it.

| When a path, entry or inventory shows one byte figure in human output | Figure |
|---|---|
| Filesystem of a machine | Space on disk (`allocated_bytes`). |
| Bucket | Size (`size_bytes`), the length of its files. |
| [Filesystem of no machine](#a-filesystem-of-no-machine) | Size (`size_bytes`), the length of its files. |

For a space-on-disk figure the column heading is ON DISK.
Its line is `On disk:`, before `Size:`.
In the words of a write or listing, `on disk` follows the figure, as in `(3 files, 12.0 KiB on disk)`.
When that figure is unknown, the words are `— on disk`.
SIZE, `Size:` and a size denote length.

A list showing one byte figure for rows of both kinds heads that column SIZE.
After the list the CLI prints one note.

| Rows that show size in that list | Note |
|---|---|
| A Bucket's alone | `note: Filesystem rows show space on disk. Bucket rows show size.` |
| Any of a [Filesystem of no machine](#a-filesystem-of-no-machine) | `note: Rows of a machine's Filesystem show space on disk. The other rows show size.` |

## A Filesystem of no machine

A remote Filesystem, such as `hdfs://analytics`, and an import-only Filesystem belong to no machine.
Their listings record the length of a file and no space on disk.

For its byte figures, a Filesystem of no machine follows the rule the CLI contract gives for a Bucket wherever that rule differs from a Filesystem's.
Its one figure is its size, headed SIZE. It has no `On disk:` line, and no ` on disk` follows its figures.
No note reports its entries as having no recorded space on disk.
In JSON and `tsv`, `allocated_bytes` stays null.

## Read both byte figures

With `wide`, the lists of `ls`, `paths`, `find`, `search` and `inventory list` show both figures.
So does the fixed table of `du` without `--by class` in that format.
SIZE gives every row's size.
ON DISK, or ALLOCATED in `du`, gives every row's space on disk, `—` for a Bucket's and for a [Filesystem's of no machine](#a-filesystem-of-no-machine).

| Rows in a wide list showing both figures | Column order |
|---|---|
| All rows are of Filesystems of machines | ON DISK then SIZE. |
| Any other such list | SIZE then ON DISK. |

A wide list showing both figures for rows of both kinds prints no note.
`du --by class` has its one figure.
`-o tsv` and JSON keep both members as they are.

## Lower bounds

A count or size that is a lower bound because coverage is `truncated` and the answer has no `unread_entries_only` beside it never prints bare.
The CLI marks that bound with words in a line (`at least 18`), except in live `patterns` lines, which use the cell sign (`≥18`).
In a cell, the CLI marks that bound with `≥`.
A value that is unknown prints `—` in a cell.
The report of `patterns` prints it [as `unknown`](commands/patterns-report.md#format-figures-in-the-table-report).

For such lower bounds, two places put the words before the file count alone and leave the accompanying size as it is.

- In the words of a write, one `at least` qualifies the pair: `(at least 18 files, 4.9 KiB)`.
- For an inventory's own totals (its `result`), `inventory show` puts the words before the `Files:` count beside `Coverage: truncated`. The `On disk:` and `Size:` lines below it never have `at least`.

A lower-bound cell keeps its `≥` in every table, including an inventory's SIZE cell.
