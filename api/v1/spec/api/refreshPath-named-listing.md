# Refresh from a named listing

`inventory_id` selects the inventory to read in place of the one in use.

## A listing named.

To refresh a registered Filesystem path from an imported folder listing that is not in use, the request must name that listing.
See [*A listing of one prefix, imported* in `importInventory`](importInventory-prefix.md) and [*Its use*](importInventory-record.md#its-use).
A request can also name a whole-storage listing, in use or not.

The member is for a non-root Filesystem path and the source `inventory`.
At [check 4](refreshPath-checks.md#the-order-of-the-checks), first check for explicit `source: inventory` on the root.
That mistake names `source` whether the request gives `inventory_id` or not. Use the member `source` as the request gave it.

Next, check the four mistakes below in order. Each gives `INVALID_REQUEST`. The first that holds determines `details.field`.

1. For `inventory_id` on the root, name `inventory_id`.
2. For `inventory_id` on a Bucket path, name `inventory_id`. The member is reserved there.
3. For `inventory_id` beside `source: live`, name `inventory_id`.
4. For `inventory_id` beside `expected_inventory_id`, name `expected_inventory_id`.

A root request with `inventory_id` and no `source` makes the first of the four mistakes and names `inventory_id`.
Check every other member that check 4 refuses, such as a limit or `anonymous`, after the four.
A request that makes one of the four mistakes names its field whatever else it gives, subject to the earlier explicit-source check.
This is the one order of these checks. The member descriptions in [`RefreshRequest`](../../openapi/components/schemas/RefreshRequest.yaml), including the [`inventory_id` rules](schemas/RefreshRequest.md#inventory_id), defer to it and give none of their own.

## Check the named inventory

These four checks replace [*Live or the inventory* in the Storage schema](schemas/Storage.md#live_listing). After the member checks, apply these in order. Make none of the checks they replace.
If any of checks 2 through 4 fails, return `INVENTORY_NOT_USABLE` with the reason shown.

1. Check that the ID names an inventory. If it does not, return `INVENTORY_NOT_FOUND`.
2. Check that the inventory belongs to this storage. If it does not, use reason `other_storage`.
3. If the listing has stopped, settle it. Then check that it is `completed` ([*Who carries the listing* in `createInventory`](createInventory.md)). Otherwise refuse it with reason `not_completed`.
4. Check that the listing lists the path named. Otherwise refuse it with reason `outside_prefix`.

For check 4, a whole-storage listing lists every path.
A one-prefix listing lists its `scope_prefix` and every path below it, and no other. See [*Above and under* in the shared rules](wire-rules.md#above-and-under).
For example, `atlas` lists `atlas` and `atlas/runs/42`, and neither `atlas-old` nor the root.

Nothing else is asked. `live_listing` does not govern this read.
The storage needs no inventory in use, and the one it has is neither read nor changed.
No disk is read, so a Filesystem of another machine is refreshed in this way from a listing the server can open.

Open the listing as for every inventory ([`Storage.inventory_id`](schemas/Storage.md#inventory_id)).
If it cannot be opened as recorded, [check 7](refreshPath-checks.md#the-order-of-the-checks) refuses the request with `INVENTORY_NOT_USABLE` and reason `unreadable`.

## Publish observations from the named listing

Apply [the ordinary publication rules](refreshPath-publication.md#what-a-read-publishes) with nothing added.
The read began at the named listing's `result.listing_started_at` and ended at its `result.listing_finished_at`.
It left something out exactly when its `result.coverage` is `truncated`.
A one-prefix listing was to read its folder and all under it. Nothing outside that folder counts as something it left out.

Serve the path named and every registered path below it. The listing lists each of those paths.
No other registered path is served, counted or changed, whether it lies outside the prefix or under it beside the path named.

Apply the [five rules](refreshPath-publication.md#publication-rules) in order to each path served.
A path with an observation later than the listing’s end keeps it (`superseded`).

When rule 3 applies, the listing found something at the path. The new observation's `source` is `inventory` and its `inventory_id` names this listing.
Its `observed_at` is the listing's `result.listing_finished_at`. Its `coverage` follows rule 3 whether or not the listing records where it left something out.

If rule 1 did not keep a later observation and the listing found nothing at the served path, apply the following rows in order.

| Publication rule for a served path where nothing was found | Result |
|---|---|
| Rule 2, the listing left something out or the path lies below the verified top of another mount | Keep what the path has as `not_reached`. |
| Rule 4, the listing left nothing out and the path was registered before the listing began | Record `absent`. |
| Rule 5, otherwise | Keep what the path has as `registered_later`. |

The listing found the folder at its own prefix. For a registered path there receiving a new observation, the kind is `directory` and its `subtree` holds the figures of the listing's `result`.

`require_full` refuses as it refuses any read. The answer's `source` is `inventory` and its `inventory_id` names the listing.
