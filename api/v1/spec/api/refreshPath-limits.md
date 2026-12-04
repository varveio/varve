# Refresh read limits

A non-root refresh is complete when it answers 200.

## Read the requested path

For a read from `inventory`, open the listing in use or the listing the request names, as [`Storage.inventory_id`](schemas/Storage.md#inventory_id) specifies.
Read the rows at and under the path.
From `live`, walk a Filesystem folder under the [`Observation`](schemas/Observation.md) and [`Exclusions` rules](../../openapi/components/schemas/Exclusions.yaml).
For a live Bucket read, follow [A Bucket's path](refreshPath-buckets.md).

A live read has no time limit of its own. Neither the server nor a client adds one.
It runs until it finishes, the request's `max_duration_seconds` or `max_entry_count` stops it, or the caller gives up.
If the caller gives up, return `CANCELLED` and publish nothing.
Both limits belong to a live read. With source `inventory`, either limit is `INVALID_REQUEST`.

## Apply the entry limit

On a live read, `max_entry_count` allows N entries below the named path. Stop on meeting one more.

| Entries below the named path in a live read with entry limit N | Effect of the entry limit |
|---|---|
| More than N | Use what the first N entries encountered give, whichever they were. |
| Exactly N | Read to the end. Reaching N does not itself stop the read or make anything `truncated`. |

With exactly N entries, coverage is what it would be with no limit.
It is `full` exactly when the read left nothing out.
For example, it is `truncated` when one of the N entries is a folder the read could not open ([publication rule 3](refreshPath-publication.md#publication-rules)).

## Apply the deadline

`max_duration_seconds` sets one deadline for all the live read does, that many seconds after it began.
At the deadline the read ends, whether between entries or waiting for the disk or the provider.
The read does not wait for an outstanding answer.
A read that was done before the deadline was not stopped.

## A read that a limit stopped

A stopped read publishes what it has under the usual [publication rules](refreshPath-publication.md#publication-rules).
Stopping is no failure. The answer is 200 unless `require_full` refuses it.

| Path served by a stopped read, when publication reaches the rule for what the read found | Result |
|---|---|
| Something at the path | The path gets its observation, `truncated` wherever the stop left anything out at or under it. |
| Nothing at the path when the read stopped | The path keeps what it has (`not_reached`). |

The stop always leaves something out at or under the named path. When the read publishes an observation for that path, it is `truncated`.
If the deadline came before the first answer about the named path, that path keeps what it has and the answer has `updated_count` 0.

In each observation of a stopped read, `exclusions.over_budget` counts folders at or under that path that the read met but had not entered at the stop ([`Exclusions`](../../openapi/components/schemas/Exclusions.yaml)).
The mark of a stopped read is `coverage`, not this count.
A read stopped inside a folder holding files alone, or after entering every folder it met, publishes `truncated` with `over_budget` 0.
A read of a Bucket lists keys and enters no folder, so there the count is always 0.

## Apply the Filesystem hard-link limit

A read of a Filesystem has one more limit, which no request sets: a limit on the files with several hard links that it remembers so as to count each once.
A batch that would exceed this limit stops the read.
Only earlier batches contribute to the totals, and with `require_full` the read publishes nothing.
Where the request gave neither `max_entry_count` nor `max_duration_seconds`, every observation of it has `over_budget` 0.
