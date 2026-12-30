# reserveDropOff: rules

A *listing* is the names and sizes of what a storage holds, in files: a `manifest.json` and the *parts* it names.
A *refresh patch* is the files of one folder or prefix walk: `patch.json` and the parts it names ([`completePathRefresh`](completePathRefresh-patch.md)).
A *drop-off* is a temporary place where a client puts the files of one listing or one refresh patch, for the server to copy and record.
A listing reaches the server in three steps: `reserveDropOff` (with `origin`), transfer, and [`commitInventory`](commitInventory.md).
A refresh patch reaches the server in four steps: [`beginPathRefresh`](beginPathRefresh.md), `reserveDropOff` (with `plan_token` and `kind: upload`), [`uploadDropOffFile`](uploadDropOffFile.md), and [`completePathRefresh`](completePathRefresh.md).

The commit or completion is the only sign that a transfer is finished. The server reads nothing at a drop-off before it.
Reservation creates durable staging state, but no inventory or observation.

A listing that sits already in an object store the server is set up to read uses no drop-off: [`commitInventory`](commitInventory.md#what-a-client-may-name) names its `location`.

## The order of the checks

The first check that fails decides the answer. A refusal makes no drop-off.

1. Check [the form of the body](request-checks.md#the-first-checks-of-a-body) (`INVALID_REQUEST`). A `kind` that is none of [the kinds](#the-kinds) is refused here, with `field` `kind` and no `reason`. Give exactly one of `origin` and `plan_token`; both or neither is `INVALID_REQUEST` with `field` `plan_token`.
2. Look up the storage (`STORAGE_NOT_FOUND`).
3. **With `origin`:** The storage must take a listing of this `origin`, by [*Who may send a listing*](#who-may-send-a-listing).
   **With `plan_token`:** Check the plan in order: a malformed token is `INVALID_REQUEST` (`field` `plan_token`); a token not issued by this handler is `PATH_REFRESH_CONFLICT` (`plan_unknown`); a token for another storage is `INVALID_REQUEST` (`field` `plan_token`); an expired or retired plan is `PATH_REFRESH_CONFLICT` (`expired`); a plan held by a running completion or already used is `PATH_REFRESH_CONFLICT` (`plan_used`); a plan that offered no `inventory_base` is `INVALID_REQUEST` (`field` `plan_token`, `reason` `no_inventory_base`); then check the storage as `beginPathRefresh` checks 4 and 5 (`INVALID_REQUEST` with `field` `storage`, `STORAGE_NOT_LISTABLE`, or `INVENTORY_REQUIRED`).
4. The server must offer the `kind` asked for ([`Server.drop_offs`](schemas/Server.md#drop_offs)). A drop-off for a `plan_token` offers `upload` alone. Otherwise the answer is `INVALID_REQUEST` with `field` `kind` and `reason` `kind_not_offered`.
5. The storage, and the server, must have fewer [open drop-offs](schemas/Server.md#limits-of-drop-offs-and-commits) than they may. Otherwise the answer is `UNAVAILABLE`: commit one, or wait until one expires.

A read-only server refuses the operation with `READ_ONLY` before any of these checks ([`Server`](schemas/Server.md#a-read-only-server)).
A repeat makes another drop-off, with a handle of its own. The earlier one stays open until it is used or expires.

## Who may send a listing

`origin` says who made the listing, and whether for this inventory. The handle carries it, and the inventory keeps it ([`Inventory.origin`](schemas/Inventory.md#origin)).

| Rule | `origin: client` | `origin: imported` |
|---|---|---|
| The listing | The client lists the storage to make this inventory. | It existed already, whoever made it and whenever. |
| The storage | Only one the client reads: a Filesystem of another machine than the server's, or a Bucket whose [`reader`](schemas/Storage.md#reader) is `client`. | Any, whoever reads it. |
| What it covers | The whole storage. | The whole storage, or [one folder or key prefix](commitInventory-prefix.md) of it. |

The first row that holds decides.

| Storage | Answer with `origin: client` | Answer with `origin: imported` |
|---|---|---|
| One the server reads itself | `INVALID_REQUEST` with `field` `storage` | Taken |
| A Bucket of a protocol this server does not know | `STORAGE_NOT_LISTABLE` | `STORAGE_NOT_LISTABLE` |
| A Bucket of a known protocol that Varve cannot list, such as an S3 directory bucket | `STORAGE_NOT_LISTABLE` | Taken |

The storage is checked here, before the transfer, and again by `commitInventory`, since its reader can change in between.
The server cannot tell the two origins apart from the files, and takes the client's word.
It lists a Filesystem of its own machine and a Bucket it reads itself ([`createInventory`](createInventory.md)).

## The kinds

The client asks for one of the kinds the server lists in [`Server.drop_offs`](schemas/Server.md#drop_offs).
`put_at` in the answer says where the files go. Each file goes directly under it, at the path the manifest gives.
The server checks that its disk keeps the folder of a `server_folder` closed to every other account. Where the disk cannot, as on a Windows server whose home is on a FAT disk, the answer is `UNAVAILABLE`.

| `kind` | Where the files go | Who can use it |
|---|---|---|
| `upload` | To the server, in the body of requests: one [`uploadDropOffFile`](uploadDropOffFile.md) for each file. `put_at` is null. | Any client of the server. |
| `server_folder` | Into the folder `put_at`, an absolute path under the record's home on the server's machine. The server has made the folder, and only its own account can open it. | A client on the server's machine that runs as the server's account, such as a command that is its own server. |

## How much a drop-off takes

All the files of one drop-off together are at most `max_bytes`.

| `kind` | When the bound is held |
|---|---|
| `upload` | As each file arrives. The server keeps no byte past it. |
| `server_folder` | At the commit. The client writes there itself, so the server cannot bound what it writes. The commit refuses a larger listing before it copies anything (`too_large`). |

[Every other limit](schemas/Server.md#limits-of-drop-offs-and-commits) is listed with its number.

## The files

The client puts these files at the drop-off, and nothing else is needed:

- for a listing: `manifest.json` and each part the manifest names, at the relative path the manifest gives it, such as `data/part-00000.parquet`;
- for a refresh patch: `patch.json` and each part the patch names, at `patches/<sha256>.parquet`.

The client creates each file once and never overwrites one.
At a `server_folder`, a file whose writing was interrupted can stay there in part.
The client then abandons the drop-off, reserves another and transfers every file again. It never writes over the partial file.
With `upload`, the server keeps nothing of an interrupted file, and [the client sends it again](uploadDropOffFile.md#a-repeat-is-safe).
For both listings and refresh patches, the server ignores every other file there, never copies it, and deletes it with the drop-off.
It reads no link and no special file ([*No link is followed*](commitInventory.md#no-link-is-followed)).

## The digest of the manifest

`manifest_digest` is `sha256:` followed by 64 lowercase hexadecimal digits.
They are the SHA-256 of the bytes of `manifest.json`, exactly as the client put it, with no line ending added or removed.
The client takes it from its own copy. It checks what arrived, and it names nothing.

## The handle

`handle` is an opaque string. A client sends it back unchanged and reads nothing into it.
It is not derived from the listing, and it says nothing of what was put at the drop-off.

The server binds a handle to the storage, `expires_at`, and either `origin` (for a listing) or the digest of `plan_token` (for a patch, answering `origin` null). A server that knows which user or program sends a request may also bind it to the one that reserved it.
`expires_at` is 24 hours after the reservation for a listing, or the plan's `expires_at` for a patch, by the server's clock.
A listing handle stays valid when the server restarts, and so does every file whose `uploadDropOffFile` was answered; a patch handle cannot complete after a restart because its plan is no longer known (`plan_unknown`), and its files stay until expiry.
A handle is no credential: each request that carries one needs what any request to the server needs.

A handle is *not valid* in these cases:

- the server did not issue it, or issued it for another storage or to another user or program;
- it was reserved for a listing and given to `completePathRefresh`, or reserved for a plan and given to `commitInventory` or to `completePathRefresh` with another `plan_token`;
- it has expired, and it committed no inventory that completed or still runs;
- it committed an inventory that completed and has since been deleted, or it completed a refresh patch;
- its server ended without a word while it was completing the inventory. [A repeat](commitInventory.md#a-repeat-is-safe) still answers one that completed.

A handle whose commit failed, was canceled or was interrupted is valid until it expires.
An operation refuses a handle that is not valid with `INVALID_REQUEST`, `field` `handle` and `reason` `handle_not_valid`.
The `message` does not say which case holds.
To go on, the client reserves another drop-off and transfers the files again.

## What becomes of the files

These are the temporary files at the drop-off. The files the client copied them from stay untouched.

| Where the files are | After a commit | When never committed |
|---|---|---|
| `upload`, `server_folder` | The server deletes them once the inventory has completed. | The server deletes them once the handle has expired. |

The server deletes what has expired when it starts and periodically while it runs. A request does not wait for it.
No cleanup deletes the files of an upload or a commit that is running, however long it runs.
`removeStorage` deletes the `upload` and `server_folder` drop-offs of its storage.

## When two things happen at once

| What happens | Answer |
|---|---|
| The handle expires while a file is being uploaded | The upload is refused with `handle_not_valid` when its body has arrived. Nothing of it is kept. |
| The handle expires while its commit runs | The commit goes on to its end. The handle is checked when it begins, and no later. |
| The storage is removed while a file is being uploaded | The upload is refused with `STORAGE_NOT_FOUND`. |
| The storage is removed while a commit runs | The removal is refused with `INVENTORY_ACTIVE`. |
| A file is uploaded while the drop-off is being committed | The upload is `UNAVAILABLE`. |
| A drop-off is committed while a file is being uploaded to it | The commit is `UNAVAILABLE`. |
| A handle is committed again while its commit runs | [The repeat](commitInventory.md#a-repeat-is-safe) answers the running inventory. |
| Two uploads of one `name` to one handle | The second is `UNAVAILABLE`. |
| The Bucket's reader changes before the commit | The commit is refused, as [*Who may send a listing*](#who-may-send-a-listing) says. |
| The Bucket's reader changes after the commit, and the commit is repeated | [The repeat](commitInventory.md#a-repeat-is-safe) answers what was recorded. It reads and changes nothing. |
