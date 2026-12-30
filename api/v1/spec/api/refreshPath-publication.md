# Refresh publication

When a read publishes, it settles observations for the paths it serves. The [publication rules](#publication-rules) decide which paths keep their observations.

## What a read publishes.

A refresh changes observations. When its live read updates the inventory in use, the refresh changes that inventory too.
It preserves direct metadata and path `updated_at` timestamps. Names and keys encountered during the read are kept only in the inventory it updates.

One read serves the path named and every registered path below it. Use the paths registered when the read publishes, each as its row is then.

Putting an inventory in use counts as one read of all it lists. An imported listing of one prefix covers what is at and under its `scope_prefix`.
A whole-storage listing covers the whole storage. For either listing, apply the same rules to the paths in its scope as registered when the transaction writes ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).

## Check the expected inventory

With `expected_inventory_id`, refuse a read from `inventory` with `INVENTORY_CONFLICT` unless that inventory is the one in use when the read begins.
With the source `live` the member is `INVALID_REQUEST`, and so it is beside `inventory_id`.
[A listing named](refreshPath-named-listing.md#a-listing-named) gives the order of the two.

## Determine when the read began and ended

| Read | Beginning | End |
|---|---|---|
| Live | The walk starts, or the first request to the provider starts. | The walk or provider read finishes or stops. |
| Inventory | Its `result.listing_started_at`. | Its `result.listing_finished_at`. |
| Inventory converted from [a store's report](schemas/InventoryResult.md#report) | Its `result.current_through`. | Its `result.current_through`. |

## Update the inventory in use

An unlimited live read of a Filesystem folder or Bucket key prefix also updates the inventory in use.
That inventory must be [`refreshable`](schemas/Inventory.md#refreshable), and the read one that can be written into it.
In the same transaction, that inventory takes a new version holding what the read found.
The paths the read serves keep `live` observations that name the inventory in `inventory_id`.
Each registered path above the folder or prefix takes the new version's figure from the inventory, with `observed_from` set to the earliest start time among the surviving listing ranges covering it and `observed_at` set to their latest end time.
If the server cannot lock the inventory for the refresh, it answers `UNAVAILABLE` and publishes nothing.
A read that cannot be written into it publishes as any live read.

A read of a registered path that left something out is not written into the inventory.
A read of [a folder that is not registered](refreshPath-unregistered-folder.md#publish-a-read-that-left-something-out) that left something out can be. The new version then records each omission: where it lies, or, past what a version can hold, how many there are.

## The whole storage is empty

The folder a disk was mounted over reads as an empty disk, and so does another bucket of the same name.
So a refresh takes no last file out of the inventory in use, and none at all from a storage that holds no file.
While the inventory in use lists a file, or its number of files is not known, a live read publishes nothing and is refused in either case:

- the new version of that inventory would list no file; or
- the read found nothing at the path named, or a folder or prefix without a file, no limit cut it short, and the whole storage holds no file either.

To tell the second, look at the storage once more from its top, by the same credentials, before publishing.
The look ends at the request's own time limit, and:

- **Bucket:** at the first entry. When it ends early, or the credentials may not list the Bucket whole, the Bucket is not known to be empty and the refresh publishes. The prefix must have been read in full.
- **Filesystem:** at the first regular file or after 1,000 entries, level by level. When a limit ends it, the refresh publishes. An entry it cannot read counts as no file: the refresh is refused and `unread_path` names the first one.

The look at a Filesystem enters no other filesystem and follows no link. It passes over these folders, which systems make by themselves, at the top only: `lost+found`, `System Volume Information` and `$RECYCLE.BIN` in any letter case, `.fseventsd`, `.Spotlight-V100`, `.DocumentRevisions-V100`, `.TemporaryItems`, `.Trashes`, and `.Trash-` followed by digits.

The refusal is `INVENTORY_NOT_USABLE` with the reason `empty_listing` and the details `storage_id`, `inventory_id` (the inventory in use, which stays as it was), `path`, and `unread_path` when there is one.
It holds for registered paths and others, for a read of the server's own and a client's (`storage_empty` in [`completePathRefresh`](completePathRefresh.md#the-results)).
The first observation of a path being registered replaces nothing and is not refused.
To confirm that the storage is empty, list it whole and put that inventory in use ([*Automatic use of an empty listing*](createInventory.md#automatic-use-of-an-empty-listing)).

## Decide what the read found

A read *found something* at a path when it observed an entry there itself.
A walk can meet a file, folder, link or other entry. A provider or listing can give an object or keys.
A folder the read met and could not open, and the top of another mount, were met: the read found them.

A manifest that names where the inventory maker’s filter begins lists no entry there. It gives no kind and no figures.
A read found nothing in a part of the storage that the inventory's maker filtered out. At the path where the filter begins, it found nothing unless the listing has an entry for it.

## Decide what the read left out

A live read covers the named path and all in-scope entries under it. A whole-storage inventory lists the whole storage. A one-prefix inventory lists the folder at its `scope_prefix` and all in-scope entries under it.

A read *left something out* when any of what it was to read was not read. It left something out when a limit stopped it or it could not open a folder or read an entry.
On a Filesystem, it also left something out when it could not establish an entry's device or kind.
For an inventory, it also left something out when its listing could not read a part of the storage or its maker filtered one out.
An inventory left something out exactly when its `result.coverage` is `truncated`.

A symbolic link met and not followed counts in `exclusions.symlink` and causes no shortfall ([`Exclusions`](../../openapi/components/schemas/Exclusions.yaml)).
A verified folder at the top of another mount is recorded as encountered and counts in `exclusions.nested_mount`. It contributes no blocks or other figures and causes no shortfall.
Paths below it are not reached, even if the listing contains rows there.

A read *speaks for* a path when it found something there, or when it found nothing there and left nothing out.
For paths below a verified mount boundary the read does not speak for the path, so rule 3 applies even when nothing was left out.

## Publication rules

For each path, apply the first rule that fits. Write all results in one transaction or none.

1. For a client's read (`completePathRefresh`), if the path was registered after the plan began and was not in the plan's `paths`, refuse with `PATH_REFRESH_CONFLICT` (`path_registered`), or keep it as `not_reached` when `allow_new_registrations` is true.
2. Freshness: an observation names a window from `observed_from` (its earliest contributing read start; null or absent sorts oldest) to `current_through` (`observed_at`, or `result.current_through` for a store's own report), comparing times truncated to microseconds. Keep an existing observation (`superseded`) unless the incoming read replaces it under one of the following:
   - the incoming read is published as a new version of the inventory in use and the existing observation's `inventory_id` names that same inventory;
   - for a registered path above a folder or prefix whose versioned refresh found entries under it, the existing observation's `kind` is not a folder (`directory`, `prefix` or `object_and_prefix`) and that child refresh began strictly after the existing observation's `current_through`; or
   - its `observed_from` is strictly later than the existing observation's (a dated start is later than an unknown start), or at equal `observed_from` its coverage is `full` over `truncated`, or at equal `observed_from` and coverage its `current_through` is later. On an exact tie of `observed_from`, coverage and `current_through`, a `live` read is kept over an `inventory` read; otherwise the incoming read replaces.
3. If the read does not speak for the path, keep what it has (`not_reached`). A read that found nothing there and left something out cannot say the path is gone. The omission can be anywhere in the read. The path may lie under a folder the read could not open or beyond the entry where a limit stopped it. It may instead lie beside the omission in a folder the read went through to its end.
4. A path at which the read found something gets a new observation, whole. Set its `coverage` to `truncated` when the read left anything out at or under that path. The same applies when an inventory left something out and its listing does not record where ([`InventoryResult.coverage`](schemas/InventoryResult.md#coverage)). A folder the read met and could not open therefore gets a `truncated` observation.
5. If the read found nothing there and left nothing out, record `absent` when the path was registered before the read began. Its `registered_at` must be earlier than the read's beginning, for a live read as for an inventory. A path that was registered, or unregistered and registered again, while a long walk ran has a `registered_at` later than the walk's beginning.
6. Otherwise the path keeps what it has (`registered_later`): no read reports gone a path that was registered after the read began.

Registered paths above a new inventory version follow the same freshness rule (rule 2).
An ancestor's observation from the inventory carries the window from the earliest start time among the surviving listing ranges covering it through their latest end time, so a child refresh does not replace a parent's newer own read with figures drawn mostly from older inventory rows.
Because freshness compares read start times, a rare concurrent walk that starts earlier and finishes out of order across a create or delete can leave an outdated `kind` until the path is refreshed again.

The counts and any known sizes of a `truncated` observation are lower bounds only. No response gives them as the size of the path without saying so.
The observation's `coverage` says so. Where sizes are added up, `truncated_count` says so.

## Report the observation time and counts

Use the end of the storage read for `observed_at` and its beginning for `observed_from`. Writing its figures later does not change those times.
For a live read, use the beginning and end of the walk (or the plan's `started_at` and completion arrival for a client's read), one window for every path the read serves.
For an inventory, use the earliest start time and latest end time among the surviving listing ranges covering the path (for an unpatched listing, `result.listing_started_at` and `result.listing_finished_at`), however long ago that was; leave `observed_from` null or absent when a covering range has no recorded start time. For a store's own report, use `result.current_through` for `observed_from` and `result.report.reported_at` for `observed_at`.

The answer counts paths that got a new observation and paths that kept theirs.
It names up to twenty paths that kept theirs, with the rule that kept each.

## Check coverage before publishing

1. For [a folder that is not registered](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered), first check whether the read left out anything at or under that folder. If it did, publish nothing and refuse with `INCOMPLETE_COVERAGE` when the request gave `require_full`, or when the inventory cannot record the omission.
2. Only when the request gave `require_full`, check the registered paths the read serves. If any would get a `truncated` observation or be kept as `not_reached`, publish nothing and refuse with `INCOMPLETE_COVERAGE`. A path kept as `superseded` or `registered_later` does not refuse the request, nor does one kept as `not_reached` in [the inventory's own folder](refreshPath-unregistered-folder.md#the-inventorys-own-folder).

Without `require_full`, an unregistered folder read with omissions the inventory records publishes ([*Publish a read that left something out*](refreshPath-unregistered-folder.md#publish-a-read-that-left-something-out)).
A registered path below the folder may then get a `truncated` observation or be kept as `not_reached`, as one below a verified mount boundary is.

If no path gets a new observation because each was kept as `superseded` or `registered_later`, answer 200 with `updated_count` 0.
This applies with `require_full` and without it.
