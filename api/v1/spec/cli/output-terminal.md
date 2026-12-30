# Terminal output and messages

The CLI formats tables for people, labels the source of figures and uses the output and error streams to decide when to show progress and other messages.

## Alignment, counts and times

In every table of every command, with `table` and with `wide`, right-align the header and cells of each numeric column.
In a numeric column, right-align a cell of `—` too.

| Column in either table format | Alignment |
|---|---|
| Count (FILES, PATHS, VALUES, FILESYSTEMS, BUCKETS, UNREFRESHED, TRUNCATED, UNCOSTED) | Right |
| Size (SIZE, ON DISK, ALLOCATED, FREE) | Right |
| Cost (COST/MO) | Right |
| Every other column | Left |

An age is words (`3m ago`, `never`), and so is what `UNPRICED` prints.

Wherever either table format prints a count, put `,` between its thousands (`1,204,311`).
This includes counts in cells, even after `≥` (`≥1,204,311`), and counts in lines, even after `at least`.
With `table` and `wide`, use the same separator in the words of a write, a note and a warning.

A size keeps its own rule.
No table and no line abbreviates a count (`1.2M`): only the adaptive view of `du` may.

`tsv` and JSON keep their formats for counts.
A `tsv` value is the number as JSON has it, digits alone.
The one note `tsv` keeps uses table wording.

A line prints a time as `2026-11-25 16:48 UTC`, always UTC. Quoted, it can be [typed back](../quantities.md#times) as that minute.
A cell prints an age (`40s ago`, `3m ago`, `5h ago`, `12d ago`), or `never` for none.

## Source lines

`ls`, `du` and `patterns` begin table output with a source line before the header. `ls` and `du` also print it in `wide`.
The line says where the figures below it came from and when.
The two known source lines describe inventory and live reads.

For figures read from an inventory, print `Inventory as of
  2026-12-01 09:04 UTC · 29d ago`.
Use the time that inventory's listing ended, formatted as a time in a line.
Append its age in seconds, minutes, hours or days, rounded down.
A listing time in the future has age `0s ago`.
Take `listing.observed_at` for `ls` and `observed_at` for `du` and `patterns`.

Append ` (some rows are newer)` to the inventory line where a printed row draws on a later read (`du`).

In these table formats, `find --group-by` prints the inventory line above its values when both conditions hold.
Every group must add up the inventory of the same storage (`partition`).
The values must share one time, their `oldest_observed_at`.
It prints no source line otherwise.

| Live answer and output format | Source line using the read's end time in UTC |
|---|---|
| `ls` in `table` or `wide` | `Listed live at 14:32 UTC · one level` using `listing.observed_at` |
| `du` in `table` or `wide`, or `patterns` in `table` | `Listed live at 14:32 UTC` using `observed_at` |

Whenever the operation answers and its source line applies, print the line even when no rows follow and nothing else prints.
An answer with no row must never suggest that the folder is empty today.

`--no-header` omits the header row and keeps the source line.

`tsv` and JSON omit the source line.
By its [format rules](output-columns.md#tsv), `tsv` prints its header row and its rows.
JSON prints the answer, which holds the same facts (`listing`, `observed_at`).

A source the command line does not know prints `Source WORD as of ` and the time as a time in a line.

After a successful inventory answer from `du`, `patterns` or `ls`, when
the source line is at least seven days old and both streams go to the
same terminal, print one note on standard error. Give the same command
with `--refresh` if the target can be refreshed into the inventory in use.
Otherwise offer `--live` where supported, or the step that can obtain a
fresh listing. Omit the note
with JSON and TSV.

## Age of figures

Wherever a line says how old figures are, use the fixed words for their source.

For figures read from an inventory, print `Inventory as of` and the time its listing ended.
A folder or key prefix a refresh wrote into the inventory since has its newer figure there ([`refreshPath`](../api/refreshPath.md)).

For a listing read from storage for this one answer, use `Listed live`.
For the observation of a registered path, use `Path measured` with the time that read ended (`observation.observed_at`).

No line uses other words (`as
  listed`, `published`, `scanned`, `refreshed`).
Keep the capital wherever the words appear in a line.
The `Cost:` line of `show` has `storage only. Inventory
  as of` and the time.

Column headers keep their names.
REFRESHED heads the age column of `paths` and `find`, and OBSERVED that of `du`.

The write lines `Registered slug:path` and `Refreshed slug:path` give an age in one case alone, in their own words.
When the brackets hold what was read from an inventory, end them with `, from inventory `, that inventory's ID, ` of ` and its listing end time.
See [the reading source on a receipt](commands/register.md#the-reading-source).

After a live read, the write line states no age: the read was made by the command.

Incomplete figures keep their separate wording.
The lower-bound markers are `at least` and `≥`.
The warning says `the
  listing is not complete`.
The note says `N entries could not be
  read`.

## Notes and warnings

A note is one line on standard error that begins `note: `.
A warning begins `warning: `.
Either may be followed by steps, as an [error](errors.md#command-steps) is.

A list cut by `--limit` reports the cut in a note (`note: 100 of 2,310
  shown; --all for every row`).
Where the list's `total` is null, the note is `note: 100 shown, and there are more; --all for every row`.

| Format and message | What the CLI prints |
|---|---|
| `-o json`, any note or warning | Omit it. |
| `-o tsv`, note for a key whose values `--group-limit` cut ([`find`](commands/find.md)) or for a cut list | Keep the note. |
| `tsv`, any other note or warning | Omit it. |

## Fitting a terminal

When standard output is a terminal, fit a table to its width by cutting the middle of a long path (`tmp/…/runs/42`).
When standard output and standard error are both terminals, a count of rows follows the table on standard error.

When standard output and standard error share a terminal, put one empty line between the rows standard output printed and the first note or warning.

When standard output is a terminal, apply effects such as color and cutting to standard output.
When standard error is a terminal, apply terminal effects to `error:`, notes and warnings on standard error.
What a pipe or file receives does not depend on any terminal.

`--no-truncate` stops the cutting.
`NO_COLOR`, `--no-color` and `TERM=dumb` stop the color.

## Progress

Show progress when standard error is a terminal, whatever standard output is, except while printing arriving rows on terminal standard output.
Those rows are the progress.
Never show progress with `-o json`.

Write one line on standard error and overwrite it in place.
Remove it before anything else is written there and when the command ends.

A command that [waits for a listing](waiting-for-a-listing.md) shows progress under these conditions.

| Live read, with standard error on a terminal and no arriving rows on terminal standard output | Progress on standard error |
|---|---|
| Live `ls`, `du` or `patterns` in `tsv` or JSON | Omit progress. |
| Slow live `ls` in `table` or `wide` | Show the waiting line from the first request (`reading work:wide live`). |
| In-process live `du` or `patterns` in human output | Update one line about once a second. Drop whole fields from the right to fit the terminal. |
| In-process live `patterns` in human output while reading its temporary inventory | Change the phase from `listing` to `finding patterns`. |
| Live `du` or `patterns` over HTTP in human output | Use the fixed waiting line of live `ls`. |

An in-process progress line can read `listing · 1,204,880 entries · 48.6 GiB · 12.4s elapsed · 97,200 entries/s`. A live Bucket read also shows the number of API calls.

When progress is enabled for a list that takes time, `--all` shows progress from its first page, with the rows answered so far.
Include the list's `total` where a page gives one (`reading work:wide: 3,000 of
  50,000 rows`; `3,000 rows` where it is null).

The wording of the line is not part of the contract.

## Inventory tips.

| Successful live read of at least two seconds, with human output and both streams on the same terminal | Final note and steps on standard error |
|---|---|
| Unrecorded Bucket | Print `note: an inventory makes exploring URI faster`, then `to add the Bucket: varve storage add URI --anonymous` (append `--s3-region REGION` for S3), then `then use the slug printed by storage add: varve inventory create SLUG`. URI is the Bucket root and SLUG is a placeholder. |
| Filesystem with an inventory in use | Print `note: the inventory in use of SLUG answers faster`, then `to read it from that inventory: ` and the command without `--live` and `--max-duration`. |
| Recorded Bucket with an inventory in use | None. |
| Filesystem or recorded Bucket with no inventory in use | Print `note: an inventory makes exploring SLUG faster` and offer `varve inventory create SLUG`. |
| Filesystem `ls`, `du` or `patterns` with no inventory in use and a completed inventory available | Offer `varve inventory use ID` before the create step. |

Omit the tip in `json` or `tsv`, or when either stream is redirected.

## The step to see what is in a folder.

Two notes may begin with a step to see what is in a folder.
One is the note of [`paths`](commands/paths.md) for a folder under which nothing is registered.
The other is the `no paths registered yet` note specified by [`storage add`](commands/storage-add.md), whose folder is the storage's root.

When the storage has an inventory in use, the step is `to see what is in
it: varve ls TARGET`.
For TARGET, use the folder as the note's entry prints it.

When the storage has no inventory in use, use the first applicable of the last two steps for `no_inventory` from `ls`.
Keep the same words and storage conditions.
See [`errors`, `INVENTORY_REQUIRED` in the CLI contract](../../cli/errors/INVENTORY_REQUIRED.yaml).

1. With no inventory in use, use `to list this folder live: varve ls TARGET --live` where that step applies.
2. With no inventory in use and no applicable live step, use `to take an inventory: varve inventory create
SLUG` where that step applies.

Where neither applies, the note has no step to see what is in the folder and begins with its other step.
This happens for an S3 directory bucket and for a Filesystem of another machine when the storage has no inventory in use.
That other step is the same whatever the first one is.
