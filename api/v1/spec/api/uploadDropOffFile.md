# uploadDropOffFile: rules

Send one file of a listing or refresh patch to a drop-off whose `kind` is `upload` ([`reserveDropOff`](reserveDropOff.md)).
The client sends each file in a request of its own, in any order, and then calls [`commitInventory`](commitInventory.md) or [`completePathRefresh`](completePathRefresh.md).

## The order of the checks

The first check that fails decides the answer.

1. Check the request: the media type `application/octet-stream`, the form of the handle, the query and [the name](#the-name) (`INVALID_REQUEST`).
2. Look up the storage (`STORAGE_NOT_FOUND`).
3. Check the handle ([`handle_not_valid`](reserveDropOff.md#the-handle)). A handle of another kind, or one already committed, is refused in the same way.
4. The server must be able to take the file now. It is `UNAVAILABLE` (503) at once, and its body is not read, when the server is at its concurrent upload limit, while the drop-off is being committed, or while a file of the same name is being sent to it. Send it again later.
5. The name must not clash with a file the drop-off has: `data` when it has `data/part-00000.parquet`, or the reverse. Otherwise the answer is `INVALID_REQUEST` with `field` `name` and `reason` `file_exists`.
6. A new name must not take the drop-off past the [files it may hold](schemas/Server.md#limits-of-drop-offs-and-commits). Otherwise the answer is `INVALID_REQUEST` with `field` `name` and `reason` `too_many_files`.
7. Read [the body](#the-body).
8. A file of that name with other bytes is [refused](#a-repeat-is-safe) (`file_exists`).
9. Check the storage and the handle again, as in checks 2 and 3. Either can have ended while the body arrived.

A read-only server refuses the operation with `READ_ONLY` before any of these checks ([`Server`](schemas/Server.md#a-read-only-server)).
A refusal keeps nothing of the file sent. It leaves the drop-off, its handle and its other files as they were.
Once the answer is 200, the file is on the server's disk and survives a restart.

## The name

`name` is the file's path in the drop-off: `manifest.json` or `patch.json`, or the path the manifest or patch gives a part (for a patch, `patches/<sha256>.parquet`).
It is at most 1,024 bytes of UTF-8, in components joined by `/`.
A name with an empty component, `.`, `..`, `\` or NUL is `INVALID_REQUEST` with `field` `name`. So is one that begins or ends with `/`.

A component is at most 255 bytes, and one that Windows does not take as a file's name is refused in the same way. It holds none of `:`, `*`, `?`, `"`, `<`, `>` and `|` and no character below U+0020, ends in no dot and no space, and is no [reserved device name](addStorage.md#the-path-on-another-machine).
These hold on every server, whatever its system, so that a listing one server takes is taken by any other.

## The body

The body is the file's bytes, read as they arrive.
It is not JSON, and the [first checks of a body](request-checks.md#the-first-checks-of-a-body) do not apply to it.

| What happens | Answer |
|---|---|
| The file would take the drop-off's files together past its `max_bytes` | Status 413, `INVALID_REQUEST` and `details.limit_bytes` the drop-off's `max_bytes`, with no `field` |
| The file would take what the server holds for all drop-offs past [its limit](schemas/Server.md#limits-of-drop-offs-and-commits), or the disk is full | `UNAVAILABLE` |
| The file fits in the drop-off alone, but not beside what has arrived of another file being sent to it | `UNAVAILABLE` |
| The body has not arrived 30 minutes after the request, or nothing of it arrives for a minute | Status 408 and `INVALID_REQUEST`, with no `field` |

## A repeat is safe

A file is created once.

| A file sent under a `name` the drop-off has already | Answer |
|---|---|
| With the same bytes | Status 200 and the file, as on the first call. It counts once towards `max_bytes`. |
| With other bytes | `INVALID_REQUEST` with `field` `name` and `reason` `file_exists`. The earlier file stays. |

So a client that got no answer sends the file again.
