# varve inventory create: rules

- When the storage is being listed, the command joins that listing and waits
  for it unless `--no-wait` was given.

- The command lists the storage itself and [sends the listing](../sending-a-listing.md) in two cases: a disk of another machine than the server's, on that machine, and a Bucket read by the client.
  The server lists every other storage.

- When the command sends a Bucket's credentials to an endpoint whose scheme is `http`, it prints the note `storage add` prints for that Bucket, in the same words and with the same step (`storage add`), on standard error: once for the endpoint in a run of varve, and whether or not the command failed. It sends them when the operation started a listing of the Bucket or joined one on its way, with --no-wait as without. It is never printed when the Bucket is asked nothing: not when the operation refuses the command and no listing is started or joined. Nor is it printed for a listing made without credentials, which --anonymous asks for, a Bucket added with --anonymous always has, and the inventory's `anonymous` says, nor with `-o json`

## A listing the command sends

The command waits for the whole listing, and then until the server has read it. `--no-wait` is refused with `INVALID_REQUEST`, exit 1, before anything is listed.
It prints [the inventory line](#the-inventory-line) and the notes and errors of this page, as for a listing the server made.
It exits 1 when the inventory was not put in use.
[How the files travel](../sending-a-listing.md#choose-how-the-files-travel), and [each refusal with its exit code](../sending-a-listing.md#refusals), are the same for every command that sends a listing.

## The TSV row

Use the row of `inventory list` for the inventory selected by the [waiting rules](../waiting-for-a-listing.md#when-to-stop-polling).
After a wait, use the inventory the command waited for. With [--no-wait](../waiting-for-a-listing.md#return-before-the-listing-ends), use the inventory the operation returned.

## The inventory line

Print one line, the same whether the server or [the client](../one-command-one-operation.md#the-listing-of-a-storage-on-the-client) listed the storage.
`inventory show ID` prints the inventory's details.

1. Print the ID, a space and the inventory's `status`.
2. For `completed`, append ` (N files, SIZE)` from `result`. For a Filesystem, use [space on disk with the suffix ` on disk`](../output-human.md#read-a-byte-figure).
3. Apply the [write receipt rule for `at least N files`](../output-human.md#lower-bounds) to `truncated` coverage and [its exception for `result.unread_entries_only`](../output-coverage.md#unread-entries).
4. When `in_use` is true, append `, in use` after any figures.

## The deletion line

In table format, when `deleted_inventory_ids` is not empty, print after the inventory line `Deleted N older inventories, by the retention setting: ` and their IDs, separated by `, `. For one, `Deleted 1 older inventory, by the retention setting: ID`.
Print at most the first ten IDs, then ` and N more`. JSON has them all.
`tsv` has the row of the inventory alone and says nothing of what was deleted: a script that needs it reads `deleted_inventory_ids` with `-o json`.
`inventory resume`, `refresh` of a root and `inventory import` print the same line. `machine refresh` prints it under the item's line, after the same slug and `: `.

## Analysis note

In table format, after a wait, or a listing sent, that put a listing of a whole Bucket in use, print on standard error, before the retention note, `note: grouped totals of SLUG need an inventory analysis of the inventory now in use` and the step `to store its totals: varve inventory analyze SLUG`.
Putting the listing in use cleared the Bucket's stored totals, which only an inventory analysis stores again ([`analyzeInventory`](../../api/analyzeInventory.md#when-stored-totals-are-cleared)).

## Retention note

After a successful wait in table format, check the storage's policy if the inventory is a managed whole-storage listing.
Read [`Storage.inventory_retention`](../../api/schemas/Storage.md#inventory_retention) and the slug together after the wait.
Give this read a two-second deadline. If it fails or the setting is unknown, omit the note.

| Setting | Line on standard error |
|---|---|
| `two` | `note: SLUG keeps this listing and the one it replaced, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit SLUG --inventory-retention all` |
| `latest` | `note: SLUG keeps only this listing, and deletes the other whole-storage listings Varve made that have ended. To keep every listing: varve storage edit SLUG --inventory-retention all` |
| `all` | Omit the note. |

Use the storage ID for `SLUG` when the storage has no slug.
Include any [connection flags](../errors.md#command-steps) the user supplied in the printed command.
If the command cannot be printed for the current shell, omit the note.
The note says what the setting does. [The deletion line](#the-deletion-line) says what it did.

## Listing errors

| Outcome | Error after the inventory line |
|---|---|
| Inventory ended `failed` | Print `the listing of SLUG failed: ` and `error.message`. For `region_redirect`, add the [region repair step](../errors-storage.md#the-unreachable-storage-sentence). When `error.details` has `setting`, add the step `to see what it takes: varve help environment`. |
| Inventory ended `interrupted` | Print `the listing of SLUG was interrupted: ` and [why](#why-a-listing-was-interrupted). When `resumable` is true, add the step `to carry it on: varve inventory resume ID`. |
| Inventory completed but was not put in use | Print `ID was not put in use: ` and `use_error.message`. For the reason `empty_listing`, add the step `to put it in use: varve inventory use ID`. |

## Why a listing was interrupted

| `interruption_reason` | Words |
|---|---|
| `stopped` | `it was stopped` |
| `folder_in_use` | `another listing held its folder` |
| `network` | `it could not reach the storage over the network` |
| `timeout` | `it timed out` |
| `disk` | `the disk ran out of space` |
| `configuration` | `its configuration did not work` |
| `process_lost` | `the process that made it ended` |
| `unknown` | `Varve could not tell why` |

For `network` and storage whose `protocol` is `hdfs`, the words are `it could not reach a NameNode that VARVE_HDFS_NAMENODES names`.
A resume asks the NameNodes the listing began with.
The resume step then begins `to carry it on once that NameNode answers: `, and the step `to list it again after changing the setting: varve inventory create SLUG` follows it.

For `unknown`, here and as the `reason` of a `failed` inventory, add the step `the lister's log: PATH` first.
PATH is the log of the inventory's last attempt: its `location` with `.ATTEMPT.log` after it.
Leave the step out when that file is not on this machine or is empty.
