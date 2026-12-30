# Patterns inventory reads and coverage

The report rules apply alike to the inventory in use and to a temporary listing of a live Filesystem folder, except where a rule names one source.

## Count files and space on a Filesystem

This section's rules of space on disk are a machine's Filesystem's.
The report of a [Filesystem of no machine](../output-human.md#a-filesystem-of-no-machine) prints sizes as a Bucket's does.

For a Filesystem folder, only regular files are files. See *A folder of a Filesystem* in [`getPathPatterns`](../../api/getPathPatterns.md).
A file with several names is in one row or outside them, under its first name in the order of the listing's keys inside TARGET.

The header and each folder count space on disk as `du` counts it for the same folder, including the blocks of its folders and other entries.
The header's size is the one `du` prints for TARGET.
Every size the Filesystem report prints, and every size it chooses or shares by, is space on disk as `du` prints it, headed ON DISK.
See `getPathPatterns` and *Which size* in [`PathPatterns`](../../api/schemas/PathPatterns.md).

Where the report rules name `size_bytes` of the answer, use `allocated_bytes`.
Where they name `unsized_files`, use `unmeasured_entries`.
No length is printed but in `tsv`, `size_bytes`, and JSON.
The header has ` on disk` after its SIZE (`work:data  20 files · 1.6 MiB on disk`).
In both patterns and folders, the size column has the heading `ON DISK` in place of `SIZE`, right-aligned in the same 10 columns.

## Report a Filesystem refusal

Two refusals are a Filesystem's own, each exit 1 with nothing on standard output.

A read of patterns from a selected listing of names alone fails with `NOT_IMPLEMENTED`.
Print the operation's message, which says that patterns are not supported for a listing of names alone.
This refusal has no step.

A folder with more files with several names than a read remembers is `INVENTORY_NOT_USABLE` with the reason `multi_name_limit`.
Print the sentence `du` prints for it and no step (see [`errors`](../../../cli/errors/INVENTORY_NOT_USABLE.yaml)).
Print no part of a report.

## Handle a missing or unreadable inventory

For storage without an inventory in use, `patterns` requests a live read under the [source selection rules](../the-inventory-first-and-live-by-name.md#choose-the-source).
Without `--live`, an unreadable inventory in use gives `INVENTORY_NOT_USABLE`, with the sentence and steps of a read, as for `du`.

## Refuse a TARGET that is no folder

`getPathPatterns` answers a file, and a path that the inventory does not have, with counts of 0.
Where an answer for a Filesystem from the inventory in use counts no file, read `getUsage` of TARGET at depth 0, waiting at most 35 seconds for it as for the patterns, and refuse TARGET as `du` does ([*The note of `kind`*](du.md#the-note-of-kind)) when that answer is from the same inventory.
A file, another entry that is no folder, a folder on another disk and a path that a complete listing does not have each fail with exit 1, `du`'s sentence and step, and nothing on standard output; with `-o json`, the error is printed as JSON on standard error and the answer of `getPathPatterns` is not printed, the exception that [*A failure in JSON*](../output-formats.md#a-failure-in-json) names.
Where `getUsage` answers from another inventory, which another client put in use in between, or fails for any reason but the end of the command, print the report as answered.
A live read refuses a TARGET that is no folder as `INVALID_PATH`. In `table` and `tsv`, read `getUsage` of TARGET at depth 0 with `source=live` and refuse it in the same way, naming its parent folder with `--live`.
A path below a folder on another disk is refused as [other disks](../output-coverage.md#other-disks) has it, from the inventory and live.
A folder, and a path that an incomplete listing does not have, get a report, as does a Bucket prefix with nothing under it ([`getPathPatterns`](../../api/getPathPatterns.md), *Which files*).

## Check an imported listing of one prefix

Without `--live`, these checks apply when the inventory in use is an imported listing of one Filesystem folder or one Bucket key prefix.
See `commitInventory`, [*Refresh a path or summarize its files*](../../api/commitInventory-prefix.md#refresh-a-path-or-summarize-its-files).

1. For a Filesystem, a listing of names alone is refused before the prefix check, as `NOT_IMPLEMENTED` (`getPathPatterns`, [*The checks*](../../api/getPathPatterns.md), check 3).
2. Read a TARGET at or under the imported prefix as from any inventory. Any other TARGET is outside the prefix, including one above it and the root.

Outside the prefix, the failure is `INVENTORY_NOT_USABLE` with the reason `outside_prefix`, exit 1, with nothing on standard output.
For `outside_prefix` on a Filesystem of the server's machine with live listing enabled, offer the same command with `--live` in the error text.
For every other `outside_prefix` refusal, give the applicable steps from [`errors`](../../../cli/errors/INVENTORY_NOT_USABLE.yaml).
Print no figures for this refusal.
Never report the files of the prefix as though they were all that TARGET holds.

## Report a read limit

A read of an inventory that runs out of the operation's 30 seconds is the failure `PATH_PATTERNS_TIME_LIMIT`, exit 1, with nothing on standard output.
See *How long it reads* in [`getPathPatterns`](../../api/getPathPatterns.md).
Print the sentence and the two steps of [`errors`](../../../cli/errors/PATH_PATTERNS_TIME_LIMIT.yaml).
The entries it read are a lower bound of what TARGET holds and print with `at least`.
For a read of an inventory, the CLI waits 35 seconds so the operation's refusal can reach it.
With `-o json` the error is printed as the operation answered it.

A read exceeding the operation's entry limit fails with `PATH_PATTERNS_READ_LIMIT`, exit 1, with nothing on standard output.
See [How much it reads](../../api/getPathPatterns.md#how-much-it-reads).
For an inventory entry-limit refusal in text output, print the sentence and two steps of [`errors`](../../../cli/errors/PATH_PATTERNS_READ_LIMIT.yaml).
With `-o json` the error is printed as the operation answered it.

For a live entry-limit refusal in text output, report the files and space on disk counted before the limit and give only the `varve inventory create SLUG` step.

When `patterns` selects a live read, `--max-duration` bounds the listing.
If the deadline stops the live listing, return lower bounds and exit 0.
In `table`, a deadline-stopped live read marks lower bounds with `≥` and warns `the listing is not complete`.
Ctrl-C during a live read produces no rows and exits 130.

## Read a large path

A path of a Bucket that holds more than 1,000,000 objects and has no
stored patterns is refused before any is read, as `PATH_PATTERNS_READ_LIMIT`
with a `reason` (`getPathPatterns`, *A large path*), exit 1, with nothing
on standard output. Print [its sentence](../errors-inventories.md#the-patterns-entry-limit-sentence)
and [the large path steps](../errors-inventories.md#the-large-path-steps).
With `-o json` the error is printed as the operation answered it.

`--read-large` sends `read_large: true` and reads the inventory in use
whatever the count. It excludes `--live` and `--anonymous`; where no
inventory is in use, so that the command would read storage live, it is a
usage mistake, exit 2: `--read-large reads the inventory in use`. It
waits as any read of an inventory does. A read that the time limit ends is
`PATH_PATTERNS_TIME_LIMIT`, reported as above.

On a Filesystem, `--read-large` is `INVALID_REQUEST` (`field`
is `read_large`, exit 1), refused before any read or refresh: `--read-large
reads the inventory of a Bucket alone`.

A read that stopped early has `read_stopped`, and exit 0. Its figures are
lower bounds, printed as for a [truncated listing](#print-figures-for-a-truncated-listing),
and in `table` the warning `the listing is not complete` is replaced by
`the read stopped early to answer within N seconds: these are the first
COUNT of TOTAL objects by name`, N `read_stopped.limit_seconds`, COUNT
`subtree.file_count` and TOTAL `read_stopped.file_count`, each with commas
between thousands; where TOTAL is null, `: these are the first COUNT
objects by name`. `tsv` and JSON print the answer as for any other read.

## Print figures for a truncated listing

When the answer's `coverage` is `truncated` without the unread-entries-only indication, every count and every known size that the report adds up is a lower bound and never prints bare.
In a truncated `table` report without `unread_entries_only`, mark aggregate bounds with `≥` in cells and live report lines, and `at least` in inventory report lines.
See [Lower bounds](../output-human.md#lower-bounds).

| Aggregate in a truncated report without `unread_entries_only` | How to print it |
|---|---|
| File count and known size of a group or folder | As cells (`≥60` and `≥114.8 MiB`). |
| Files and size of each ending under a suffix group | As cells. |
| Size in round brackets of a folder named on the line of what is outside | As a cell. |
| Header, pattern totals, smaller patterns or folders, totals on the line of what is outside, and files directly in the folder | As lines. |
| With `--full`, the line of each folder of `uncovered_branches` and the line of README and similar files | As lines. |
| With `--outside`, the line of each name in `descriptor_files` | As lines. |

For example, the header reads `archive:  at least 129 files · at least 402.9 MiB`.
The shares are those of the bounds, printed as any share is.
The count of names sampled prints as it is.
So does the size of one file among the largest files or outside examples.
No line says that one file holds more than half of the bytes.
The warning `the listing is not complete` is printed, as `du` prints it.

With `unread_entries_only` the figures print bare and the [unread entries note](../output-coverage.md#unread-entries) takes the place of the warning.
The conclusions that need a complete listing are still left out.
