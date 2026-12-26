# InventoryResult: rules

## coverage

The counts and
any known sizes are then lower bounds, and no read from the
listing calls a path `absent`, wherever what was left out lies
(`refreshPath`, *What a read publishes* in spec/api/refreshPath-publication.md,
rule 2). In a managed listing,
a child that is gone when its metadata is requested
contributes nothing and does not truncate coverage, and
a child directory whose open or read fails during
enumeration counts as unread. A managed listing
records how many entries it could not read.

A managed listing of a whole Filesystem records where each
entry it could not read lies, unless it stopped before the end
of its scope or they are too many to record; it then records
them by their count alone, as a listing made by an earlier
build of Varve does. An observation read from a listing that records where
they lie is `truncated` when an unread entry lies at or under
its path, or its path lies under one, and adds the count of
those entries to its `io_error`, exact: its
`unread_entries_only` is that count when they are the only
shortfall of the path and of the inventory. Every other
observation read from it has the coverage its own entries
give it. This holds only while the inventory's unread entries
are its only shortfall; otherwise every observation read from
it is `truncated`, as below. A place stays until the reads
written into the listing have read every key it covers: a
refresh of a folder below it leaves it.

Otherwise, a range that a refresh of
a folder that is not registered wrote into it can record
where each of that range's unread entries lies. An
observation read from a version holding such a range is
`truncated` when the range records an unread entry at or
under its path, or one its path lies under, and the range
still holds that path. It is also `truncated` when its path
takes in a place the version records unread entries by
their count alone: outside every refreshed range while the
listing's own count is not 0, or in a range whose places
were too many to record. Such an observation adds the
inventory's count to its `io_error`. Every other
observation read from it has the coverage its own entries
give it. In a version with no such range, every observation
read from a listing that records its unread entries by their
count alone is `truncated`, that count added to its `io_error`.

The inventory's own `coverage` stays `truncated` while the
version in use records any unread entry. A read written
into the inventory replaces the unread entries recorded
in the range it read, and no others.

The listing records a verified folder at the top of another
mount as encountered. It contributes no blocks or other
figures and causes no shortfall. Paths below it are not
reached.
A listing a client committed may be `truncated` without
recording where, and every observation read from such a listing
is `truncated` (rule 3).

## report

An inventory can come from a report the store made of itself, such as an S3 Inventory report, converted to a Swath listing (`swath import`).
Its `report` then gives the format of the report and its time, `reported_at`.
No lister read the storage, so `listing_started_at` and `listing_finished_at` are null.
A live refresh never writes into it ([`refreshable`](Inventory.md#refreshable)).

## current_through

A store's report can lack changes made shortly before its own time.
S3 Inventory, for example, does not promise that a report holds every recent write or delete.
Varve therefore takes a report to be current through 48 hours before its `reported_at`, and any other inventory through its `listing_finished_at`.

An observation, a list of entries, a usage report and a pattern report each carry this time as `current_through`, beside `observed_at`.
For a live read the two are the same.

- Which of two figures is newer is always decided by `current_through`.
- A path registered at or after a report's `current_through` is never reported `absent` from it.
- Dates shown, sorted and filtered by are `observed_at`.

For example, a report dated 24 November is current through 22 November. It does not replace a live measurement of 23 November, and a path registered on 23 November that it does not list keeps what it has.

## Related rules

- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
