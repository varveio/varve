# completePathRefresh: rules

Complete a client's refresh of a path: the client sends what it found at the paths of the refresh plan ([`beginPathRefresh`](beginPathRefresh.md)) as JSON, and optionally names a drop-off holding an inventory patch (`handle` and `patch_manifest_digest`).
The answer is the [`RefreshResult`](../../openapi/components/schemas/RefreshResult.yaml) of a live `refreshPath` of the path: its `source` is `live`, and the observations it writes are `live` ones.
When a patch is published as a new version of the inventory in use, `RefreshResult.inventory_id` names that inventory; when observations alone are published, `inventory_id` is null.
A 200 answer confirms that the completion succeeded, not that a patch was published or that any path changed (`updated_count` can be 0).

For patch format, validation reasons, and when a patch is declined versus refused, see [completePathRefresh-patch.md](completePathRefresh-patch.md).

## The order of the checks

The first check that fails decides the answer.
A read-only server refuses the operation with `READ_ONLY` before any check ([`Server`](schemas/Server.md#a-read-only-server)).
No refusal publishes anything or deletes the drop-off.

1. **Body.** Check [the form of the body](request-checks.md#the-first-checks-of-a-body) (`INVALID_REQUEST`), with this operation's budget of 32 MiB (413 when exceeded). `plan_token`, `paths` and `results` are required. Give `handle` and `patch_manifest_digest` together, or omit both (`INVALID_REQUEST`, `field` naming the missing member).
2. **Storage and path.** Look up the storage (`STORAGE_NOT_FOUND`), and check the path for `INVALID_PATH`.
3. **Plan.** A malformed `plan_token` is `INVALID_REQUEST` (`field` `plan_token`). A well-formed token not issued by this handler is `PATH_REFRESH_CONFLICT` (`plan_unknown`). A token for another storage or path is `INVALID_REQUEST` (`field` `plan_token`), and `paths` differing from the plan is `INVALID_REQUEST` (`field` `paths`).
4. **Plan state.** An expired or retired plan is `PATH_REFRESH_CONFLICT` (`expired`). A plan held by a running completion or already used is `PATH_REFRESH_CONFLICT` (`plan_used`).
5. **Handle (with `handle`).** The handle must name an open, non-expired drop-off for this storage reserved with this exact `plan_token`. Otherwise `INVALID_REQUEST`, `field` `handle`, `reason` `handle_not_valid`.
6. **Storage kind and results.** Checks 3 to 5 of `beginPathRefresh`, then [the results](#the-results) (`INVALID_REQUEST`, `field` naming the offending member).
7. **Unregistered folder kind.** If the path was not registered at the plan on a Filesystem and `results` show it is not a folder, answer `PATH_NOT_REGISTERED`.
8. **Drop-off admission (with `handle`).** Concurrency limits share slots with `commitInventory`. If the server is at its limit or a file is still uploading to the drop-off, answer `UNAVAILABLE` (503).
9. **Patch turn and re-checks (with `handle`).** Only one patch completion applies at a time; others wait. Once its turn arrives, re-check the storage (checks 2 and 6), check that an unregistered path was not registered manually since the plan (`PATH_REFRESH_CONFLICT`, `path_registered`), check that the inventory in use is still the plan's base (`PATH_REFRESH_CONFLICT`, `inventory_changed`), check that a registered path is still registered (`PATH_NOT_REGISTERED`) and that no path was registered under it without `allow_new_registrations` (`PATH_REFRESH_CONFLICT`, `path_registered`), and check `require_full` for an unregistered path (`INCOMPLETE_COVERAGE`).
10. **Patch and version (with `handle`).** Lock the inventory (failing to lock is `UNAVAILABLE`), validate `patch.json`, ranges, parts, and rows ([completePathRefresh-patch.md](completePathRefresh-patch.md)), and copy the parts into a new version. For an unregistered path whose patch cannot be applied, answer `INCOMPLETE_COVERAGE` if the read left something out, or `PATH_NOT_REGISTERED` otherwise.
11. **Publication.** Publish in one transaction ([*What a read publishes*](refreshPath-publication.md#what-a-read-publishes)), re-checking storage, reader, registrations, inventory base (with a version), and `require_full`. Before it, refuse a read that would [empty the inventory in use](refreshPath-publication.md#the-whole-storage-is-empty) (`INVENTORY_NOT_USABLE`, `empty_listing`).

Without `handle`, steps 5, 8, 9 (turn and base check), and 10 are skipped; an unregistered path without a patch cannot publish.
Any drop-off reserved for the plan is ignored when `handle` is omitted and stays until expiry.

### Time limit and interruptions (with `handle`)

From the end of step 8 until the server asks the record to publish, a patch completion has a 30-minute deadline (including time spent waiting for its patch turn and the inventory lock).
Once the new version is written on disk, client disconnect no longer cancels the completion, while the 30-minute deadline still applies until publication begins.
If the 30 minutes run out before publication begins, answer 408 (`INVALID_REQUEST`, no `field`); the plan is returned unused and the drop-off stays usable.
If the disk runs out of space while copying or writing the version, answer `UNAVAILABLE`; other server I/O failures answer `INTERNAL`.
Once the server asks the record to publish a version, publication runs to completion without a deadline.

### Plan and drop-off lifecycle

A refusal or failure before the server asks the record to publish, or a record refusal establishing that nothing was written, returns the plan unused and leaves the drop-off open until expiry so the same handle can complete again.
On 200, the plan is used and the server ends the drop-off and deletes its files (a cleanup failure is logged without failing the 200).
If the server asks the record to publish and cannot establish that nothing was written (`INTERNAL`, `UNAVAILABLE`, or disconnect during a figures-alone publication), the outcome is unknown: the plan stays used and the drop-off stays until expiry.

`PATH_REFRESH_CONFLICT` asks for a fresh attempt: a new plan, read, and completion.
A client makes at most three reads of one refresh, sending `allow_new_registrations: true` with the last.

### Repeating an unanswered or failed completion

After no answer, `UNAVAILABLE`, `INTERNAL`, or 408, a client may resend the same completion once (or retry `UNAVAILABLE` periodically).
What the repeat's answer proves about the earlier attempt:

- **200:** The earlier attempt published nothing (a plan publishes once).
- **A refusal after step 4** (such as `inventory_changed` or a `handle` error): The earlier attempt published nothing; handle the refusal as usual.
- **`plan_used`:** The earlier attempt published, may have published, or is still running. Begin a new refresh.
- **Any other refusal or error:** Outcome unknown; follow the refusal or report the error once retries are spent.

## When the read began and ended

The read began at the plan's `started_at` and ended when the server received the completion (before waiting for the patch turn), both by the server's clock, clamped to at least `started_at`.
No clock of the client's is trusted.
The read's `observed_from` is `started_at`, and freshness compares observation windows by the unified rule ([*Publication rules*](refreshPath-publication.md#publication-rules)).

## The results

`results` gives one result for each path of `paths`, in the same order, each naming its path; or it is empty, when the read stopped before it had found anything at the path named.
An empty `results` is a read that left something out and found nothing: every path keeps what it has, as `not_reached`.

A result is `reached` when the read reached the path; its `observation` is then what it found there, and it is null otherwise.
A read that did not reach a path, or that is `blocked` there, cannot say the path is gone.
The read *left something out* when the path named was not reached, or its observation is `truncated` ([*Decide what the read left out*](refreshPath-publication.md#decide-what-the-read-left-out)).

`storage_empty` says that the read found no file at the path named and that the client then found none in the whole storage, as [*The whole storage is empty*](refreshPath-publication.md#the-whole-storage-is-empty) tells it. The completion is then refused with `INVENTORY_NOT_USABLE` (`empty_listing`) while the inventory in use has files.
`unread_path` is the first path of a Filesystem that this look could not read. Given without `storage_empty` `true`, or for a Bucket, it is `INVALID_REQUEST`.

An observation must be one the record can hold of the storage, as a live read of the server's own makes:

| Rule | |
|---|---|
| `kind` | One the storage's kind gives ([`ObservedKind`](../../openapi/components/schemas/ObservedKind.yaml)): for a Filesystem `absent`, `file`, `directory`, `symlink` or `other`; for a Bucket `absent`, `object`, `prefix` or `object_and_prefix`. |
| Facts | `entry`, `subtree` and `exclusions` are given or null by `kind`, as [`Observation`](schemas/Observation.md) gives them. `absent` is `full`. |
| A file or an object | `entry.size_bytes` is not null, for an `object_and_prefix` too, as the record holds every live read of one. `entry.allocated_bytes` may be given only for a file. |
| A directory | `subtree.size_bytes` is not null. `subtree.allocated_bytes` may be given only for a directory. |
| A prefix | `subtree.size_bytes` is not null unless `subtree.unsized_files` counts a file. |
| Times | The year of every time is from 1 to 9999. |
| Counts | No count or size is below 0. `unread_entries_only` is given only with `truncated`, and is at least 1. |

A result for a path not in `paths`, a path given twice, or results in another order, are refused.
