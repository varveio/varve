# Refresh source selection

A request can name its source with `source`. Without it, Varve chooses between live storage and `inventory`.

## Which source

Use the first rule that applies, in this order.

1. Use the request's `source` if given.
2. Without `source`, a request that gives `inventory_id` selects `inventory`, whatever the default for the path. See [A listing named](refreshPath-named-listing.md#a-listing-named).
3. Without either member, the root selects `live` and [starts a whole-storage listing](#the-root-is-the-whole-storage).
4. For any other path without either member, use the table below, subject to the [unregistered-folder rule](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered).

| Registered non-root path, no explicit source or named listing | Source |
|---|---|
| Filesystem of the server's machine or a Bucket, with `live_listing` on | `live` |
| Bucket whose [`reader`](schemas/Storage.md#reader) is `client`, with `live_listing` on, on a server that refuses to read it | `live`, which the server refuses: `INVALID_REQUEST` with the reason `client_reader`. The client refreshes the path itself ([`beginPathRefresh`](beginPathRefresh.md)). |
| Filesystem of another machine, or storage with live listing off | `inventory` |

## Check the selected source

Check a table-selected source exactly as if the request had given it. Never replace an unusable default with the other source.
If the table-selected source cannot be used, return the same code and details as for an explicit source.

The two source checks below give `INVENTORY_REQUIRED`.

| Non-root path without a named listing, when the source check reaches this condition | Reason |
|---|---|
| The source is `inventory` and the storage has no inventory in use | `no_inventory` |
| The source is `live` and the storage's `live_listing` is off | `live_listing_off` |

For a non-root path, check the given or chosen source under *Live or the inventory* in [`Storage.live_listing`](schemas/Storage.md#live_listing). Never switch sources.
If the request names its listing, use [A listing named](refreshPath-named-listing.md#a-listing-named) instead.

## The root is the whole storage

A reading of a whole storage is an inventory.
A root refresh walks nothing inside the request, whatever the storage.
It starts a listing exactly as [`createInventory`](createInventory.md) does, with that operation's checks and refusals in place of the live-read checks.
The root refresh requests the listing by name, so it does not check `live_listing`.
It answers 202 at once with the inventory to follow.
If it joined a listing already underway, `created` is false.

When that inventory completes, Varve puts it in use.
Putting it in use applies the [five publication rules](refreshPath-publication.md#what-a-read-publishes) to every registered path of the storage ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).
Every root refresh starts a new whole-storage listing or joins one underway.
None answers from an inventory made before.

A root refresh accepts `source: live`.
For every root, a Filesystem's as a Bucket's, Varve refuses `source: inventory` with `INVALID_REQUEST` and field `source`, with or without an inventory in use.
Callers can still read the inventory in use through `listEntries` and `getUsage`.
Its contents remain readable through a refresh from `inventory` of any other path and in the root's own observation.
The root's own observation remains the newest one published for it, by those five rules.

The root takes `source: live` and `anonymous` and no other member. The [storage-kind check](refreshPath-checks.md#the-order-of-the-checks) still applies.
At the root, `require_full`, `max_duration_seconds`, `max_entry_count`, `expected_inventory_id` and `inventory_id` are each `INVALID_REQUEST`.
When a root request gives `inventory_id` among several of those refused members, [A listing named](refreshPath-named-listing.md#a-listing-named) sets their refusal order.
