# Refresh source selection

A request can name its source with `source`. Without it, Varve chooses between live storage and `inventory`.

## Which source

Use the first rule that applies, in this order.

1. Use the request's `source` if given.
2. Without `source`, a request that gives `inventory_id` selects `inventory`, whatever the default for the path. See [A listing named](refreshPath-named-listing.md#a-listing-named).
3. Without either member, use the table below, subject to the [unregistered-folder rule](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered).

| Registered path, no explicit source or named listing | Source |
|---|---|
| Filesystem of the server's machine or a Bucket, with `live_listing` on | `live` |
| Bucket whose [`reader`](schemas/Storage.md#reader) is `client`, with `live_listing` on, on a server that refuses to read it | `live`, which the server refuses: `INVALID_REQUEST` with the reason `client_reader`. The client refreshes the path itself ([`beginPathRefresh`](beginPathRefresh.md)). |
| Filesystem of another machine, or storage with live listing off | `inventory` |

## Check the selected source

Check a table-selected source exactly as if the request had given it. Never replace an unusable default with the other source.
If the table-selected source cannot be used, return the same code and details as for an explicit source.

The two source checks below give `INVENTORY_REQUIRED`.

| Path without a named listing, when the source check reaches this condition | Reason |
|---|---|
| The source is `inventory` and the storage has no inventory in use | `no_inventory` |
| The source is `live` and the storage's `live_listing` is off | `live_listing_off` |

Check the given or chosen source under *Live or the inventory* in [`Storage.live_listing`](schemas/Storage.md#live_listing). Never switch sources.
If the request names its listing, use [A listing named](refreshPath-named-listing.md#a-listing-named) instead.

## The root is the whole storage

A reading of a whole storage is an inventory, so `refreshPath` refuses the root with `INVALID_REQUEST` and field `path` ([check 3](refreshPath-checks.md#the-order-of-the-checks)).
[`createInventory`](createInventory.md) starts that listing, or joins one underway.

When the inventory completes, Varve tries to put it in use.
Putting it in use applies the [five publication rules](refreshPath-publication.md#what-a-read-publishes) to every registered path of the storage ([`StoragePatch.inventory_id`](schemas/StoragePatch.md#inventory_id)).
