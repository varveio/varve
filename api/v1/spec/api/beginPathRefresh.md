# beginPathRefresh: rules

A refresh of a path below the root of a storage that the client reads is made by that client ([`Storage.reader`](schemas/Storage.md#reader)): of a Filesystem of another machine than the server's, on that machine, where its disk is, and of a Bucket whose `reader` is `client`, by the client that runs the command, with its own credentials.
The server never reads such a disk ([`addStorage`](addStorage.md)).
The client begins the refresh with `beginPathRefresh`, which answers a refresh plan, reads the paths the plan names, and completes the refresh with [`completePathRefresh`](completePathRefresh.md).
When the inventory in use can take the read as a new version, the plan includes `inventory_base`, the client writes an inventory patch, uploads it to a drop-off reserved with `plan_token` ([`reserveDropOff`](reserveDropOff.md), [`uploadDropOffFile`](uploadDropOffFile.md)), and names that drop-off in `completePathRefresh`.
The server publishes it by the rules of a live [`refreshPath`](refreshPath-publication.md#what-a-read-publishes), as one read.
`varve refresh`, `--refresh` of `du`, `ls` and `patterns`, and the first measurement of `varve register`, `edit` and `tag`, make these calls when Varve runs on the machine of the disk, and for a Bucket read by the client.

## The order of the checks

The first check that fails decides the answer.

1. The request has no body (`INVALID_REQUEST`).
2. Look up the storage (`STORAGE_NOT_FOUND`).
3. Check the path for `INVALID_PATH`. The root is `INVALID_REQUEST` with `field` `path`: a root is listed whole, and the client commits its listing ([`commitInventory`](commitInventory.md)).
4. The storage must be one the client reads: a Filesystem of another machine than the server's, or a Bucket whose `reader` is `client`. A Filesystem of the server's machine, or a Bucket whose `reader` is `server`, which the server reads itself (`refreshPath`), is `INVALID_REQUEST` with `field` `storage`. A Bucket that no lister of this server reads, of a protocol or with a setting it does not know, or an S3 directory bucket, is `STORAGE_NOT_LISTABLE`.
5. Its `live_listing` must be on: a read of the storage is a live read. Otherwise the answer is `INVENTORY_REQUIRED` with the reason `live_listing_off`, and `refreshPath` reads the path from the inventory in use.
6. The path must be registered, or be an unregistered folder or Bucket key prefix (ending in `/`) whose storage has an inventory in use that can take a new version (`PATH_NOT_REGISTERED` otherwise). An automatic registration counts as unregistered.

A read-only server refuses the operation with `READ_ONLY` before any of these checks ([`Server`](schemas/Server.md#a-read-only-server)).

## The refresh plan

The server takes `started_at` by its own clock, then reads from the record the path named and every registered path under it, in byte order: `paths`.
`registered` is true when the path named is registered manually, and false for an unregistered folder or prefix.
It writes nothing.
`plan_token` is opaque and binds the storage, the path, `started_at`, `expires_at`, `paths`, `registered`, and any `inventory_base` version together.
Each server handler generates its own signing key in memory and keeps its table of used plans in memory.
Only the handler that issued a plan accepts it; another handler, or the server after a restart, refuses `plan_token` with `PATH_REFRESH_CONFLICT` and the reason `plan_unknown` in both `reserveDropOff` and `completePathRefresh`.
A plan expires 24 hours after `started_at` (`expired`).
A plan completes once: a completion or reservation for a plan that a completion holds or already used is refused with the reason `plan_used`.
When the handler's bounded table of used plans reaches capacity, it retires the earliest-expiring plans before their `expires_at`, and a request with a retired plan is refused with the reason `expired`.

The client reads every path of `paths` in one read, and sends a result for each.
It reads as a live `refreshPath` of the path reads on the server's machine, within the limits it was asked for ([`refreshPath`](refreshPath-limits.md)): for a Filesystem, one walk of the folder, kept to its disk, following no symbolic link; for a Bucket, one listing of the prefix and a lookup of each exact key, by the Bucket's settings, its `anonymous` and its profile, as the server would read it ([`refreshPath`](refreshPath-buckets.md)).
It writes no marker and reads no file's or object's contents.

## The inventory base

When `include_inventory_base` is not false and the storage's inventory in use is [`refreshable`](schemas/Inventory.md#refreshable) and can take a version of this path, the server offers `inventory_base`: the inventory ID, the manifest SHA-256, the base manifest bytes, and whether that version lists a folder at the path (`base_lists_folder`).
Otherwise `inventory_base` is null (and an unregistered path is refused with `PATH_NOT_REGISTERED`).
Passing `include_inventory_base=false` skips opening the inventory files and returns `inventory_base` null; use it for bounded reads (`--max-entries`, `--max-duration`, or first measurement) that publish observations alone.
If the inventory lock cannot be taken while preparing `inventory_base`, the answer is `UNAVAILABLE`.
