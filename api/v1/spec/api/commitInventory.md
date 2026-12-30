# commitInventory: rules

Record a Swath listing (`manifest.json` and the parts it names) as an inventory of the storage.
The listing sits either at a [drop-off](reserveDropOff.md) or already in an object store the server is set up to read.
The server checks the listing, copies one at a drop-off into its record, and keeps one in an object store in place.

For imported listings of a single Filesystem folder or Bucket key prefix, see [commitInventory-prefix.md](commitInventory-prefix.md).

## What a client may name

A request gives exactly one of `handle` and `location`.

| Member | What it names | `origin` | [`manifest_digest`](reserveDropOff.md#the-digest-of-the-manifest) |
|---|---|---|---|
| `handle` | The drop-off where a client put the listing. | The one it was reserved with. | Required. |
| `location` | An object-store key prefix (`s3://BUCKET/PREFIX`, `gs://BUCKET/PREFIX`, or `az://ACCOUNT/CONTAINER/PREFIX`). | `imported` | Optional. Without it, any manifest there is taken. |

The server reads a `location` with the credentials, region, and endpoint on its machine (for `az://`, Entra ID via the Azure SDK default chain). Local folders always go through a drop-off.

| Server | Allowed `location` prefixes |
|---|---|
| `varve serve --allow-import-from PREFIX` | `PREFIX` and prefixes under it (whole `/` components). |
| Any other `varve serve` | None. |
| Direct CLI (no endpoint) and `varve ui` | Any. |

Refusal of `location` before reading anything:

- Malformed URI, non-object-store scheme, query, fragment, credential, or port: `INVALID_REQUEST`, `field: location`, no `reason`.
- Outside allowed prefixes: `INVALID_REQUEST`, `field: location`, `reason: location_not_allowed`.
- Inside a recorded Bucket whose [`reader`](schemas/Storage.md#reader) is `client` (on `varve serve`): `INVALID_REQUEST`, `field: location`, `reason: client_reader`, `storage_id`.

## The order of the checks

The first failing check decides the answer. A read-only server refuses with `READ_ONLY` before any check ([`Server`](schemas/Server.md#a-read-only-server)).

1. [Body form](request-checks.md#the-first-checks-of-a-body) (`INVALID_REQUEST`). Reject U+0000 in `imported_from` (`field: imported_from`), both or neither of `handle` and `location` (`field: location`), `handle` without `manifest_digest` (`field: manifest_digest`), and `imported_from` beside `location` (`field: imported_from`).
2. Storage lookup (`STORAGE_NOT_FOUND`).
3. Handle check ([`handle_not_valid`](reserveDropOff.md#the-handle)), including refusing a handle reserved with `plan_token`, or `location` check above.
4. Repeat of a handle that already committed an inventory: answer [the repeat](#a-repeat-is-safe).
5. `imported_from` with a handle reserved for `origin: client`: `INVALID_REQUEST`, `field: imported_from`.
6. Storage accepts this `origin` ([*Who may send a listing*](reserveDropOff.md#who-may-send-a-listing)).
7. Server admission (`UNAVAILABLE`, 503): the server is at its concurrent commit and patch completion limit, or the drop-off is busy with another commit or upload.
8. [Check the listing](#check-the-listing) (`INVALID_INVENTORY`).
9. For a `location`, check for an existing inventory of [the same place and manifest](#a-repeat-is-safe).

Checks 2 and 6 repeat in the transaction that records the inventory. A second transaction puts it in use.
Exceeding server staging capacity or disk space returns `UNAVAILABLE`.
Any refusal before the inventory is recorded leaves no inventory and no copy, and leaves the drop-off handle usable until it expires.

## Check the listing

For a drop-off, the server copies and checks the manifest first, copies parts only if the manifest passes, and checks parts and rows on its copy.
For a `location`, it checks each object in place at the first provider version opened (an object replaced mid-read is `part_mismatch`) and records those versions for later reads.

Steps in order (first failure returns `INVALID_INVENTORY` with that `reason`):

1. `location_unreadable` — Unreachable or unauthorized place.
2. `not_a_listing` — Missing or oversized `manifest.json`, or a `location` failing [address rules](#an-address-the-server-takes) (checked before step 1 without contacting the store).
3. `not_a_regular_file` — `manifest.json` or an ancestor is a link or special file ([*No link is followed*](#no-link-is-followed)).
4. `digest_mismatch` — `manifest.json` SHA-256 differs from `manifest_digest`.
5. `not_a_listing` — Manifest fails [manifest rules](#a-manifest-the-server-takes).
6. `versions_unsupported` — Manifest lists object versions/generations instead of current objects alone.
7. `too_large` — Combined manifest and part sizes exceed `max_bytes` or the location limit (`details.limit_bytes`).
8. `other_storage` — Manifest does not match this [Bucket](#match-the-storage) or [Filesystem](commitInventory-prefix.md#place-the-filesystem-folder).
9. `scoped` — Manifest covers only part of the storage: refused for `origin: client`, and refused for `origin: imported` unless it is [one recordable folder or key prefix](commitInventory-prefix.md#a-listing-of-one-prefix-imported) (`cause: not_one_filesystem` when a Filesystem folder lacks only the single-filesystem filter).
10. `report_time_missing` — A converted [store report](schemas/InventoryResult.md#report) gives no time.
11. `ends_in_future` — Listing start, end, or publication time is >5 minutes ahead of the server's clock (microsecond-truncated; message names the offending time, precedence: end, start, publication). For a report, its `reported_at` stands for its start and end.
12. `part_missing` — A named part is absent (`details.part`).
13. `not_a_regular_file` — A part or ancestor is a link or special file (`details.part`).
14. `part_mismatch` — Part size differs, object changed mid-read, or (for copies) SHA-256 differs (`details.part`).
15. `index_too_large` — Key indexes exceed the per-read memory limit.
16. `not_a_listing` — A part fails Swath schema, footer, page, or key-boundary checks, or disagrees with the manifest.
17. `other_storage` or `scoped` — Row device IDs disagree with [Filesystem folder placement](commitInventory-prefix.md#place-the-filesystem-folder).

### An address the server takes

- Bucket (and Azure account and container) uses only `a-z`, `0-9`, `.`, `-`, `_`, and is not `.` or `..`.
- No key prefix segment is empty, `.`, or `..` (one trailing `/` is allowed).
- Key prefix contains no `\` and no ASCII control character (`U+0000`–`U+001F`, `U+007F`).

### A manifest the server takes

A valid Swath manifest within the server's part-count and manifest-size limits.
Each part has a non-negative size and a relative path inside the listing; start time is at most 5 minutes after end time.
A listing `swath import` converted from a store's own report is taken with `origin: imported` and refused with `origin: client`, which is for a listing the client made. A report records no start and end; its own time takes their place.
For copied listings, each part also has a SHA-256, each path passes [`uploadDropOffFile`](uploadDropOffFile.md#the-name) naming rules, and no two paths differ only by ASCII letter case.
A Filesystem listing's root must be the Filesystem's `path` or a folder placed inside it (for another machine's Filesystem, its `path` itself).

### No link is followed

The server follows no symbolic link or Windows junction anywhere under the record's home, and accepts only regular files (no FIFOs, sockets, or devices).
A link or special file fails a commit with `INVALID_INVENTORY` (`not_a_regular_file`) and fails a later inventory read with `INVENTORY_NOT_USABLE` (`unreadable`).
When deleting a drop-off or copy, the server removes the link itself and never touches its target.
Object-store keys are taken verbatim without path cleaning or decoding.

### What the server reads

The server validates every part against the manifest, schema, column layout, and key-range boundaries (including adjacent boundary rows for row-range parts, and row-group first keys for copies).
It reads every row once to sum figures, except for a whole-Bucket listing kept `in_place` with no refreshes applied: for that listing, commit validates footers and boundary keys and takes object counts from the manifest, deferring full row checks and size sums to later reads or `analyzeInventory`.
Per-read index, footer, and page memory limits apply; exceeding key-index memory returns `index_too_large` and exceeding other decoder limits returns `not_a_listing`.

### Match the storage

A Bucket matches by provider, uniqueness scope (AWS partition/endpoint, Azure storage account), and bucket/container name ([`addStorage`](addStorage.md)).
A listing with a different provider, scope, or name returns `other_storage`.

### A listing of an S3 bucket

Because Swath S3 listings record the bucket name without AWS partition or endpoint, an S3 listing with neither partition nor endpoint matches an S3 Bucket by its name alone and records `storage_match: name_only` on the inventory.
An S3 listing that does record a partition or endpoint must match the full storage identity and carries no `storage_match`.

## Copied or kept in place

| Request names | Server action | [`files_kept`](schemas/Inventory.md#files_kept) |
|---|---|---|
| `handle` | Copies manifest and parts into the record and checks the copy. | `in_record` |
| `location` | Checks the listing in place and records each object's version. | `in_place` |

Varve never writes to or deletes `in_place` listings; callers must preserve the recorded object versions.

## Record it, then put it in use

The commit enforces a 2-hour time limit on reading, copying, checking, recording, and putting the inventory in use.
Final record settlement and cleanup (checking whether an uncertain write landed, closing the drop-off, reading the settled row, and dropping surplus copies) finish after that phase so the server leaves consistent state.

| When the time limit expires | Answer | State left |
|---|---|---|
| Before the inventory is recorded | Status 408, `INVALID_REQUEST`, no `field` | No inventory and no copy; handle stays valid until expiry. |
| During the record write, outcome uncertain | `UNAVAILABLE` (503) or `INTERNAL` (500); `STORAGE_NOT_FOUND` if the storage was deleted | Inventory may or may not exist; retry the same commit to learn. |
| After recording, before activation finishes | Status 201 (or 200 on a `location` repeat), `in_use: false`, `use_error` `INVENTORY_NOT_USABLE` (`use_not_finished`) | Inventory recorded; previous inventory remains in use. |

Once the inventory is recorded, activation failures are returned in `use_error` rather than failing the request, except when the storage was deleted (`STORAGE_NOT_FOUND`) or the newly recorded inventory itself was deleted before activation finished (`INVENTORY_NOT_FOUND`, status 404, invalidating the handle).
The recording transaction sets `use_error` to `use_not_finished` when activation is requested; putting it in use clears it, and any activation refusal replaces it.
To put an unactivated inventory in use later, call [`updateStorage`](updateStorage.md).

Once the listing passes its checks, the server records it and attempts activation even if the client disconnects.

### When the server cannot tell whether it recorded the inventory

On an ambiguous record write, the server checks whether the inventory exists and answers with it if found; otherwise it returns `UNAVAILABLE` or `INTERNAL` (or `STORAGE_NOT_FOUND` if the storage is gone). Retrying the exact same commit resolves the outcome:

- Recorded: a `handle` repeat returns 200 (`created: false`) without re-reading; a `location` repeat returns 200 after re-checking.
- Not recorded and the record was readable: a valid `handle` or `location` commits from the start.
- Earlier attempt could not read the record: `handle` is invalidated (`handle_not_valid`, reserve a new drop-off); `location` retries from the start.

## What is recorded

The server assigns a new inventory ID and sets `origin`, `status: completed`, `files_kept`, and `refreshable` (true only for an `in_record` whole-storage listing).
For `in_record`, `location` is the inventory's folder under the record home and `imported_from` stores the caller's label (or null); for `in_place`, `location` is the [normalized URI](#store-the-location) and `imported_from` is null.

`coverage` is `full` only when the listing completed without unread entries or filters (a whole-storage listing of another machine's Filesystem filtered only by `one_file_system` counts as unfiltered; any other `one_file_system` listing is `truncated`).
For an `in_place` whole-Bucket listing with no refreshes applied, `file_count` comes from the manifest and `size_bytes`/`unsized_files` stay null (or 0 for an empty bucket) until `analyzeInventory` sums them.

## Store the location

Normalize `location` by keeping scheme, bucket (and Azure account/container), and prefix character-for-character without decoding, appending one trailing `/` when the prefix is non-empty and does not already end in `/`.
Two `location` values match when their stored forms are equal. `manifest.json` sits directly under the stored prefix.

## Reading it afterwards

Every later inventory read verifies that `manifest.json` still matches the recorded `manifest_digest` (and for `in_place`, opens each object at its recorded version), except answers served from stored `analyzeInventory` totals/patterns or a read-only server's response cache.
Missing, unreadable, replaced, or mismatched files return `INVENTORY_NOT_USABLE` (`unreadable`).
Unreachable object stores return `UNAVAILABLE`.
On `varve serve`, an `in_place` listing inside a Bucket whose `reader` is now `client` returns `INVENTORY_NOT_USABLE` (`unreadable`, `cause: client_reader`, `bucket_storage_id`).

## Its use

Unless `use: false`, the commit attempts to put the inventory in use using [`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id) checks.
An inventory of no files, or only of files in folders that systems make, does not replace one that has others: it stays recorded and not in use, with the `use_error` `INVENTORY_NOT_USABLE` and the reason `empty_listing` ([*Automatic use of an empty listing*](createInventory.md#automatic-use-of-an-empty-listing)).
A listing whose manifest says that it ended before it covered the storage, such as a report converted with the option `partial`, is recorded with `coverage: truncated` and stays recorded and not in use, with the `use_error` `INVENTORY_NOT_USABLE` (`unreadable`, `cause: incomplete`), whatever the storage has in use and whether or not the listing holds a file. `updateStorage` refuses it in the same way. A listing that covered the storage but for entries it could not read is put in use.
Exception, for any other listing: while the storage has a whole-storage inventory in use, a commit does not replace it with an imported listing that covers a single prefix, or whose [`current_through`](schemas/InventoryResult.md#current_through) is before that inventory's.
Such a listing is recorded without attempting activation or altering `use_error`, and [`updateStorage`](updateStorage.md) can put it in use.
A `location` repeat follows the same rules as the first commit; a `handle` repeat never changes state.

## What is kept

Putting an `origin: client` inventory in use applies [`Storage.inventory_retention`](schemas/Storage.md#inventory_retention) to that storage's `client`-origin inventories only (never deleting `server` or `imported` inventories).
In addition, after recording and activating a new `in_record` copy, a storage whose setting is `latest` or `two` retains at most 8 non-in-use copies per `origin`, deleting older ones and their files after the transaction commits.
With `all` no copy is deleted, however many there are: they take space in the record until `deleteInventory` deletes them. When the disk is full, the next commit is refused with `UNAVAILABLE` and records nothing.
`in_place` inventories are never pruned by retention or the copy cap.
The 201 answer names in `deleted_inventory_ids` those this commit deleted, by either rule.

## A repeat is safe

| Repeated commit | Answer |
|---|---|
| Same `handle` and `manifest_digest` | 200, `created: false`, the recorded inventory as it stands (even after handle expiry, while the inventory exists). Reads and changes nothing. |
| Same `handle`, different `manifest_digest` | `INVALID_INVENTORY` (`digest_mismatch`). |
| Different `handle`, same files | A new inventory (201). |
| Same stored `location` and same manifest | Checks listing, then 200, `created: false` with the existing inventory (and follows [*Its use*](#its-use)). |
| Same `location`, different manifest | A new inventory (201). |
