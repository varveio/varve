# Coverage and missing figures

The CLI reports what each reading measured, what it left out and whether its figures are known.

## Other disks

A verified folder at the top of another mount is on another disk.
Its row says `on another disk` in place of subtree figures.
It adds nothing to this Filesystem's figures and causes no shortfall.

For `du`, `ls`, the usage report and the browser, count the verified boundary rows kept by the read of the requested scope.
For `show` and the Record's rows, use the saved `exclusions.nested_mount` of the observation whose figures are shown.
Never add counts from overlapping observations.

In an ungrouped human-readable answer, print one note for the scope shown when at least one such folder is known.

| Known folders on another disk in the scope of the ungrouped human-readable answer | Note |
|---|---|
| One | `note: 1 folder here is on another disk and is not counted` |
| Two or more | `note: 2 folders here are on other disks and are not counted`, with the actual count in place of 2. |

A grouped answer prints no note.
An answer without a known positive count prints no note, including an offline inventory receipt and `inventory show`.
JSON and TSV print no note.

When the target of `du` or `patterns` is itself such a folder, refuse it with exit 1 and no figure.
Do the same for a target below one, which `du`, `patterns` and `ls` find in two ways:

- A live read refuses it as `INVALID_PATH` with the `reason` `nested_mount`. A live `ls` of the folder itself is refused so too.
- The inventory in use has nothing at the path. Read `getUsage` at depth 0 of each folder above it, from the nearest, until one is there. A live read finds the folder at the top in the same way.

With `-o json`, a refusal by the operation prints as it answered it.

Another disk can be mounted inside that one, where the listing did not reach.
Take the mount points of the storage's machine: this machine's own table where the Filesystem is of the machine the command runs on, otherwise `listMachineMounts` with `all` where it is the server's.
The folder at the top of the target's disk is the deepest of them at or above the target, if it is at or below the folder found above; otherwise it is that folder.

Print `error: slug:path is on another disk, which is not recorded`, or for a target below the folder `error: slug:path is on another disk, mounted at slug:folder, which is not recorded`.
When a Filesystem of the record at or below that top holds the target's path on that machine, leave out `which is not recorded` and give one step, the same command with the path in that Filesystem: `to read it on that disk: varve du other:path`. Otherwise the step adds the disk.
For a Filesystem of the record's own machine, give the step `to add that disk: varve storage add PATH --mount-only`, where PATH is the folder at the top of that volume. `--mount-only` is there because the disk can be gone since it was listed: `storage add` of the folder it left would add the disk that holds that folder.
For a Filesystem of another machine, the step is `to add that disk: only MACHINE, the machine that has it, can add it`, with no command: `storage add` run from this shell would check another machine's disk. MACHINE is its slug, or its ID when it has none.
Through an endpoint, with `VARVE_MACHINE` naming another machine than the server's own, `storage add` of a PATH is about that machine: the step is `varve storage add PATH --mount-only` for a Filesystem of that machine, with no step where `storage add` cannot add a disk of it ([`machine mounts`](commands/machine-mounts.md)), and `varve storage add PATH --machine MACHINE --mount-only` for a Filesystem of the server's own machine.
No step names a PATH this machine does not read as absolute, such as a POSIX path of the server's machine on Windows.

## Unread entries

Where the answer has `unread_entries_only` beside a `truncated` coverage ([`UnreadEntriesOnly`](../api/schemas/UnreadEntriesOnly.md)), the read reached its end.
The only known shortfall within this Filesystem, or within the Bucket for a Bucket read, is entries the read counted and could not read.

With that member, print the figures that coverage qualifies as measured, bare. Use no `at least` and no `≥` in any line, cell or write.
In place of the marks, print one note with the count, once for the command.

| Source of the explicit unread-only count beside truncated coverage, for the human figures it qualifies | Note |
|---|---|
| The count is an inventory's and the figures are of a path below what the inventory lists | `note: 33 entries could not be read in this inventory` |
| Otherwise | `note: 33 entries could not be read` |

In both forms of this note, use `entry` when the count is one and `entries` otherwise.
For a count of one in the general form, print `note: 1 entry could not be read`.
For the same read, this note replaces the warning `the listing is not complete` and the warning with code `unread_entries`.

Where the member is absent, a `truncated` coverage keeps `at least`, `≥` and the warning, whatever `exclusions` or `unread_entries` say: a client never infers it.

If a folder row's `issue` is `permission_denied` or `io_error`, print `unreadable` in place of a size, never `0 B`.
A size that a names-only listing does not record is unknown and prints `—` ([Unknown and incomplete sizes](#unknown-and-incomplete-sizes)).

A value of `find
  --group-by` keeps its bounds while its `truncated_count` is above 0 ([`PathGroupValue.truncated_count`](../api/schemas/PathGroupValue.md#truncated_count)).
No note adds one inventory's count up over pages or paths.
Where the rows of `paths` or `find` carry several counts, the note has the largest, whatever the order of the rows; of equal counts, it takes the general form when any of them does.
A cost keeps its own [marks](output-cost.md#cost-rendering).
With `-o json` and `-o tsv`, a figure is a number, a null is unknown, and neither format prints the unread note.

## Unknown and incomplete sizes

A size that is null where there is something to size is unknown and is no lower bound.
That is a null `size_bytes` in an `entry` or beside a `file_count`: some length is not known.
Print `—` wherever a size prints. Use it in a cell and for SIZE in the words of a write (`(86 files, —)`).
Where the size is the value of a line, print the line with the dash.
Never prefix the unknown size with `at least` or `≥`, whatever its coverage.
Where an entry gives those words for `truncated`, they are for a known size.
The count beside it prints as it does beside a known size.

A size beside an `unsized_files` or `unmeasured_entries` above 0 leaves something out ([`Measure`, *A sum of what is known*](../api/schemas/Measure.md)).
Print the size as the answer has it, with no mark for what it leaves out.
Keep the marks of a `truncated` coverage and of a `truncated_count`.

## Report what a printed size leaves out

With `table` and `wide`, print one note on standard error when either omission count above is positive for a printed size.
Use one note when both sizes leave something out.
`tsv` and JSON print no such note: the counts are their columns and members.

For the note about one measurement, as `show` and `inventory show` print, use the note of [`du`](commands/du.md), with `Size` or `On disk` for SIZE.
For omitted lengths alone, print, for example, `note: 3 files under work:atlas have no recorded length and
  are not in Size`.
When both sizes leave something out, print, for example, `note: 3 files under work:atlas
  have no recorded length and are not in Size, and 1 entry has no
  recorded space on disk and is not in On disk`.

For rows, as `ls`, `paths`, `find` and `inventory list` print, count rows, since two rows can hold one file.
Name the column that shows the figure.
For a printed row size that leaves out files without recorded lengths, print `note: N rows have files with no recorded
  length, which SIZE leaves out`.
For printed space on disk that leaves out entries without recorded space, print `note: N rows have entries with no recorded space on disk, which
  ON DISK leaves out`.
Use SIZE for ON DISK in a table of both kinds and ALLOCATED where the column is headed ALLOCATED.
Use `1 row has` for one.
When both printed figures leave something out, print `note: N rows have files with no recorded length, which SIZE
  leaves out, and M rows have entries with no recorded space on
  disk, which ON DISK leaves out`.

A value of `find --group-by` can have an ALLOCATED figure to which a path in a Bucket adds nothing.
It has that figure when its `allocation_unknown_count` is above its `size_unknown_count`; count it then among the rows for ALLOCATED.
The note then has `entries or paths` for `entries`.
A path counted in `unobserved_count`, `without_stored_totals_count` or `totals_in_ancestor_count` adds no row to the count: the note `find` has for it says so already.
No other path is left out of the count so.
A never-refreshed path that adds what the inventory in use lists for it (`partition`) is not in `unobserved_count`.
It has no such note and counts as any other path does.

## Figures nothing measured

A figure that nothing measured is not a zero. Apply this rule to each figure and the reading it comes from.
Consider a row or a total to which no path has contributed a measurement.
One example is a value of `find
  --group-by` whose paths were all never refreshed and whose storages have no inventory in use.
Another is a registered path that was never refreshed.

For that missing measurement, print `—` in a cell for the count, the size and the cost taken from it.
Its JSON member is null (`\N` in `tsv`). Never print `0`, `0 B` or `$0` for it.
It keeps its dash until at least one path contributes a measurement.
The command's entry says whether such a figure has a line and what that line prints.
For example, `show` leaves out the lines of a measurement that was never made ([the Path measured line](commands/show.md#the-path-measured-line)).

A path that was measured and holds nothing keeps its real zero, and so does a folder that an inventory lists and that holds nothing.
No figure is taken from another reading to fill a dash: not an inventory's for a path's observation, not an observation's for a listing, and not one storage's for another's.
If a figure has its own reading, print it from that reading.

## Use the inventory's figures

The totals of `find --group-by` are the inventory's where a storage has one in use ([`PathGroup`](../../openapi/components/schemas/PathGroup.yaml), the `partition` rule), and never the paths' own observations: a path that was never refreshed adds there what the inventory lists for it, so a value all of whose paths were never refreshed has the inventory's figures, a real zero where the inventory lists nothing for paths registered by its [`current_through`](../api/schemas/InventoryResult.md#current_through).
A path registered, or relinked, after that time, of which the inventory lists nothing, has no figure there: nothing says what it holds.

The `Cost:` line of `show` comes from the inventory ([the Cost line](commands/show.md#the-cost-line)).
A path that was never refreshed has it under its `Path measured:`.
Consider a never-refreshed registered prefix that ends in `/` in an Amazon S3 Bucket with no endpoint of its own (no option `endpoint_url`) and a price line, registered before the inventory's `current_through`.
If the inventory in use has `full` coverage and lists nothing under that prefix, the two lines are
`Path measured:  never` and
`Cost:           $0 a month, storage only. Inventory as of 2026-11-24 03:10 UTC`, with the lines under it.
The [Cost line rules](commands/show.md#the-cost-line) say when the line `Cost:` is left out, when it has `at least`, and which lines are under it.
