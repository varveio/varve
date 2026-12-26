# Refresh of an unregistered folder

A live read can update the inventory and registered paths under an unregistered folder without registering the folder itself.

## A folder that is not registered.

A refresh hides an automatic registration (`Path.registration_method`) and reads its folder as one with no row, as here ([*Automatic registrations*](wire-rules.md#automatic-registrations)).
For an unregistered non-root path, the storage must have a [`refreshable`](schemas/Inventory.md#refreshable) inventory in use that [can take the live read](refreshPath-publication.md#update-the-inventory-in-use).
With that inventory, refresh a Filesystem folder or a Bucket key prefix (a path that ends in `/`).
This applies even to a folder made after the inventory was listed or one with no registered path under it.

## Check the request before reading

For this unregistered folder or prefix, use a live read whatever [the source selection rules](refreshPath-source.md#which-source) would choose.

Before reading, check the four members below after the three mistakes of [*A listing named*](refreshPath-named-listing.md#a-listing-named).
For this unregistered path, refuse the first that applies with `INVALID_REQUEST` and its own field.

1. The request gives `inventory_id`. That member selects a listing to read. This live read must write into the inventory in use.
2. `source: inventory` asks to read from the inventory.
3. `max_entry_count` limits entries.
4. `max_duration_seconds` limits time.

With either limit, no read is written into an inventory, even one that does not reach its limit.
Take `require_full` and `anonymous` as for any live read.

After checking the request members, check the read as [*Live or the inventory* in the Storage schema](schemas/Storage.md#live_listing) checks `live`.
A Filesystem of another machine is refused with `ON_OTHER_MACHINE`, a Bucket whose `reader` is `client` with `INVALID_REQUEST` and the reason `client_reader`, and a storage whose `live_listing` is off with `INVENTORY_REQUIRED` and the reason `live_listing_off`.

## Decide which unregistered paths to refuse

Refuse every other unregistered path with `PATH_NOT_REGISTERED`.

| Condition for an unregistered non-root path | When the refusal applies |
|---|---|
| No inventory in use | At any path of that storage. |
| Inventory in use not `refreshable`: one kept in place, a store's report, or an imported listing of one prefix | At any path of that storage, inside the prefix or outside it. |
| Inventory in use cannot take a live read | At any path of that storage. |
| Bucket key | When the key does not end in `/`. |
| Filesystem path where the read finds no folder | A file, a symbolic link or nothing, even where the inventory lists a folder. The read does not follow the link. |
| Filesystem path in the inventory's own folder | At or under [the inventory's own folder](#the-inventorys-own-folder). |

When the inventory in use can take the live read, an empty unregistered non-root Bucket prefix qualifies too.
If the read lists that prefix to its end and finds no key under it, it replaces that range of the inventory with nothing.

## The inventory's own folder

A managed inventory of a Filesystem that holds Varve's home leaves out its own folder, where its files are kept.
A read written into that inventory of a folder that holds the inventory's own folder leaves that folder out too.
That is no omission: the folder's figures leave it out, as the inventory's do, it adds no unread entry, and it never makes the read `truncated` or `require_full` refuse it.
A registered path at or under that folder, such as the one Varve registers for the inventory, keeps what it has (`not_reached`).
A read of a folder registered or not that holds the inventory's own folder is written into the inventory this way.
This holds only while the folder the inventory left out is still the inventory's folder under the Filesystem's root, as it is not after Varve's home moved.
Otherwise, and whenever the read is not written into the inventory, the read walks that folder like any other.
A read from the inventory (`source: inventory`) of a registered path at or under that folder leaves it as it is (`not_reached`).

## Publish the inventory and registered paths together

Make the read for the inventory and for the registered paths under the qualifying unregistered folder or prefix.
As for a registered folder, publish the following changes in one transaction.

| What the transaction updates | Result |
|---|---|
| The inventory in use that the read was made for | The inventory takes its new version. |
| Each registered path under the named folder or prefix | Settle the path by [the five publication rules](refreshPath-publication.md#publication-rules). |
| Each registered path above the named folder or prefix | Give the path the new version's figure. |

The named path gains no registration, no observation and no tag. Exclude it from `updated_count`, `unchanged_count` and `unchanged`.
Answer 200 with `registration` null. In `subtree`, give the figures of the named path from the new version.
Give `coverage`, `unread_entries_only` and `exclusions` beside it, as [*What the answer says of the folder*](#what-the-answer-says-of-the-folder) describes.

## Publish a read that left something out

Without `require_full`, a read that left something out publishes as a complete read does when the inventory can record each omission.
An omission it can record is an entry the read could not read. Any other omission, such as a file the read could not size or identify, cannot be recorded.
The new version records where each such entry lies. When they are too many to record one by one, it records how many there are instead.
The rest of the folder replaces that range of the inventory as a complete read would.
A version that records a count alone does not say where those entries lie: every figure later read from that range of it is `truncated` and gives no `unread_entries_only`.
Settle each registered path under the folder by [the five publication rules](refreshPath-publication.md#publication-rules), as for any live read that left something out.
Each registered path above the folder takes the new version's figure, with the coverage that version gives it ([`InventoryResult.coverage`](schemas/InventoryResult.md#coverage)).

Such a read always reached its end. A limit is refused before the read, and a read the caller gave up is `CANCELED` and publishes nothing.

## What the answer says of the folder

When `registration` is null, the answer gives three members beside `subtree`.
They describe this live read at and under the named path, as an `Observation` of the path from this read would.

| Member | Value |
|---|---|
| `coverage` | `full` when the read left nothing out at or under the named path, `truncated` otherwise. The `subtree` figures are then lower bounds. |
| `unread_entries_only` | The count of entries the read could not read, when they are the only known reason for `truncated` ([`UnreadEntriesOnly`](schemas/UnreadEntriesOnly.md)). Left out otherwise. |
| `exclusions` | The read's [`Exclusions`](../../openapi/components/schemas/Exclusions.yaml) at and under the named path. |

The answer names no path the read could not read. Names the read meets are kept only in the inventory it updates.
For a registered path, the three members are left out: its `observation` carries them.

## Refuse a read that cannot publish

For a live read of an eligible unregistered folder or key prefix, apply the following checks in order.

1. A read that the storage or the provider refused, or that the caller gave up, is refused as any live read is (`STORAGE_UNREACHABLE`, `STORAGE_NOT_LISTABLE`, `CANCELED`), and is not made again.

2. With `require_full`, a read that left something out at or under the folder is refused with `INCOMPLETE_COVERAGE`. The counts of that refusal are of the registered paths the read serves, and may both be 0.
   If the read left nothing out there, apply the [registered-path coverage check](refreshPath-publication.md#check-coverage-before-publishing).

   Without `require_full`, a read that left out something the inventory cannot record is refused the same way.
   Otherwise a read that left something out goes on to step 3 and publishes as [*Publish a read that left something out*](#publish-a-read-that-left-something-out) says.

3. Publish nothing unless the new version is published with the read. When it would publish and the inventory in use is not the one it was made for, or has taken another version since the read began, it is refused with `INVENTORY_CONFLICT` and is not made again.
   A folder registered since the read began publishes nothing either: the refresh is refused with `UNAVAILABLE`, and refreshing it again reads it as a registered path.
