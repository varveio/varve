# Inventory errors

The refusal distinguishes an inventory the caller named from the one in use. Recovery also depends on what the storage can read.

## The unusable inventory sentence

For `inventory use`, begin with `INVENTORY_ID cannot be put in use: `. For `refresh --inventory`, begin with `INVENTORY_ID cannot be read here: `.

| Reason | Putting the inventory in use | Reading the named inventory |
|---|---|---|
| Another storage | `it lists another storage` | `it lists another storage` |
| Incomplete inventory | `it is not completed` | `it is not completed` |
| Unreadable listing | `its listing cannot be used as it is` | `its listing cannot be used as it is` |
| Unreadable listing with `cause` `client_reader` | `its listing is in BUCKET, which only the client reads` | `its listing is in BUCKET, which only the client reads` |
| Unreadable listing with `cause` `incomplete` | `its listing ended before it covered the storage` | `its listing ended before it covered the storage` |
| Unreadable listing with `cause` `unread_entries` | `its listing could not read every entry of the storage` | |
| `not_one_filesystem` | `its listing was not kept to one filesystem` | |
| `index_too_large` | `its listing's key indexes need more memory than a read keeps` | `its listing's key indexes need more memory than a read keeps` |
| `outside_prefix` | | `it lists SLUG:PREFIX, and PATH is not in that folder`. Print `details.scope_prefix` and `details.path` as TARGETs. |

| Read and reason | Sentence |
|---|---|
| Inventory in use: `refresh` without `--inventory`, `ls` or `du`; `unreadable` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing is gone, was replaced or cannot be opened` |
| The same, with `cause` `client_reader` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing is in BUCKET, which only the client reads` |
| The same, with `cause` `incomplete` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing ended before it covered the storage` |
| The same, with `cause` `unread_entries` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing could not read every entry of the storage` |
| Imported one-prefix inventory in use: `ls`, `du`, `patterns` or `refresh` without `--inventory`; `outside_prefix` | `TARGET is not covered by the inventory in use (scope: SLUG:PREFIX)`. Print `details.path` and `details.scope_prefix` as TARGETs. Example: `error: work:lab-old is not covered by the inventory in use (scope: work:lab)`. Leave standard output empty and exit with code 1. Do not call the path missing. |
| Inventory in use: any read; `index_too_large` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing's key indexes need more memory than a read keeps`. Print one step: `to use none: varve storage edit SLUG --no-inventory`. |
| `du` or `patterns`; `multi_name_limit` | `the listing is readable, but this read reached its limit on files with several names` |

In a `use_error`, the reason `empty_listing` means that a listing without a file would have replaced one with files. The sentence is `ID was not put in use: it lists no files, and the inventory in use has some`. When its `file_count` is above 0, all its files are in folders that systems make, and `no files` is `no files of your own`. The last step is `if its files are gone: varve inventory use ID`, which confirms it. Before it, for a Filesystem, print `if its disk is not mounted at PATH: mount it, then run the command again`.

## A refresh that found no files

Reason `empty_listing` on any command that refreshes one path: the read found no file where the inventory in use has some ([*The whole storage is empty*](../api/refreshPath-publication.md#the-whole-storage-is-empty)). Print `TARGET was not refreshed: no files were found, and the inventory in use for SLUG has some`, TARGET from `details.path`. With `details.unread_path`, `no files were found` is followed by ` (UNREAD could not be read)`, UNREAD being that path as a target. Then print these steps:

1. For a Filesystem, `if its disk is not mounted at PATH: mount it, then run the command again`.
2. With `details.unread_path`, `if UNREAD holds files: run Varve as a user that can read it`.
3. `if its files are gone: varve inventory create SLUG`. That listing is not put in use by itself, and its own step confirms it.

## Steps outside the inventory prefix

For `outside_prefix` on a read of the inventory in use (`ls`, `du`, `patterns` or `refresh` without `--inventory`), the [local Filesystem live-read step](#the-live-read-outside-the-inventory-prefix) takes precedence.
Otherwise print these steps in order.

1. `to see what it covers: varve ls SLUG:PREFIX`. Print `details.scope_prefix` as a TARGET.
2. `to see the listings of SLUG: varve inventory list SLUG`.

Omit the three steps for an unreadable inventory in use: this listing is readable.
Neither of this pair applies to `refresh --inventory`, which reads a named inventory and keeps its own step.

## A listing in a Bucket only the client reads

With `cause` `client_reader`, the files are where they were, and the server may not read them.
BUCKET is the slug of `details.bucket_storage_id`. Print these steps in order, and no other.

1. `to let the server read it: varve storage edit BUCKET --reader server`.
2. `to import a copy: download the listing, then varve inventory import SLUG FOLDER`, FOLDER left as that word.
3. `to use another inventory: varve inventory list SLUG`.

## Steps to restore an unreadable listing

These steps are for every cause but `client_reader`. With `cause` `incomplete` or `unread_entries`, print [the steps for a listing that lacks entries](#steps-for-a-listing-that-lacks-entries).

For a Filesystem of another machine, the first step is `to list it anew on MACHINE: varve inventory create SLUG`, with the slug of the disk's machine: run there, the command lists the disk and sends the listing ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)).
Print this non-command step last on every refusal for an unreadable inventory in use, whatever now occupies its `Location` from `varve inventory show INVENTORY_ID`.
Keep the inventory in use. Each read checks the [inventory in use](../../openapi/components/schemas/Storage.yaml) (`Storage.inventory_id`) anew.

| What the next read finds at the recorded location | Result |
|---|---|
| The recorded listing is readable and its manifest matches the recorded digest (`result.manifest_digest`) | Answer the same command from that listing. No one needs to put it in use again. |
| The listing is missing, unreadable, replaced, or has a changed manifest | Keep the same sentence and all three read-recovery steps. |

## Steps for a listing that lacks entries

With `cause` `incomplete` or `unread_entries`, no read can use the listing, wherever its files are. Varve puts no such listing in use, but a record may already have one. Print these steps in order.

1. `to list it anew: varve inventory create SLUG`, with ` on MACHINE` for a Filesystem of another machine, as [for an unreadable listing](#steps-to-restore-an-unreadable-listing).
2. `to use a complete listing: find its ID with varve inventory list SLUG, then varve inventory use ID`, ID left as that word.
3. `to use none: varve storage edit SLUG --no-inventory`.

## Steps with no inventory in use

For `no_inventory`, consider the three steps in order.

1. Offer the [registered-paths step](#the-registered-paths-step) for `ls` alone, whatever the storage.
2. Offer the [live-listing step](#the-live-listing-step) only where its command would run.
3. Offer the [inventory creation step](#the-inventory-creation-step) only where its command would run.

Test the last two steps independently. Print both, one or neither according to which commands would run.
A read-only server (`Server.read_only`) runs neither, so print neither through one.
An [S3 directory bucket](../api/refreshPath-buckets.md#s3-directory-buckets) has a name ending in `--x-s3` (`refreshPath`).
Neither of the last two applies, whatever its `live_listing`: listing any level live gives `STORAGE_NOT_LISTABLE`, and a listing started by `inventory create` ends `failed`.
Such a Bucket requires an imported inventory (`inventory import`). For this Bucket, print only the first step with `ls` and no step with other commands.

## The live listing step

For `no_inventory`, only `ls` prints `to list this folder live: varve ls TARGET --live`. TARGET is the folder asked for, printed as a TARGET as in the registered-paths step.

| Storage | Print the step? |
|---|---|
| Ordinary Bucket | Only with `live_listing` on, and never for a Bucket [read on the client](one-command-one-operation.md#reading-storage-on-the-client-or-the-server). |
| S3 directory bucket | Never. |
| Filesystem | Only on the server’s own machine with `live_listing` on. |

## The patterns entry limit sentence

Only `patterns` receives this refusal. Use the [patterns read limits](commands/patterns-inventory.md#report-a-read-limit).

| Source | Sentence |
|---|---|
| Inventory | `varve patterns reads at most N entries: TARGET holds more`. Print N from `details.limit_entries` with commas between thousands. Print TARGET as a TARGET. |
| Inventory, with `details.reason` | `finding the patterns of TARGET means reading COUNT objects, more than the N read on request`. COUNT is `details.file_count` and N `details.limit_entries`, each with commas between thousands. |
| Live read | `varve patterns reached its N-entry limit after counting FILES files and SIZE on disk`. Take FILES from `details.file_count` and SIZE from `details.allocated_bytes`. |

For example, `varve patterns reads at most 1,000,000 entries: vaster: holds more`, and
`finding the patterns of vaster:runs/ means reading 2,345,678 objects, more than the 1,000,000 read on request`.

## The large path steps

A read of patterns refused with `details.reason` (`getPathPatterns`, *A large path*)
prints these steps, in this order, and no other:

| Step | When |
|---|---|
| `to read it anyway, within 30 seconds: varve patterns TARGET --read-large`, TARGET as typed | Always. |
| `to see its folders by size: varve du TARGET --depth 1`, TARGET as typed | COUNT is at most 100,000,000, or 5,000,000 on a read-only server: what a usage report reads on request. |
| `to store its patterns: varve inventory analyze STORAGE`, STORAGE the storage slug | `not_registered` or `not_analyzed`, on a server that is not read-only |
| `if they are still not stored: varve register TARGET`, TARGET as typed | `not_registered`, on a server that is not read-only: an analysis of a truncated inventory registers no folder by its objects |
| `to list what it holds, a page at a time: varve ls TARGET` | `prefix_listing` |

A `reason` the command does not know gives only the first two steps, the second under its condition above.

A typed target that names a secret prints the sentence alone, as the
other patterns limits do.

## The usage read limit sentence

`du`, and `show` for its cost line, receive this refusal
(`getUsage`, *Stored totals*). Print TARGET as a TARGET and N from
`details.limit_files` with commas between thousands.

| Reason | Sentence |
|---|---|
| `not_analyzed` | `TARGET holds more than N files, and it has no stored totals for the inventory in use and the paths registered now` |
| `detail_not_stored` | `TARGET holds more than N files, and its stored totals do not answer this: a filter, a deeper tree, the largest items and some orders need each file` |
| `not_registered` | `TARGET has no stored totals: it holds more than N objects, and it is not registered` |

`du` gives `not_registered` as this refusal, exit 1, in every format: in
JSON a failed operation prints nothing on standard output
([*A failure in JSON*](output-formats.md#a-failure-in-json)), and the
exit code means the same in each format. `show` says it on its Cost
line: `not known: no stored totals, it holds more than N objects`. For
`not_analyzed` the Cost line is `not known: it has no
stored totals for the inventory in use and the paths registered now; run
varve inventory analyze STORAGE`, with the connection flags the command
was given. The command is advice: the analysis stores the totals the
answer says are missing. On a read-only server the line
ends before `; run`.
While an imported listing of one prefix is in use, the reason is
`prefix_listing`, of which the command knows no sentence: it prints the
server's message and no step, and `show` leaves its Cost line out with
the warning.

For example, `vaster: holds more than 100,000,000 files, and it has no stored totals for the inventory in use and the paths registered now`.

## The folder limit sentence

`du` receives `USAGE_READ_LIMIT` with the reason `many_folders` where
its read would hold more folders than a read holds (`getUsage`,
*Stored totals*). Print TARGET as a TARGET and N from
`details.limit_folders` with commas between thousands.

| Request | Sentence |
|---|---|
| One level | `TARGET has more folders than a read holds, N at once` |
| `--depth` D above 1 | `TARGET has more folders within D levels than a read holds, N at once` |

Print the steps that answer whatever the folders hold, in this order,
each with the target as typed and the flags `--live`, `--anonymous` and
`--s3-region` as typed:

1. `to list its folders by name: varve ls TARGET`; with `-o tsv`,
   `to list every folder by name: varve ls --all -o tsv TARGET`. A
   listing reads its folders a page at a time, whatever their number.
2. Without `-o tsv` and without a filter: `to see its totals alone: varve du TARGET --depth 0`.
   A depth of 0 holds no folder.

A TARGET whose credentials the output hides gets no step.

## The time limit sentence

When the command's own time limit ended the call, print
`COMMAND stopped at its time limit of LIMIT`, COMMAND as typed
from `varve` on and LIMIT as a Go duration (`1m0s`).

## The patterns time limit sentence

Only `patterns` receives this refusal. Follow the [patterns read limits](commands/patterns-inventory.md#report-a-read-limit).
Print `varve patterns exceeded N seconds: TARGET holds at least COUNT entries`.

| Placeholder | Value |
|---|---|
| N | `details.limit_seconds` |
| TARGET | The target as a TARGET. |
| COUNT | `details.entries_read`, with commas between thousands. |

For example, `varve patterns exceeded 30 seconds: vaster: holds at least 21,000,000 entries`.

## The smaller patterns step

After a patterns time limit, begin with `to find the patterns of one folder of it: varve patterns `.
Append TARGET as typed, followed by `FOLDER/`. For example, `varve patterns vaster:FOLDER/`.
Use the same form as [the command for a folder the rows say little of](commands/patterns-details.md#build-the-command-for-a-folder).

## The single filesystem step

For `inventory use`, this step applies when the reason is `not_one_filesystem`.
For `inventory import`, and for `inventory create` and `refresh` of a root that [send a listing](sending-a-listing.md), it applies when `use_error` carries that reason.
Print `to use it: list SLUG again kept to one filesystem (swath list --one-file-system)`.

For `inventory import` refused with `INVALID_INVENTORY` whose `cause` is `not_one_filesystem`, print `to import it: list the folder again kept to one filesystem (swath list --one-file-system)`.

## The live read outside the inventory prefix

For `ls`, `du` or `patterns` with reason `outside_prefix`, offer the same command with `--live` for a local Filesystem that allows live listing.
See the [order of recovery steps](#steps-outside-the-inventory-prefix).

## The named inventory step

For `refresh --inventory`, whatever the reason for the refusal, print `to see the listings of SLUG: varve inventory list SLUG`.
SLUG is the storage of the target as typed.
Omit the three steps for an unreadable inventory in use.

## The missing inventory sentence

| Reason | Command | Sentence |
|---|---|---|
| `no_inventory` | Any command returning this reason | `SLUG has no inventory in use` |
| `live_listing_off` | Any command returning this reason | `SLUG is not read live` |

## The registered paths step

For `no_inventory`, apply the [first step for a missing inventory](#steps-with-no-inventory-in-use).
Only `ls` prints `to list the registered paths at or under this folder: varve paths TARGET`.
Print the requested folder as a TARGET, for example `work:` or `work:atlas/runs`.
This step applies to every storage because `paths` reads only the record.

## The inventory creation step

For `no_inventory`, every command considers `to take an inventory: varve inventory create SLUG`.
Offer the step for every Bucket except an [S3 directory bucket](#steps-with-no-inventory-in-use).
For a Filesystem, offer the step only on the server’s own machine. Only that machine lists its disk (`ON_OTHER_MACHINE`).
For a Filesystem of another machine, print in its place `to list it on MACHINE: varve inventory create SLUG`, with the slug of the disk's machine, as it runs there ([*Reading storage on the client or the server*](one-command-one-operation.md#reading-storage-on-the-client-or-the-server)), unless the server is read-only. For `refresh`, print `to run it on MACHINE: ` and the command as it was typed, its TARGET written as `SLUG:path`. Print no live-listing step then.

## The disabled live listing steps

For `live_listing_off`, offer these steps in order.

1. For a Filesystem with an inventory in use, print `to read it from its inventory: leave out --live`. This first step also applies to an explicit Bucket `ls --live`.
2. Offer `to allow live reads: varve storage edit SLUG --live-listing`.
