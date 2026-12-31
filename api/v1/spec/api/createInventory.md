# createInventory: rules

A listing has no time limit. No client waits on a timer for it.
The caller follows it with `getInventory` until `status` reaches one of the [four terminal statuses](#how-it-ends).

## Check the request

Apply these checks in order. The first failure decides the answer.

1. Check the form of the body (`INVALID_REQUEST`). Follow [*The first checks of a body*](request-checks.md#the-first-checks-of-a-body).
   Check its size, then that it is JSON, then for a member given twice at any depth.
   Last, check for a member the operation does not take and apply the rules of its schema (`anonymous` and `report` are mutually exclusive).
2. Look up the storage. If it does not exist, return `STORAGE_NOT_FOUND`.
3. If the caller gives `anonymous` for a Filesystem, return `INVALID_REQUEST` with `anonymous` as `details.field`.
   If the caller gives `report`:
   - Look up `report.format` in `listReportFormats` and require it to be server-supported (not local-only) and compatible with the target storage (`s3` for S3 Buckets, `gcs` for GCS Buckets). Refuse any other format or mismatch with `INVALID_REQUEST` (`details.field`: `report.format`).
   - Refuse a Bucket whose [`reader`](schemas/Storage.md#reader) is `client` with `INVALID_REQUEST` and `reason: client_reader`.
   - Derive storage-implied options (`bucket` for `gcs-insights`), refusing any conflicting caller value with `INVALID_REQUEST`.
   - Validate `report.location` and `report.options` under the fail-closed server policy (refusing local paths, `ClassLocal`, `ClassEndpoint`, `ClassCredentialRef`, `WritesStaging`, and versioned outputs). An option that is a size or a time is read in [the grammar of sizes and times](../quantities.md#options) and kept as whole bytes or an RFC 3339 time.
   - Authorize `report.location` against `--allow-import-from` (unless the server is its own client): manifest-based formats (`s3-inventory`, `gcs-inventory`) require `--allow-import-from` to authorize the whole report bucket (`s3://BUCKET` or `gs://BUCKET`) because inventory manifests reference data files across the report bucket; `s3-metadata` requires the bucket (`s3://BUCKET`); `gcs-insights` accepts `bq://PROJECT.DATASET` or project-wide `bq://PROJECT`. Also refuse reading an `s3://` or `gs://` report inside a `reader: client` Bucket (`reason: client_reader`).
   - If the format requires an external command-line tool (`tool.requirement: required`, such as `duckdb` for `s3-metadata`) that is not installed on the server, return 503 `UNAVAILABLE` (`reason: tool_unavailable`).
4. For a live listing (without `report`), refuse a Filesystem on a machine other than the server's with `ON_OTHER_MACHINE`.
   Refuse a Bucket whose [`reader`](schemas/Storage.md#reader) is `client` with `INVALID_REQUEST` and the reason `client_reader`: the client lists it and commits the listing ([`commitInventory`](commitInventory.md)).
   Refuse a Bucket whose protocol or any stored setting this server does not know with `STORAGE_NOT_LISTABLE`.
   See `refreshPath`, [*What the lister does not read*](refreshPath-buckets.md#what-the-lister-does-not-read).
   On any of these refusals, record nothing and start no listing.
5. If this check would return an inventory whose listing process has ended, [settle it first](#who-carries-the-listing).
   If the storage has an inventory `pending`, `running` or `canceling`:
   - Live listing + active live listing: return 200 with that inventory and `created: false`. Do not apply the request's settings to it.
   - Pinned report conversion (`s3-inventory`, `gcs-inventory`, or `s3-metadata` with `snapshot`) + active pinned report conversion with the exact same canonical `(format, location, effective_options)` key: return 200 with that inventory and `created: false`.
   - Every other combination (live listing vs active report conversion, report conversion vs active live listing, different pinned report conversion, or any unpinned report conversion such as `gcs-insights` or `s3-metadata` without `snapshot`): return 409 `INVENTORY_IN_PROGRESS` naming `storage_id` and `inventory_id`. So does an inventory that `commitInventory` is recording, whatever the request asks for.
6. If the server cannot reach a Filesystem, return `STORAGE_UNREACHABLE` with one of the reasons of [`UnreachableReason`](../../openapi/components/schemas/UnreachableReason.yaml).
7. For a Filesystem, inspect the storage's root on disk. If a symbolic link has replaced the root, return `INVALID_PATH`.
   No listing follows a link. This one would list what the link names as the Filesystem.
   If the root's path is not UTF-8, the listing cannot name it. Return `INVALID_REQUEST` with the parameter `storage` as `details.field` in that case.
   Either refusal records nothing and starts no listing. For `INVALID_PATH`, omit `path` from the details because the root is at fault.

Check 7 refuses nothing else about the root. Check 6 already refused an unreachable Filesystem.
After check 6 has passed, a root that disappears or becomes inaccessible before check 7 causes no additional refusal.
The listing is then started and ends as the lister finds it.
A request that joined a listing at check 5 skips the root inspection.

## When a Bucket listing fails

The server does not contact a Bucket before the answer, whichever its provider is.
A provider refusal shows up later as a `failed` inventory.
An S3 region redirect fails the inventory with reason `region_redirect` and the reported region in `details.region` when available.
Missing credentials on the server's machine also fail the inventory, with the reason `access_denied`.

An inventory also fails when the lister cannot list the Bucket. Each listing below ends `failed` with the reason `not_listable`. See `refreshPath`, [*What the lister does not read*](refreshPath-buckets.md#what-the-lister-does-not-read).

| Listing | When it fails |
|---|---|
| Azure container whose storage account does not say whether its namespace is flat or hierarchical, without the option `assume_flat` | Before the lister lists anything. |
| S3 directory bucket | Before the lister asks the provider anything or lists anything. |

Another attempt would end the same, so such an inventory is not `interrupted`.

## Pending, then running

The inventory is `pending` from the answer until its attempt begins.
Before the lister reads the storage for the first time, the inventory becomes `running`, with `attempt_started_at`.
The listing records how many entries the lister could not read, including any folder it could not open. It does not identify those entries.
The lister also records each folder that is the top of another mount.
For what an observation read from the listing then is, see [`InventoryResult.coverage`](schemas/InventoryResult.md#coverage) (`refreshPath`, [*What a read publishes*](refreshPath-publication.md#what-a-read-publishes), rule 3).

## How it ends

[`InventoryStatus`](../../openapi/components/schemas/InventoryStatus.yaml) lists the statuses. When the listing stops, settle the inventory by the first rule that applies.

1. If the listing wrote its whole result, record `completed`, even when someone asked for a cancel meanwhile.
   A listing that reached the end of the storage is whole although it could not read some entry. Its `result.coverage` is then `truncated`.
   For a managed report conversion, the converted listing must also carry recognized store-report provenance matching the requested `report.format`, with report-backed timestamps not more than 5 minutes ahead of the server's clock; otherwise the conversion fails instead of completing.
2. Otherwise, if someone asked for a cancel, record `canceled`.
3. Otherwise, if the listing stopped in a way another attempt can carry on from, record `interrupted` with `interruption_reason`. This includes the end of the process that made it. Managed report conversions cannot be resumed (`resumable: false`).
4. In every other case, record `failed` with `error`.

## One transaction settles it

One transaction writes the new status and `finished_at`, registers the inventory's folder and writes the tag `varve.inventory_status`.
See `updateStorage`, [*Varve's folders for inventories*](updateStorage.md).

For a `completed` inventory, the same transaction takes the following steps, subject to [the two exceptions for reads](#what-a-read-settles).
No reader or other request ever sees a partial settlement. A reader never sees the inventory `completed` while its own use and retention are still to come.

1. Write its `result`.
2. Put the completed inventory in use if possible, exactly as `updateStorage` with its `inventory_id` would ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).
   A completed managed report conversion carries the 48-hour report lag on `current_through` and never displaces a fresher inventory already in use: when the inventory in use has a newer `current_through`, settlement leaves it in use, records no `use_error`, and skips step 3.
   Putting it in use applies the five publication rules of `refreshPath` to every registered path of the storage. See [*What a read publishes*](refreshPath-publication.md#what-a-read-publishes).
   Read the figures from the listing before the transaction begins. Read the figures of a path registered since then before the transaction commits.
   Take the paths, the checks and the inventory the storage has in use from the record inside the transaction.
   A listing of no files does not replace one that has some. See [*Automatic use of an empty listing*](#automatic-use-of-an-empty-listing).
   If putting it in use is refused, write the inventory `completed` and not in use, with `use_error` saying why.
   On refusal the storage keeps the inventory it had and the transaction skips step 3.
3. If step 2 put the completed inventory in use and this settlement is not a read, apply retention.
   Read the storage's setting ([`Storage.inventory_retention`](schemas/Storage.md#inventory_retention)) from the record inside the transaction. The default is `two`.

Step 3 considers the listings of the whole storage whose [`origin`](schemas/Inventory.md#origin) is `server` or `client`: those the server made and those a client made ([`commitInventory`](commitInventory.md)). Delete each selected inventory as `deleteInventory` deletes one.

| Setting at step 3 | Which of this storage's ended whole-storage listings of those two origins does step 3 delete? |
|---|---|
| `two` | Keep the one in use. Delete every other listing in this set except the inventory step 2 took out of use if that inventory is not imported. |
| `latest` | Keep the one in use alone. Delete every other listing in the set, including the one step 2 took out of use when it is not imported. |
| `all` | Delete nothing. |

Retention never deletes an imported inventory, whatever the setting.
Only `commitInventory` for a listing of `origin` `client` also triggers it, for the inventories of that origin, when it puts a listing in use. Neither `updateStorage` nor a commit of `origin` `imported` triggers it.
A change of setting deletes nothing. The new setting applies from the next settlement on.

The server that settled the inventory names those step 3 deleted in the inventory's `deleted_inventory_ids`, until it stops. The record does not keep them, so the member is null from then on.

After the transaction commits, delete the files of inventories that retention deleted, as `deleteInventory` specifies.
A command line that is its own server exits only after that deletion.
Through a server, those files may remain for a moment after the inventory reads `completed`.

## Who carries the listing

The server carries the listing. A command line with no server is its own server.
There the listing lives as long as the command, which waits for the inventory to end.
Interrupting that command while it waits stops its listing, which then ends `interrupted`.

An inventory is active only while a process carries its listing.
When that process ends, however it ends, the listing has stopped.
The first operation that would otherwise meet it as active settles it under [the four terminal rules](#how-it-ends).
It applies [the settlement transaction](#one-transaction-settles-it), with [the exceptions for reads](#what-a-read-settles) only when that operation is getInventory or listInventories.

Every operation that returns an inventory or a list of inventories settles a stopped listing it would otherwise meet as active.
Every operation that asks whether a storage is being listed or whether an inventory is `completed` settles such a listing before it asks.
Apply this rule here at check 5, and on a refresh that names its listing (`refreshPath`).
It also applies to `refreshMachine`, `resumeInventory`, `cancelInventory`, `deleteInventory`, `removeStorage` and `updateStorage` with `inventory_id`.

No reader sees as active an inventory that nothing is listing any more.
No request receives `INVENTORY_ACTIVE` because of such an inventory.
The server's method for detecting another process that still carries a listing is outside this contract.
The server is never wrong about a process that has ended.

## Automatic use of an empty listing

The folder a disk was mounted over lists as an empty disk. So a listing whose `file_count` is 0 is never put in use by itself in place of an inventory that lists a file, or whose number of files is not known.
This holds for a listing that completes and for one committed (`commitInventory`), of any storage, whatever its marker.
A file inside one of the [folders that systems make at the top of a disk](refreshPath-publication.md#the-whole-storage-is-empty) does not count: a listing of a whole Filesystem that has no other file is held to this rule as one whose `file_count` is 0. It still records those files, and one like it in use is replaced.
Write it `completed` and not in use, with the `use_error` `INVENTORY_NOT_USABLE` and the reason `empty_listing`. The storage keeps the inventory it had, and nothing is deleted.
`updateStorage` with its `inventory_id` confirms it and puts it in use.
A refresh of one path is held to the same rule ([*The whole storage is empty*](refreshPath-publication.md#the-whole-storage-is-empty)).

## What a read settles

`getInventory` and `listInventories` settle only what they would answer.
A read-only server settles nothing (`Server`, *A read-only server* in spec/api/schemas/Server.md).
`getInventory` settles the inventory it names. It settles nothing when the record holds no inventory of that ID.
`listInventories` settles the inventories of the storage it names, or of every storage without `storage`, before it filters, counts and pages.

Both reads follow [the settlement transaction](#one-transaction-settles-it) with two exceptions.
Neither read deletes anything, whatever [`Storage.inventory_retention`](schemas/Storage.md#inventory_retention) says. Both skip retention (step 3). Every other inventory of the storage stays, with its files.
Of the two reads, only `getInventory`, which names the inventory, puts it in use (step 2).

When `listInventories` settles a completed listing of the whole storage, it writes the inventory `completed` and not in use.
It records `use_error` with `INVENTORY_NOT_USABLE` and the reason `settled_by_list`.
The storage keeps the inventory it had. A caller can put the listing in use through `updateStorage` with its `inventory_id`.

No later settlement applies the retention that such a read skipped.
The next settlement of another listing of the storage applies retention as ever.

## Attempts

`resumeInventory` starts another attempt of an `interrupted` inventory in the same folder and under the same ID.
If the folder holds a usable checkpoint, the attempt carries on from the checkpoint the lister left there. It keeps what the attempts before it listed.
Otherwise it lists the storage from the beginning and keeps nothing from the earlier attempts.
Either way, the whole result is one listing of all the inventory lists.

Its `listing_started_at` is the beginning of the earliest attempt from which the result keeps anything.
If every attempt carried on, use the first attempt's start. Otherwise use the start of the last attempt that began anew.
Its `listing_finished_at` is the end of the last attempt.
The `refreshPath` rule that protects a path from being called `absent` always counts from before the oldest thing the listing holds was read.
