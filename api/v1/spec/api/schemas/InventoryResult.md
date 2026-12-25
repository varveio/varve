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

## Related rules

- [What a read publishes](../refreshPath-publication.md#what-a-read-publishes)
