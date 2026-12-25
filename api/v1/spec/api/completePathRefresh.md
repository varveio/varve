# completePathRefresh: rules

Complete a client's refresh of a path: the client sends what it found at the paths of the refresh plan ([`beginPathRefresh`](beginPathRefresh.md)) as JSON, and the server publishes the observations.
The answer is the [`RefreshResult`](../../openapi/components/schemas/RefreshResult.yaml) of a live `refreshPath` of the path: its `source` is `live`, and the observations it writes are `live` ones.
Client path refreshes update registered-path observations and do not update the inventory in use.

## The order of the checks

The first check that fails decides the answer.

1. **Body.** Check the request body (`INVALID_REQUEST`), as [The first checks of a body](request-checks.md#the-first-checks-of-a-body) say, with this operation's own budget of 32 MiB ([*The size of a body*](request-checks.md#the-size-of-a-body)). `plan_token`, `paths` and `results` must be given.
2. **Storage and path.** Look up the storage (`STORAGE_NOT_FOUND`), and check the path for `INVALID_PATH`.
3. **Plan.** `plan_token` must be one this server process made, unchanged, for this storage and path (`INVALID_REQUEST` with `field` `plan_token`), and `paths` those of the plan, unchanged and in its order (`INVALID_REQUEST` with `field` `paths`).
   A plan past its `expires_at` (or retired early) is `PATH_REFRESH_CONFLICT` with the reason `expired`, and one a completion used already is `PATH_REFRESH_CONFLICT` with the reason `plan_used`: begin again with `beginPathRefresh`.
   A completion that is refused leaves its plan as it was.
   Once the server asks the record to publish a read, its plan is used, unless the record establishes that nothing was published.
   A failure, or a client that leaves, can leave that unknown: begin a new refresh.
4. **Storage kind.** The checks 3 to 5 of `beginPathRefresh`, in its order: the storage may have changed since the plan.
5. **Results.** Check [the results](#the-results) (`INVALID_REQUEST`, with `field` the member at fault, as `results[2].observation.kind`).
6. **Publication.** Publish the read as one read of `refreshPath` ([*What a read publishes*](refreshPath-publication.md#what-a-read-publishes)), against the registered paths as they are when it publishes.
   The path named must still be registered (`PATH_NOT_REGISTERED`).
   A path registered under it after the plan began, which the read was not asked about, refuses the publication with `PATH_REFRESH_CONFLICT` and the reason `path_registered`, unless the request says `allow_new_registrations`: that path then keeps what it had, as `not_reached`.
   With `require_full`, a `truncated` observation or a path kept as `not_reached` refuses it with `INCOMPLETE_COVERAGE`, as for `refreshPath`.

A read-only server refuses the operation with `READ_ONLY` before any of these checks.
A refusal publishes nothing.

`PATH_REFRESH_CONFLICT` asks for the refresh to be made again: a new plan, a new read and a new completion.
A client makes at most three reads of one refresh, as `refreshPath` does, and sends `allow_new_registrations: true` with the third.

## When the read began and ended

The read began at the plan's `began_at` and ended when the server received the completion, both by the server's clock.
So a path registered after the plan is never published `absent`, and no clock of the client's is trusted.

## The results

`results` gives one result for each path of `paths`, in the same order, each naming its path; or it is empty, when the read stopped before it had found anything at the path named.
An empty `results` is a read that left something out and found nothing: every path keeps what it has, as `not_reached`.

A result is `reached` when the read reached the path; its `observation` is then what it found there, and it is null otherwise.
A read that did not reach a path, or that is `blocked` there, cannot say the path is gone.
The read *left something out* when the path named was not reached, or its observation is `truncated` ([*Decide what the read left out*](refreshPath-publication.md#decide-what-the-read-left-out)).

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
