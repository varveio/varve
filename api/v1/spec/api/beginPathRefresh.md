# beginPathRefresh: rules

A refresh of a path below the root of a storage that the client reads is made by that client ([`Storage.reader`](schemas/Storage.md#reader)): of a Filesystem of another machine than the server's, on that machine, where its disk is, and of a Bucket whose `reader` is `client`, by the client that runs the command, with its own credentials.
The server never reads such a disk ([`addStorage`](addStorage.md)).
The client begins the refresh with `beginPathRefresh`, which answers a refresh plan, reads the paths the plan names, and completes the refresh with its observations ([`completePathRefresh`](completePathRefresh.md)).
The server publishes it by the rules of a live [`refreshPath`](refreshPath-publication.md#what-a-read-publishes), as one read.
`varve refresh`, and the first measurement of `varve register`, `edit` and `tag`, make these calls when Varve runs on the machine of the disk, and for a Bucket read by the client.

## The order of the checks

The first check that fails decides the answer.

1. The request has no body (`INVALID_REQUEST`).
2. Look up the storage (`STORAGE_NOT_FOUND`).
3. Check the path for `INVALID_PATH`. The root is `INVALID_REQUEST` with `field` `path`: a root is listed whole, and the client commits its listing ([`commitInventory`](commitInventory.md)).
4. The storage must be one the client reads: a Filesystem of another machine than the server's, or a Bucket whose `reader` is `client`. A Filesystem of the server's machine, or a Bucket whose `reader` is `server`, which the server reads itself (`refreshPath`), is `INVALID_REQUEST` with `field` `storage`. A Bucket that no lister of this server reads, of a protocol or with a setting it does not know, or an S3 directory bucket, is `STORAGE_NOT_LISTABLE`.
5. Its `live_listing` must be on: a read of the storage is a live read. Otherwise the answer is `INVENTORY_REQUIRED` with the reason `live_listing_off`, and `refreshPath` reads the path from the inventory in use.
6. The path must be registered (`PATH_NOT_REGISTERED`).

A read-only server refuses the operation with `READ_ONLY` before any of these checks ([`Server`](schemas/Server.md#a-read-only-server)).

## The refresh plan

The server takes `began_at` by its own clock, then reads from the record the path named and every registered path under it, in byte order: `paths`.
`registered` is true for a registered path.
It writes nothing.
`plan_token` is opaque and binds the storage, the path, `began_at`, `expires_at`, `paths`, and `registered` together.
The server signs it with a key it makes when it starts and keeps only in memory, so a plan outlives neither the server process nor `expires_at`, 24 hours after `began_at`.
A plan completes once: a completion with a plan that a completion used already is refused with the reason `plan_used`.
When the server's bounded table of used plans reaches capacity, it retires the earliest-expiring plans before their `expires_at`, and a completion with a retired plan is refused with the reason `expired`.

The client reads every path of `paths` in one read, and sends a result for each.
It reads as a live `refreshPath` of the path reads on the server's machine, within the limits it was asked for ([`refreshPath`](refreshPath-limits.md)): for a Filesystem, one walk of the folder, kept to its disk, following no symbolic link; for a Bucket, one listing of the prefix and a lookup of each exact key, by the Bucket's settings, its `anonymous` and its profile, as the server would read it ([`refreshPath`](refreshPath-buckets.md)).
It writes no marker and reads no file's or object's contents.
Client path refreshes publish observations for registered paths and do not update the inventory in use.
