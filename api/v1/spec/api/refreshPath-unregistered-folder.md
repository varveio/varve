# Refresh of an unregistered folder

A live read can update the inventory and registered paths under an unregistered folder without registering the folder itself.

## A folder that is not registered.

For an unregistered non-root path, the storage must have a managed inventory in use that [can take the live read](refreshPath-publication.md#update-a-managed-inventory-in-use).
With that inventory, refresh a Filesystem folder or a Bucket key prefix (a path that ends in `/`).
This applies even to a folder made after the inventory was listed or one with no registered path under it.

## Check the request before reading

For this unregistered folder or prefix, use a live read whatever [the source selection rules](refreshPath-source.md#which-source) would choose.

Before reading, check the four members below after the four mistakes of [*A listing named*](refreshPath-named-listing.md#a-listing-named).
For this unregistered path, refuse the first that applies with `INVALID_REQUEST` and its own field.

1. The request gives `inventory_id`. That member selects a listing to read. This live read must write into the inventory in use.
2. `source: inventory` asks to read from the inventory.
3. `max_entry_count` limits entries.
4. `max_duration_seconds` limits time.

With either limit, no read is written into an inventory, even one that does not reach its limit.
Take `require_full` and `anonymous` as for any live read.

After checking the request members, check the read as [*Live or the inventory* in the Storage schema](schemas/Storage.md#live_listing) checks `live`.
A Filesystem of another machine is refused with `ON_OTHER_MACHINE`, and a storage whose `live_listing` is off with `INVENTORY_REQUIRED` and the reason `live_listing_off`.

## Decide which unregistered paths to refuse

Refuse every other unregistered path with `PATH_NOT_REGISTERED`.

| Condition for an unregistered non-root path | When the refusal applies |
|---|---|
| No inventory in use | At any path of that storage. |
| Imported inventory in use | For a whole-storage import, or for a one-prefix import both inside and outside its prefix. |
| Inventory in use cannot take a live read | At any path of that storage. |
| Bucket key | When the key does not end in `/`. |
| Filesystem path where the read finds no folder | A file, a symbolic link or nothing, even where the inventory lists a folder. The read does not follow the link. |

When the managed inventory in use can take the live read, an empty unregistered non-root Bucket prefix qualifies too.
If the read lists that prefix to its end and finds no key under it, it replaces that range of the inventory with nothing.

## Publish the inventory and registered paths together

Make the read for the inventory and for the registered paths under the qualifying unregistered folder or prefix.
As for a registered folder, publish the following changes in one transaction.

| What the transaction updates | Result |
|---|---|
| The managed inventory in use that the read was made for | The inventory takes its new version. |
| Each registered path under the named folder or prefix | Settle the path by [the five publication rules](refreshPath-publication.md#publication-rules). |
| Each registered path above the named folder or prefix | Give the path the new version's figure. |

The named path gains no registration, no observation and no tag. Exclude it from `updated_count`, `unchanged_count` and `unchanged`.
Answer 200 with `registration` null. In `subtree`, give the figures of the named path from the new version.

## Refuse a read that cannot publish

For a live read of an eligible unregistered folder or key prefix, apply the following checks in order.

1. A read that the storage or the provider refused, or that the caller gave up, is refused as any live read is (`STORAGE_UNREACHABLE`, `STORAGE_NOT_LISTABLE`, `CANCELLED`), and is not made again.

2. A read that left something out is refused with `INCOMPLETE_COVERAGE`, with `require_full` and without it; the counts of that refusal are of the registered paths the read serves, and may both be 0.

   If the read left nothing out, apply the [registered-path coverage check](refreshPath-publication.md#check-coverage-before-publishing) when requested.

3. Publish nothing unless the new version is published with the read. When it would publish and the inventory in use is not the one it was made for, or has taken another version since the read began, it is refused with `INVENTORY_CONFLICT` and is not made again.
