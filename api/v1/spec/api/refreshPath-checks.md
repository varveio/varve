# Refresh checks in order

## The order of the checks

The first check that fails decides the answer.

1. **Body.** Check the request body (`INVALID_REQUEST`). Follow [The first checks of a body](request-checks.md#the-first-checks-of-a-body) in order.
   1. Check its size.
   2. Check that it is JSON.
   3. Check for a member given twice at any depth.
   4. Check for a member the operation does not take and apply the rules of its schema.
2. **Storage.** Look up the storage (`STORAGE_NOT_FOUND`).
3. **Path.** Check the path for `INVALID_PATH`, then `PATH_NOT_REGISTERED`. An unregistered path that [A folder that is not registered](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered) reads passes the registration check here.
4. **Source and members.** Check the given or chosen source and the members refused for that source, the root or the storage's kind (`INVALID_REQUEST`).
   These include `source: inventory` on the root, `anonymous` for a Filesystem or with source `inventory`, and the four mistakes of [A listing named](refreshPath-named-listing.md#a-listing-named).
   For a request giving `inventory_id`, check `source: inventory` on the root first, then the four named-listing mistakes in their order, then any other member.
   For an unregistered path, check the four members [A folder that is not registered](refreshPath-unregistered-folder.md#a-folder-that-is-not-registered) refuses, in its order, after those four mistakes and before any other member.
5. **Source checks.** For the root, apply the checks of [`createInventory`](createInventory.md) from its fourth on.
   For every other path without a named listing, use [Live or the inventory](schemas/Storage.md#live_listing).
   When a non-root request names its listing, use the four checks of [A listing named](refreshPath-named-listing.md#a-listing-named) instead.
6. **Expected inventory.** Check `expected_inventory_id` (`INVENTORY_CONFLICT`).
7. **Read and coverage.** Check the read itself. This list does not order its outcomes; the [Bucket lister refusals](refreshPath-buckets.md#what-the-lister-does-not-read) say which come before the provider is asked. It can fail with `STORAGE_UNREACHABLE` or `CANCELLED`.
   Apply the [Bucket lister refusals](refreshPath-buckets.md#what-the-lister-does-not-read) for `STORAGE_NOT_LISTABLE`.
   They cover an Azure container the lister does not walk, an S3 directory bucket and a Bucket the server has no lister for.
   A listing that cannot be opened as recorded gives `INVENTORY_NOT_USABLE`.
   For an unregistered path where the read found no folder, return `PATH_NOT_REGISTERED`.
   After checking the read itself, check what it left out (`INCOMPLETE_COVERAGE`) in this order.
   1. For an unregistered path, check whether the read left anything out at or under it. Refuse it with `require_full`, or without it when the inventory cannot record the omission.
   2. Only when the request gave `require_full`, check whether any registered path served would get a `truncated` observation or stay `not_reached`. A path in the inventory's own folder, kept by design ([*The inventory's own folder*](refreshPath-unregistered-folder.md#the-inventorys-own-folder)), does not count.
8. **Publication.** For an unregistered path, check the inventory the read was made for as it publishes (`INVENTORY_CONFLICT`).
