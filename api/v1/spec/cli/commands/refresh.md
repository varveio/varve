# varve refresh: rules

The five rules of [`refreshPath`](../../api/refreshPath-publication.md#what-a-read-publishes) decide which registered paths get new observations and which keep their own.
The command prints what the operation returns and replaces nothing itself.

## Refresh a root

A root is a whole storage, and its refresh does what [`inventory create`](inventory-create.md) does.
The server starts a listing or joins the one already on its way ([`createInventory`](../../api/createInventory.md)), or [the client lists the storage](../one-command-one-operation.md#the-listing-of-a-storage-on-the-client).

`--inventory`, `--max-entries`, `--max-duration` and `--require-full` on a root are a mistake, exit 2, with nothing listed.
The message names the first one given, in that order: `--max-entries applies only to paths below the storage root`.

## Refresh an unregistered path

For a folder or key prefix that is not registered, the command sends what was typed.
Before reading anything, the operation refuses --inventory, --max-entries and --max-duration with `INVALID_REQUEST`, exit 1, each with its own field.
It reads the folder live, and refuses it as it refuses a live read when the Filesystem is on another machine (`ON_OTHER_MACHINE`) or live listing is off (`INVENTORY_REQUIRED`).
The command itself refuses a [disk that is not found while `VARVE_MACHINE` is unset](../errors-paths.md#a-disk-that-is-not-found-while-varve_machine-is-unset) first (`STORAGE_UNREACHABLE`).
Without --require-full, a read that left something out publishes what it read: the answer is 200 and the exit code 0 ([the unregistered folder receipt](#the-unregistered-folder-receipt)).
With --require-full, such a read is `INCOMPLETE_COVERAGE`, exit 1, and nothing is written.
A read that left out something the inventory cannot record is `INCOMPLETE_COVERAGE`, exit 1, with the flag or without it.

With no inventory in use, with one that is not `refreshable` or that this read cannot be written into, and for a file, a key that does not end in `/` and is not [read as its key prefix](../targets-forms.md#a-bucket-path-without-its-final-slash), or a folder that is not there, the answer is `PATH_NOT_REGISTERED` with its steps, as for any path that is not registered.
See [*A folder that is not registered* in `refreshPath`](../../api/refreshPath-unregistered-folder.md#a-folder-that-is-not-registered) for the operation’s checks.

## Refresh a registered path

For a registered path the operation chooses where to read ([*Which source* in `refreshPath`](../../api/refreshPath-source.md#which-source)).
It measures the storage live or reads an inventory, and records what it found.
For a Filesystem of another machine it reads the inventory. Before asking for that, the command refuses a [disk that is not found while `VARVE_MACHINE` is unset](../errors-paths.md#a-disk-that-is-not-found-while-varve_machine-is-unset), since the answer would hide that the disk is missing.

The `--live` of `ls` only browses ([*The inventory first, and live by name*](../the-inventory-first-and-live-by-name.md)).
`varve refresh TARGET --live` is refused as `unknown flag --live`.

## Name an inventory

`--inventory INVENTORY` sends `inventory_id` without `source`.
The operation reads the named inventory ([*A listing named* in `refreshPath`](../../api/refreshPath-named-listing.md#a-listing-named)).
The command prints what any refresh of a path prints, by the [Refreshed](#the-refreshed-line), [Kept](#the-kept-line) and [unchanged descendants note](#the-unchanged-descendants-note) rules.

The operation refuses a path of a Bucket, with `details.field` `inventory_id`.

The command checks none of these three refusals (a path of a Bucket, [`INVENTORY_NOT_USABLE`](../../../cli/errors/INVENTORY_NOT_USABLE.yaml), [`INVENTORY_NOT_FOUND`](../../../cli/errors/INVENTORY_NOT_FOUND.yaml)), and each is exit 1.
The operation uses the last two errors for an inventory that cannot serve the path and an ID that names none, respectively.

## Report credentials sent over HTTP

When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note [`storage add`](storage-add.md#report-an-unencrypted-endpoint) prints for that Bucket.
Use the same words and step as `storage add`.
Print the note on standard error once for the endpoint in a run of varve, whether or not the command failed.

For such a Bucket, the command sends credentials for a live read of a path when it makes or tries the read.
That is, the answer's `source` is `live`, or the read failed, as with `STORAGE_UNREACHABLE`.
It also sends credentials for the listing of the whole Bucket that a root refresh starts or joins.

The command never prints the note when the Bucket is asked nothing.
This includes an inventory read or a refusal before any read.
Examples of such refusals are an unregistered path that the operation does not read and a live read of a Bucket whose live listing is off (`INVENTORY_REQUIRED`).

With --anonymous, or for a Bucket added with it, the command sends no credentials and prints no note.
With `-o json` it omits the note.

## The TSV row

| Answer | TSV row |
|---|---|
| 200 with a registered path | Use the `registered` columns of `paths --nearest` with `-o tsv`. Read `registration` with the observation it has now. |
| 200 with `registration` null, for an unregistered folder | Use `storage_id` and `path` from the request for TARGET, then `inventory_id`, `updated_count` and `unchanged_count` from the answer. |
| A root, listed by the server or by the client | Use the row of `inventory list` for the inventory, as `inventory create` prints it. |

The registered row does not distinguish a new observation from a retained one. With `-o json`, consult `unchanged`.

## The Refreshed line

For the named path's new observation in a 200 answer, use the [register receipt](register.md#the-registered-line) for `registration.observation`: ` (N files, SIZE)`, ` (SIZE)` or ` (absent)`, with `at least` before a lower bound.

| New observation for the named path in a 200 answer | Receipt |
|---|---|
| Its `source` is `inventory` | Include the inventory and listing end time, as in `Refreshed messy:loose (6 B, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)`. |
| Inventory absence under [publication rule 4 of `refreshPath`](../../api/refreshPath-publication.md#publication-rules) | `(absent)` takes the same suffix: `Refreshed messy:gone (absent, from inventory inv_d6jd41gfctc5g3p2m7j0 of 2026-11-26 23:10 UTC)`. |
| Live reading | Add nothing: `Refreshed messy:loose (absent)`. |

## The Kept line

In a 200 answer, the named path kept what it had when the first item of `unchanged` names it.
That list is in path order: each path precedes every path below it.
Print `Kept slug:path as it was: ` followed by that item's `reason` in words.

| Returned reason for the named path in a 200 answer | Text after the colon |
|---|---|
| `superseded` | `a later read has refreshed it` |
| `not_reached` | `nothing was found there, and the read left something out` |
| `registered_later` | `nothing was found there, and it was registered after the read began` |
| Unknown reason | The word itself. |

Use only the returned `reason`. Under [the publication rules](../../api/refreshPath-publication.md#publication-rules), `not_reached` precedes the test for a path registered after the read began, even for an omission elsewhere.
Print no count or size: any observation the path has is from another read. The exit code for this receipt is 0.

| Read and requested coverage | What the caller sees |
|---|---|
| `--max-duration` stopped a live read before it found anything at the named path | A 200 answer with `not_reached` prints the receipt only without `--require-full`. |
| With `--require-full`, any path would get a `truncated` observation or be kept as `not_reached` | [`refreshPath` refuses the read](../../api/refreshPath-publication.md#check-coverage-before-publishing). Print `INCOMPLETE_COVERAGE` as [`errors`](../errors.md) directs, with exit 1 and no `Kept` line. |
| With `--require-full`, the operation answers 200 and the named path is kept | Never print this receipt for `not_reached`. For `superseded` or `registered_later`, print the usual receipt. Neither reason refuses the request. |

## The replaced reading note

When a 200 answer has `replaced_full_observed_at`, print `the earlier complete reading of DATE was replaced by a partial one` once.
Use that member for DATE, formatted like a listing time on the `Refreshed` line, for example `2026-11-20 08:14 UTC`.
With `-o json`, print the answer as returned, including the member.

## The registration details

Use the `registration` in the 200 answer, with its current observation.
Under the receipt, print the [`show` details as register does](register.md#the-registration-details), without `Cost:`.

For example, `varve refresh work:atlas` prints `Refreshed work:atlas (3 files, 12.0 KiB on disk)`.
The returned `registration` supplies `Path: work:atlas`, `Registered:`, `Path measured:` with this read’s time, `Kind:`, `Coverage:`, `Files:`, `On disk:`, `Size:` and the other lines of `show`.
After `Kept slug:path as it was`, the lines show the observation the path kept.

## The unregistered folder receipt

Apply these rules when [`refreshPath`](../../api/refreshPath-unregistered-folder.md#a-folder-that-is-not-registered) answers 200 with `registration` null.

1. Print `Refreshed slug:path` and ` (N files, SIZE)` from `subtree`, as for a registered folder.
   Read the answer's `coverage` and `unread_entries_only` as those of an observation: put `at least` before N when `coverage` is `truncated` and `unread_entries_only` is absent ([*Unread entries*](../output-coverage.md#unread-entries)).
2. On the next line of standard output, print `N registered path(s) under it updated` using `updated_count`.
   When `updated_count` and `unchanged_count` are both 0, print `no registered path under it` instead.
3. Follow with the note for any paths below it that kept what they had.
4. When the answer has `unread_entries_only`, print the [unread note](../output-coverage.md#unread-entries) in its general form, once, with the reason below after it.
5. When `exclusions.nested_mount` is above 0, print the [note of other disks](../output-coverage.md#other-disks).

Print no `show` lines because the folder has no registration.
An answer without `coverage`, from an earlier server, prints as `full` did.

| `exclusions` beside `unread_entries_only` N | Reason after the unread note |
|---|---|
| `permission_denied` is N | ` (permission denied)` |
| `io_error` is N | ` (read errors)` |
| `permission_denied` and `io_error` are both above 0 and add up to N | ` (P permission denied, E read errors)`, with the two counts |
| Any other | Nothing. |

For example, `varve refresh work:notes/drafts` prints `Refreshed work:notes/drafts (3,933 files, 274.3 MiB on disk)` and then `1 registered path under it updated`.
A read that could not open two folders prints `Refreshed work:notes (5,120 files, 387.0 MiB on disk)` and `no registered path under it`.
On standard error it prints `note: 2 entries could not be read (permission denied)`.
The answer and the note name no path the read could not read.
The exit code is 0, even with no registered paths below the folder and with entries left unread.
With `-o json`, print the answer as returned and no note.

## The unchanged descendants note

For a 200 answer, print this note when at least one path below the named path kept its previous observation.
Print `N registered path(s) under it kept what they had`. Use `unchanged_count` for N, subtracting one if it includes the named path.

## The root receipt

Print the same one line as `inventory create`: [the inventory line](inventory-create.md#the-inventory-line) alone.
This is so when the server lists the storage, and when [the client listed the storage](../one-command-one-operation.md#the-listing-of-a-storage-on-the-client).
Print the notes of `inventory create` on standard error: the [count note](inventory-create.md#analysis-note) and the [retention note](inventory-create.md#retention-note).
