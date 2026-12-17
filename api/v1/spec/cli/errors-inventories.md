# Inventory errors

The refusal distinguishes an inventory the caller named from the one in use. Recovery also depends on what the storage can read.

## The unusable inventory sentence

For `inventory use`, begin with `INVENTORY_ID cannot be put in use: `. For `refresh --inventory`, begin with `INVENTORY_ID cannot be read here: `.

| Reason | Putting the inventory in use | Reading the named inventory |
|---|---|---|
| Another storage | `it lists another storage` | `it lists another storage` |
| Incomplete inventory | `it is not completed` | `it is not completed` |
| Unreadable listing | `its listing cannot be used as it is` | `its listing cannot be used as it is` |
| `not_one_filesystem` | `its listing was not kept to one filesystem` | |
| `index_limit` | `its listing's key indexes need more memory than a read keeps` | `its listing's key indexes need more memory than a read keeps` |
| `outside_prefix` | | `it lists SLUG:PREFIX, and PATH is not in that folder`. Print `details.scope_prefix` and `details.path` as TARGETs. |

| Read and reason | Sentence |
|---|---|
| Inventory in use: `refresh` without `--inventory`, `ls` or `du`; `unreadable` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing is gone, was replaced or cannot be opened` |
| Imported one-prefix inventory in use: `ls`, `du`, `summary` or `refresh` without `--inventory`; `outside_prefix` | `TARGET is not covered by the inventory in use (scope: SLUG:PREFIX)`. Print `details.path` and `details.scope_prefix` as TARGETs. Example: `error: work:lab-old is not covered by the inventory in use (scope: work:lab)`. Leave standard output empty and exit with code 1. Do not call the path missing. |
| Inventory in use: any read; `index_limit` | `the inventory in use for SLUG cannot be read (INVENTORY_ID): its listing's key indexes need more memory than a read keeps`. Print one step: `to use none: varve storage edit SLUG --no-inventory`. |
| `du` or `summary`; `multi_name_limit` | `the listing is readable, but this read reached its limit on files with several names` |

## Steps outside the inventory prefix

For `outside_prefix` on a read of the inventory in use (`ls`, `du`, `summary` or `refresh` without `--inventory`), the [local Filesystem live-read step](#the-live-read-outside-the-inventory-prefix) takes precedence.
Otherwise print these steps in order.

1. `to see what it covers: varve ls SLUG:PREFIX`. Print `details.scope_prefix` as a TARGET.
2. `to see the listings of SLUG: varve inventory list SLUG`.

Omit the three steps for an unreadable inventory in use: this listing is readable.
Neither of this pair applies to `refresh --inventory`, which reads a named inventory and keeps its own step.

## Steps to restore an unreadable listing

Print this non-command step last on every refusal for an unreadable inventory in use, whatever now occupies its `Location` from `varve inventory show INVENTORY_ID`.
Keep the inventory in use. Each read checks the [inventory in use](../../openapi/components/schemas/Storage.yaml) (`Storage.inventory_id`) anew.

| What the next read finds at the recorded location | Result |
|---|---|
| The recorded listing is readable and its manifest matches the recorded digest (`result.manifest_digest`) | Answer the same command from that listing. No one needs to put it in use again. |
| The listing is missing, unreadable, replaced, or has a changed manifest | Keep the same sentence and all three read-recovery steps. |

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
| Ordinary Bucket | Only with `live_listing` on. |
| S3 directory bucket | Never. |
| Filesystem | Only on the server’s own machine with `live_listing` on. |

## The summary entry limit sentence

Only `summary` receives this refusal. Use the [summary read limits](commands/summary-inventory.md#report-a-read-limit).

| Source | Sentence |
|---|---|
| Inventory | `summary reads at most N entries: TARGET holds more`. Print N from `details.limit_rows` with commas between thousands. Print TARGET as a TARGET. |
| Inventory, with `details.reason` | `summary does not read TARGET on request: it holds COUNT objects, more than N`. COUNT is `details.file_count` and N `details.limit_rows`, each with commas between thousands. |
| Live read | `summary reached its N-entry limit after counting FILES files and SIZE on disk`. Take FILES from `details.file_count` and SIZE from `details.allocated_bytes`. |

For example, `summary reads at most 1,000,000 entries: vaster: holds more`, and
`summary does not read vaster:runs/ on request: it holds 2,345,678 objects, more than 1,000,000`.

## The large path steps

A summary refused with `details.reason` (`getLayouts`, *A large path*)
prints these steps, in this order, and no other:

| Step | When |
|---|---|
| `to read it anyway, within 30 seconds: varve summary TARGET --read-large`, TARGET as typed | Always. |
| `to store its layouts: varve inventory count STORAGE`, STORAGE the storage slug | `not_registered` or `figures_not_counted`, on a server that is not read-only |
| `to list what it holds, a page at a time: varve ls TARGET` | `prefix_listing` |

A `reason` the command does not know gives the first step alone.

A typed target that names a secret prints the sentence alone, as the
other summary limits do.

## The usage file limit sentence

`du`, and `show` for its cost line, receive this refusal
(`getUsage`, *Stored figures*). Print TARGET as a TARGET and N from
`details.limit_files` with commas between thousands.

| Reason | Sentence |
|---|---|
| `figures_not_counted` | `TARGET holds more than N files, and its stored figures are not counted for the inventory in use and the paths registered now` |
| `needs_files` | `TARGET holds more than N files, and its stored figures do not answer this: a filter, a deeper tree and the largest items need each file` |
| `not_registered` | `TARGET is not sized: it holds more than N objects, and it is not registered`; where `details.exact` is false, which a server of this release never sends, `TARGET is not sized: it lies in a folder of more than N objects that is not registered` |

`du` gives `not_registered` as this refusal, exit 1, in every format: in
JSON a failed operation prints nothing on standard output
([*A failure in JSON*](output-formats.md#a-failure-in-json)), and the
exit code means the same in each format. `show` says it on its Cost
line: `not known: not sized, it holds more than N objects`. For
`needs_files` the Cost line is `not known: its stored figures leave some
of its folders unnamed`, and for `figures_not_counted` `not known: its
stored figures are not counted for the inventory in use and the paths
registered now; run varve inventory count STORAGE`, with the connection
flags the command was given, where that count is the [step that measures
the path](commands/find.md#the-step-that-measures-a-path), and without
`; run` and the command where there is none, as on a read-only server.
While an imported listing of one prefix is in use, the reason is
`prefix_listing`, of which the command knows no sentence: it prints the
server's message and no step, and `show` leaves its Cost line out with
the warning.

For example, `vaster: holds more than 100,000,000 files, and its stored figures are not counted for the inventory in use and the paths registered now`.

## The folder limit sentence

`du` receives `USAGE_FILE_LIMIT` with the reason `many_folders` where
its read would hold more folders than a read holds (`getUsage`,
*Stored figures*). Print TARGET as a TARGET and N from
`details.limit_folders` with commas between thousands.

| Request | Sentence |
|---|---|
| One level | `TARGET has more folders than a read holds, N at once` |
| `--depth` D above 1 | `TARGET has more folders within D levels than a read holds, N at once` |

Print only the steps that answer, in this order, each with the target
as typed and the flags `--live`, `--anonymous` and `--s3-region` as
typed:

1. Where the request asked for more than the table of one level, with
   `--depth` above 1, `--sort` other than `size` or `file_size`,
   `--query` or `--tag`, and not with `-o tsv`, `du` calls `getUsage`
   once more, at depth 1 with none of them
   ([*One read after a refusal*](one-command-one-operation.md#one-read-after-a-refusal)).
   Where it answers a folder, print `to see one level: varve du TARGET --depth 1`.
   Where that answer leaves N folders out (`children_left_out`), print
   instead `to see its K largest folders: varve du TARGET --depth 1`,
   K the folders it lists; and where the request was of one level,
   with a `--sort` other than `size` or `file_size` and no filter, add
   to the sentence `, and its stored figures name only its K largest
   folders, which cannot be put in name order` for `--sort name`, or
   `, and its stored figures name only its K largest folders, by size,
   not the first in the order asked` for another order.
2. `to list its folders by name: varve ls TARGET`; with `-o tsv`,
   `to list every folder by name: varve ls --all -o tsv TARGET`. A
   listing reads its folders a page at a time, whatever their number.
3. Where no step above it was printed but the listing step, without
   `-o tsv` and without a filter: `to see its totals alone: varve du TARGET --depth 0`.
   A depth of 0 holds no folder.

A TARGET whose credentials the output hides gets no step.

## The time limit sentence

When the command's own time limit ended the call, print
`COMMAND stopped at its time limit of LIMIT`, COMMAND as typed
from `varve` on and LIMIT as a Go duration (`1m0s`).

## The summary time limit sentence

Only `summary` receives this refusal. Follow the [summary read limits](commands/summary-inventory.md#report-a-read-limit).
Print `summary exceeded N seconds: TARGET holds at least COUNT entries`.

| Placeholder | Value |
|---|---|
| N | `details.limit_seconds` |
| TARGET | The target as a TARGET. |
| COUNT | `details.entries_read`, with commas between thousands. |

For example, `summary exceeded 30 seconds: vaster: holds at least 21,000,000 entries`.

## The smaller summary step

After a summary time limit, begin with `to summarize one folder of it: varve summary `.
Append TARGET as typed, followed by `FOLDER/`. For example, `varve summary vaster:FOLDER/`.
Use the same form as [the command to summarize a folder the rows say little of](commands/summary-details.md#build-the-command-for-a-folder).

## The single filesystem step

For `inventory use`, this step applies when the reason is `not_one_filesystem`.
For `inventory import`, it applies when `use_error` carries that reason.
Print `to use it: list SLUG again kept to one filesystem (swath list --one-file-system)`.

## The live read outside the inventory prefix

For `ls`, `du` or `summary` with reason `outside_prefix`, offer the same command with `--live` for a local Filesystem that allows live listing.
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

## The disabled live listing steps

For `live_listing_off`, offer these steps in order.

1. For a Filesystem with an inventory in use, print `to read it from its inventory: leave out --live`. This first step also applies to an explicit Bucket `ls --live`.
2. Offer `to allow live reads: varve storage edit SLUG --live-listing`.
