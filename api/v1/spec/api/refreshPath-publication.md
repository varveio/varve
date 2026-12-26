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
Each registered path above the folder or prefix takes the new version's figure from the inventory, observed when the read ended.
If the server cannot lock the inventory for the refresh, it answers `UNAVAILABLE` and publishes nothing.
A read that cannot be written into it publishes as any live read.

A read of a registered path that left something out is not written into the inventory.
A read of [a folder that is not registered](refreshPath-unregistered-folder.md#publish-a-read-that-left-something-out) that left something out can be. The new version then records each omission: where it lies, or, past what a version can hold, how many there are.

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
For paths below a verified mount boundary the read does not speak for the path, so rule 2 applies even when nothing was left out.

## Publication rules

For each path, apply the first rule that fits. Write all results in one transaction or none.

1. For a client's read (`completePathRefresh`), if the path was registered after the plan began and was not in the plan's `paths`, refuse with `PATH_REFRESH_CONFLICT` (`path_registered`), or keep it as `not_reached` when `allow_new_registrations` is true.
2. Freshness: compare the path's existing observation `current_through` (truncated to microseconds) against this read's cutoff—the plan's `began_at` for a client's read, or this read's end for any other read. Keep the observation (`superseded`) when its `current_through` is strictly later than that cutoff, **unless** this read is published as a new version of the inventory in use and that existing observation's `inventory_id` names that same inventory. When a new version replaces that inventory's rows, it replaces observations naming that inventory regardless of timestamp.
3. If the read does not speak for the path, keep what it has (`not_reached`). A read that found nothing there and left something out cannot say the path is gone. The omission can be anywhere in the read. The path may lie under a folder the read could not open or beyond the entry where a limit stopped it. It may instead lie beside the omission in a folder the read went through to its end.
4. A path at which the read found something gets a new observation, whole. Set its `coverage` to `truncated` when the read left anything out at or under that path. The same applies when an inventory left something out and its listing does not record where ([`InventoryResult.coverage`](schemas/InventoryResult.md#coverage)). A folder the read met and could not open therefore gets a `truncated` observation.
5. If the read found nothing there and left nothing out, record `absent` when the path was registered before the read began. Its `registered_at` must be earlier than the read's beginning, for a live read as for an inventory. A path that was registered, or unregistered and registered again, while a long walk ran has a `registered_at` later than the walk's beginning.
6. Otherwise the path keeps what it has (`registered_later`): no read reports gone a path that was registered after the read began.

Registered paths above a new inventory version follow the same freshness rule (rule 2): an observation dated strictly after the cutoff is kept unless it names the inventory whose rows the version replaces.

The counts and any known sizes of a `truncated` observation are lower bounds only. No response gives them as the size of the path without saying so.
The observation's `coverage` says so. Where sizes are added up, `truncated_count` says so.

## Report the observation time and counts

Use the end of the storage read for `observed_at`. Writing its figures later does not change that time.
For a live read, use the end of the walk, one time for every path of the request.
For an inventory, use `result.listing_finished_at`, however long ago that was, and for a report its `result.report.reported_at`.

The answer counts paths that got a new observation and paths that kept theirs.
It names up to twenty paths that kept theirs, with the rule that kept each.

## Check coverage before publishing

1. For [a folder that is not registered](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered), first check whether the read left out anything at or under that folder. If it did, publish nothing and refuse with `INCOMPLETE_COVERAGE` when the request gave `require_full`, or when the inventory cannot record the omission.
2. Only when the request gave `require_full`, check the registered paths the read serves. If any would get a `truncated` observation or be kept as `not_reached`, publish nothing and refuse with `INCOMPLETE_COVERAGE`. A path kept as `superseded` or `registered_later` does not refuse the request, nor does one kept as `not_reached` in [the inventory's own folder](refreshPath-unregistered-folder.md#the-inventorys-own-folder).

Without `require_full`, an unregistered folder read with omissions the inventory records publishes ([*Publish a read that left something out*](refreshPath-unregistered-folder.md#publish-a-read-that-left-something-out)).
A registered path below the folder may then get a `truncated` observation or be kept as `not_reached`, as one below a verified mount boundary is.

If no path gets a new observation because each was kept as `superseded` or `registered_later`, answer 200 with `updated_count` 0.
This applies with `require_full` and without it.
